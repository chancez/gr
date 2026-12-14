package cli

import (
	"bytes"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/chancez/gr/internal/config"
	"github.com/chancez/gr/internal/gittest"
	"github.com/chancez/gr/internal/tui"
)

type cliEnv struct {
	t    *testing.T
	repo *gittest.Repo
	db   string
	log  string
}

func newCLIEnv(t *testing.T) *cliEnv {
	dir := t.TempDir()
	// Not the user's config file, nor their state, as gr wait's sessions.
	t.Setenv("GR_CONFIG", filepath.Join(dir, "config.toml"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	return &cliEnv{t: t, repo: gittest.New(t), db: filepath.Join(dir, "gr.db"), log: filepath.Join(dir, "gr.log")}
}

// exec runs gr as author and returns stdout, stderr, and its error. Unlike run and runErr, it
// may be called from any goroutine.
func (e *cliEnv) exec(author string, args ...string) (string, string, error) {
	var stdout, stderr bytes.Buffer
	a := &app{stdin: strings.NewReader(""), stdout: &stdout, stderr: &stderr, logPath: e.log}
	defer a.close()
	cmd := a.rootCommand()
	cmd.SetArgs(append([]string{"--db", e.db, "-C", e.repo.Dir, "--author", author}, args...))
	err := cmd.ExecuteContext(e.t.Context())
	return stdout.String(), stderr.String(), err
}

// run runs gr as author and returns stdout.
func (e *cliEnv) run(author string, args ...string) string {
	e.t.Helper()
	stdout, stderr, err := e.exec(author, args...)
	if err != nil {
		e.t.Fatalf("gr %s: %v\n%s", strings.Join(args, " "), err, stderr)
	}
	return stdout
}

// runErr runs gr as author and returns its error, failing the test if it succeeds.
func (e *cliEnv) runErr(author string, args ...string) error {
	e.t.Helper()
	_, _, err := e.exec(author, args...)
	if err == nil {
		e.t.Fatalf("gr %s succeeded, want an error", strings.Join(args, " "))
	}
	return err
}

func TestReviewRoundTrip(t *testing.T) {
	e := newCLIEnv(t)
	e.repo.Write("f.txt", gittest.Lines("a", "b", "c"))
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Write("f.txt", gittest.Lines("a", "B", "c"))
	commit := e.repo.Commit("upper b")

	human, agent := "Human <h@example.com>", "agent"
	e.run(human, "comment", "--commit", commit, "-p", "f.txt", "-l", "2", "-m", "why?")
	e.run(human, "comment", "-m", "overall")
	if got := e.run(agent, "threads", "--json"); strings.TrimSpace(got) != "[]" {
		t.Errorf("agent saw draft threads: %s", got)
	}
	e.run(human, "submit", "--request-changes", "-m", "fix it")
	e.run(agent, "address", "1", "-m", "done")
	e.run(agent, "reply", "r1", "-m", "on it")
	e.run(agent, "resolve", "2")

	var got []threadJSON
	if err := json.Unmarshal([]byte(e.run(agent, "threads", "--json", "--unresolved")), &got); err != nil {
		t.Fatal(err)
	}
	want := []threadJSON{{
		// The review's summary, open for a reply, numbered by its review.
		Ref: "r1", Change: 1, Review: 1, State: "open", Summary: true,
		Location: locationJSON{Scope: "change", Revision: 1},
		Comments: []commentJSON{
			{Author: authorJSON{Name: "Human", Email: "h@example.com"}, Body: "fix it"},
			{Author: authorJSON{Name: "agent"}, Body: "on it"},
		},
	}, {
		Ref: "1", Seq: 1, Change: 1, Review: 1, State: "addressed", StateBy: &authorJSON{Name: "agent"},
		Location: locationJSON{
			Scope: "commit", Revision: 1, Commit: commit, Path: "f.txt", Side: "new", StartLine: 2, EndLine: 2, Lines: []string{"B"},
		},
		Context: &excerptJSON{
			Path: "f.txt", Side: "new", Hunk: "@@ -1,3 +1,3 @@", Exact: true,
			Lines: []lineJSON{
				{Kind: "context", Old: 1, New: 1, Text: "a"},
				{Kind: "deleted", Old: 2, Text: "b"},
				{Kind: "added", New: 2, Text: "B"},
			},
		},
		Comments: []commentJSON{
			{Author: authorJSON{Name: "Human", Email: "h@example.com"}, Body: "why?"},
			{Author: authorJSON{Name: "agent"}, Body: "done"},
		},
	}}
	ignore := cmp.Options{
		cmpopts.IgnoreFields(threadJSON{}, "ID"),
		cmpopts.IgnoreFields(commentJSON{}, "ID", "CreatedAt", "UpdatedAt"),
	}
	if diff := cmp.Diff(want, got, ignore); diff != "" {
		t.Errorf("threads mismatch (-want +got):\n%s", diff)
	}

	var byCommit []threadJSON
	if err := json.Unmarshal([]byte(e.run(agent, "threads", "--json", "--commit", commit)), &byCommit); err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(want[1:], byCommit, ignore); diff != "" {
		t.Errorf("threads --commit mismatch (-want +got):\n%s", diff)
	}
}

func TestParseLines(t *testing.T) {
	for in, want := range map[string][2]int{"5": {5, 5}, "3-7": {3, 7}} {
		start, end, err := parseLines(in)
		if err != nil || [2]int{start, end} != want {
			t.Errorf("parseLines(%q) = %d, %d, %v; want %v", in, start, end, err, want)
		}
	}
	for _, in := range []string{"", "0", "5-3", "x", "1-"} {
		if _, _, err := parseLines(in); err == nil {
			t.Errorf("parseLines(%q) succeeded, want error", in)
		}
	}
}

func TestDeleteCommands(t *testing.T) {
	e := newCLIEnv(t)
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Commit("one")
	human := "Human <h@example.com>"
	e.run(human, "comment", "-m", "first")
	e.run(human, "submit", "-m", "summary")
	e.run(human, "comment", "-m", "second")
	e.run(human, "submit", "--request-changes")

	e.run(human, "delete", "--thread", "1")
	e.run(human, "discard", "--review", "2")
	var got []threadJSON
	if err := json.Unmarshal([]byte(e.run(human, "threads", "--json")), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Ref != "r1" {
		t.Errorf("threads after deleting #1 and review 2 = %+v, want only r1", got)
	}
}

func TestCommentPublish(t *testing.T) {
	e := newCLIEnv(t)
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Commit("one")
	human := "Human <h@example.com>"
	e.run(human, "comment", "-m", "in the draft")
	e.run(human, "comment", "--publish", "-m", "now")

	var got []threadJSON
	if err := json.Unmarshal([]byte(e.run("Agent", "threads", "--json")), &got); err != nil {
		t.Fatal(err)
	}
	want := []threadJSON{{
		Ref: "2", Seq: 2, Change: 1, State: "open", Review: 2,
		Location: locationJSON{Scope: "change", Revision: 1},
		Comments: []commentJSON{{Author: authorJSON{Name: "Human", Email: "h@example.com"}, Body: "now"}},
	}}
	ignore := cmp.Options{
		cmpopts.IgnoreFields(threadJSON{}, "ID"),
		cmpopts.IgnoreFields(commentJSON{}, "ID", "CreatedAt", "UpdatedAt"),
	}
	if diff := cmp.Diff(want, got, ignore); diff != "" {
		t.Errorf("agent's threads mismatch (-want +got):\n%s", diff)
	}
}

func TestChangeListAndMerged(t *testing.T) {
	e := newCLIEnv(t)
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Commit("one")
	human := "Human <h@example.com>"
	e.run(human, "review")
	if got := e.run(human, "change", "list"); !strings.Contains(got, "#1\topen") {
		t.Errorf("change list = %q", got)
	}
	e.run(human, "change", "merged", "--change", "1")
	if got := e.run(human, "change", "list"); strings.Contains(got, "#1") {
		t.Errorf("change list after merged = %q, want only open changes", got)
	}
	if got := e.run(human, "change", "list", "--all"); !strings.Contains(got, "#1\tmerged") {
		t.Errorf("change list --all = %q", got)
	}
}

func TestDebugLogsGitCommands(t *testing.T) {
	e := newCLIEnv(t)
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Commit("one")
	e.run("Human <h@example.com>", "--debug", "threads")
	b, err := os.ReadFile(e.log)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(b); !strings.Contains(got, "msg=git") || !strings.Contains(got, "duration=") {
		t.Errorf("debug log lacks git commands:\n%s", got)
	}
}

func TestControlCharactersAreShown(t *testing.T) {
	e := newCLIEnv(t)
	e.repo.Write("f.txt", gittest.Lines("a"))
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Write("f.txt", gittest.Lines("a \x1b[5mblink"))
	commit := e.repo.Commit("blink")
	e.run("Human", "comment", "--commit", commit, "-p", "f.txt", "-l", "1", "-m", "title \x1b]0;pwned\x07")
	e.run("Human", "submit")
	for _, args := range [][]string{{"threads"}, {"thread", "1"}, {"change", "show"}} {
		got := e.run("agent", args...)
		if strings.ContainsAny(got, "\x1b\x07") {
			t.Errorf("gr %s sent control characters: %q", strings.Join(args, " "), got)
		}
	}
	if got, want := e.run("agent", "threads"), "^[[5mblink"; !strings.Contains(got, want) {
		t.Errorf("gr threads does not show %q:\n%s", want, got)
	}
}

// The change commands act on an existing change, picked by number or by its branch, and never
// create one.
func TestChangeCommandsFindAChange(t *testing.T) {
	e := newCLIEnv(t)
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Commit("one")
	human := "Human <h@example.com>"
	e.run(human, "review")
	list := func() string { return e.run(human, "change", "list", "--all") }

	e.run(human, "change", "abandon")
	err := e.runErr(human, "change", "abandon")
	if want := "no open change for branch feature"; !strings.Contains(err.Error(), want) {
		t.Errorf("abandoning again: %v, want %q", err, want)
	}
	if got, want := list(), "#1\tabandoned\tfeature onto main\tfeature\n"; got != want {
		t.Errorf("after abandoning twice, change list = %q, want %q", got, want)
	}
	// With no open change, reopen takes the branch's latest.
	e.run(human, "change", "reopen")
	for _, step := range [][]string{
		{"change", "abandon", "1"},
		{"change", "reopen", "#1"},
		{"change", "merged", "feature"},
		{"change", "reopen", "--change", "1"},
	} {
		e.run(human, step...)
	}
	if got, want := list(), "#1\topen\tfeature onto main\tfeature\n"; got != want {
		t.Errorf("after reopening by number and branch, change list = %q, want %q", got, want)
	}
	if got := e.run(human, "change", "show", "1"); !strings.HasPrefix(got, "Change #1: feature\n") {
		t.Errorf("change show 1 = %q", got)
	}
}

// A change's base can be moved, by gr change base or by passing a different --base, and stays the
// same change.
func TestChangeBase(t *testing.T) {
	e := newCLIEnv(t)
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "parent")
	e.repo.Commit("parent")
	e.repo.Git("checkout", "-q", "-b", "child")
	e.repo.Commit("child")
	human := "Human <h@example.com>"
	list := func() string { return e.run(human, "change", "list") }
	e.run(human, "review")
	e.run(human, "review", "--base", "parent")
	if got, want := list(), "#1\topen\tchild onto parent\tchild\n"; got != want {
		t.Errorf("after review --base parent, change list = %q, want %q", got, want)
	}
	e.run(human, "change", "base", "main")
	if got, want := list(), "#1\topen\tchild onto main\tchild\n"; got != want {
		t.Errorf("after change base main, change list = %q, want %q", got, want)
	}
	e.run(human, "change", "base", "parent", "1")
	if got, want := list(), "#1\topen\tchild onto parent\tchild\n"; got != want {
		t.Errorf("after change base parent 1, change list = %q, want %q", got, want)
	}
}

func TestChangeDelete(t *testing.T) {
	e := newCLIEnv(t)
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Commit("one")
	human := "Human <h@example.com>"
	e.run(human, "review")
	e.run(human, "change", "abandon")
	e.run(human, "change", "delete", "1")
	if got := e.run(human, "change", "list", "--all"); got != "" {
		t.Errorf("change list after deleting = %q, want none", got)
	}
	e.run(human, "comment", "-m", "hm")
	e.run(human, "submit")
	if err := e.runErr(human, "change", "delete"); !strings.Contains(err.Error(), "force deletes them") {
		t.Errorf("deleting a reviewed change: %v, want it to need --force", err)
	}
	e.run(human, "change", "delete", "--force")
	if got := e.run(human, "change", "list", "--all"); got != "" {
		t.Errorf("change list after deleting with --force = %q, want none", got)
	}
}

// A new change on a stacked branch is based on its parent, and gr says so.
func TestStackedBranchNotice(t *testing.T) {
	e := newCLIEnv(t)
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "parent")
	e.repo.Commit("parent")
	e.repo.Git("checkout", "-q", "-b", "child")
	e.repo.Commit("child")
	var stdout, stderr bytes.Buffer
	a := &app{stdin: strings.NewReader(""), stdout: &stdout, stderr: &stderr, logPath: e.log}
	defer a.close()
	cmd := a.rootCommand()
	cmd.SetArgs([]string{"--db", e.db, "-C", e.repo.Dir, "--author", "Human", "review"})
	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	want := "change #1 is based on parent, the branch it is stacked on; gr change base or B in the TUI moves it\n"
	if stderr.String() != want {
		t.Errorf("stderr = %q, want %q", stderr.String(), want)
	}
}

// Marks set from the CLI show in gr change show, as text and JSON.
func TestMarkAndUnmark(t *testing.T) {
	e := newCLIEnv(t)
	e.repo.Write("a.txt", gittest.Lines("a"), "b.txt", gittest.Lines("b"))
	root := e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Write("a.txt", gittest.Lines("A"), "b.txt", gittest.Lines("B"))
	both := e.repo.Commit("change both")
	e.repo.Write("a.txt", gittest.Lines("AA"))
	again := e.repo.Commit("change a again")
	agent := "agent"

	e.run(agent, "mark", "--commit", both)
	e.run(agent, "mark", "--commit", again, "-p", "a.txt", "-p", "/COMMIT_MSG")
	e.run(agent, "mark", "-p", "b.txt")
	// Unmarking a file of a marked commit leaves its other files marked.
	e.run(agent, "unmark", "--commit", both, "-p", "b.txt")
	var got reviewedJSON
	if err := json.Unmarshal([]byte(e.run(agent, "mark", "--json", "-p", "a.txt")), &got); err != nil {
		t.Fatal(err)
	}
	want := reviewedJSON{
		Commits: []commitReviewedJSON{
			{
				SHA:     both,
				Subject: "change both",
				Files:   []string{"/COMMIT_MSG", "a.txt"},
			},
			{
				SHA:      again,
				Subject:  "change a again",
				Reviewed: true,
			},
		},
		Diff:      []string{"a.txt", "b.txt"},
		DiffFiles: 2,
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("mark --json mismatch (-want +got):\n%s", diff)
	}

	var show changeDetailJSON
	if err := json.Unmarshal([]byte(e.run(agent, "change", "show", "--json")), &show); err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(want, show.Reviewed); diff != "" {
		t.Errorf("change show --json reviewed mismatch (-want +got):\n%s", diff)
	}

	e.run(agent, "unmark", "-p", "a.txt")
	wantText := "Change #1: feature\n" +
		"open, feature onto main, revision 1 (" + short(root) + ".." + short(again) + ")\n" +
		"Threads: 0 open, 0 addressed, 0 resolved\n" +
		"Reviewed by you: 1 of 2 commits, 1 of 2 files of the whole diff\n" +
		"  commit " + short(both) + " /COMMIT_MSG\n" +
		"  commit " + short(both) + " a.txt\n" +
		"  commit " + short(again) + "\n" +
		"  diff b.txt\n"
	if got := e.run(agent, "change", "show"); got != wantText {
		t.Errorf("change show = %q, want %q", got, wantText)
	}
	// Marks are the author's own.
	if got := e.run("Human", "change", "show"); strings.Contains(got, "Reviewed") {
		t.Errorf("change show for another author = %q, want no marks", got)
	}

	for args, want := range map[string]string{
		"mark":                      "pass --commit, -p, or both",
		"mark -p missing.txt":       "missing.txt is not in the change's diff",
		"mark --commit " + root:     "is not in revision 1",
		"unmark --commit HEAD -p x": "x is not in commit " + short(again),
	} {
		if err := e.runErr(agent, strings.Fields(args)...); !strings.Contains(err.Error(), want) {
			t.Errorf("gr %s: %v, want %q", args, err, want)
		}
	}
}

// The TUI's settings come from the config file, with GR_THEME and GR_GLYPHS over it.
func TestTUIOptions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("[ui]\ntheme = \"colorblind\"\nglyphs = \"ascii\"\nscrolloff = 2\nsidebar_width = 28\nauto_advance = true\n[editor]\nvim = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GR_CONFIG", path)
	t.Setenv("GR_THEME", "")
	t.Setenv("GR_GLYPHS", "nerd")
	c, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	got := tuiOptions(c)
	want := tui.Options{Theme: "colorblind", Glyphs: "nerd", Scrolloff: new(2), SidebarWidth: 28, AutoAdvance: true, Vim: true}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("tuiOptions (-want +got):\n%s", diff)
	}
}

// Every command reads the config file, for git.timeout.
func TestCommandsReadConfig(t *testing.T) {
	e := newCLIEnv(t)
	e.repo.Write("f.txt", "one\n")
	e.repo.Commit("root")
	if err := os.WriteFile(os.Getenv("GR_CONFIG"), []byte("[git]\ntimeout = \"soon\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := e.runErr("me", "threads"); !strings.Contains(err.Error(), "invalid duration") {
		t.Errorf("gr threads with a bad git.timeout: %v", err)
	}
}

// A repository's config files apply over the user's: .gr.toml, then .git/info/gr.toml.
func TestCommandsReadRepoConfig(t *testing.T) {
	e := newCLIEnv(t)
	e.repo.Write("f.txt", "one\n", ".gr.toml", "[git]\ntimeout = \"soon\"\n")
	e.repo.Commit("root")
	if err := e.runErr("me", "threads"); !strings.Contains(err.Error(), ".gr.toml") || !strings.Contains(err.Error(), "invalid duration") {
		t.Errorf("gr threads with a bad git.timeout in .gr.toml: %v", err)
	}
	if err := os.WriteFile(filepath.Join(e.repo.Dir, ".git", "info", "gr.toml"), []byte("[git]\nbogus = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.repo.Write(".gr.toml", "")
	if err := e.runErr("me", "threads"); !strings.Contains(err.Error(), "unknown settings git.bogus") {
		t.Errorf("gr threads with an unknown setting in .git/info/gr.toml: %v", err)
	}
}

// Under an agent, a command that writes as its author needs one given, rather than writing as the
// human's git identity; reading needs none.
func TestAgentsNeedAnAuthor(t *testing.T) {
	e := newCLIEnv(t)
	e.repo.Write("f.txt", "one\n")
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Write("f.txt", "two\n")
	e.repo.Commit("change")
	// The human's identity, which an agent with no author would write as.
	e.repo.Git("config", "user.name", "Human")
	e.repo.Git("config", "user.email", "h@example.com")
	run := func(args ...string) error {
		var stdout, stderr bytes.Buffer
		a := &app{stdin: strings.NewReader(""), stdout: &stdout, stderr: &stderr, logPath: e.log,
			getenv: func(k string) string { return map[string]string{"CLAUDECODE": "1"}[k] }}
		cmd := a.rootCommand()
		cmd.SetArgs(append([]string{"--db", e.db, "-C", e.repo.Dir}, args...))
		return cmd.ExecuteContext(t.Context())
	}
	if err := run("comment", "-m", "as whom?"); err == nil || !strings.Contains(err.Error(), "set GR_AUTHOR") {
		t.Errorf("comment under an agent with no author: %v, want it refused", err)
	}
	if err := run("threads"); err != nil {
		t.Errorf("threads under an agent with no author: %v, want it read", err)
	}
	if err := run("--author", "Claude", "comment", "-m", "as Claude"); err != nil {
		t.Errorf("comment under an agent with an author: %v", err)
	}
}

func TestVersion(t *testing.T) {
	e := newCLIEnv(t)
	if got := e.run("Human", "--version"); got != "gr version dev\n" {
		t.Errorf("gr --version = %q", got)
	}

	tagged := &debug.BuildInfo{Main: debug.Module{Version: "v0.2.0"}}
	devel := &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}}
	got := []string{
		versionOf("v0.3.0", tagged, true),
		versionOf("", tagged, true),
		versionOf("", devel, true),
		versionOf("", nil, false),
	}
	if diff := cmp.Diff([]string{"v0.3.0", "v0.2.0", "dev", "dev"}, got); diff != "" {
		t.Errorf("versions (-want +got):\n%s", diff)
	}
}

func TestChangeBranch(t *testing.T) {
	e := newCLIEnv(t)
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "poc")
	e.repo.Commit("one")
	human := "Human <h@example.com>"
	e.run(human, "comment", "-m", "a start")
	e.run(human, "submit", "-m", "")
	// Made again under a new name rather than renamed, so git has no record to follow.
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Git("branch", "-D", "poc")
	e.run(human, "review")
	if got, want := e.run(human, "change", "list"), "#2\topen\tfeature onto main\tfeature\n#1\topen\tpoc onto main\tpoc\n"; got != want {
		t.Errorf("after the new branch, change list = %q, want %q", got, want)
	}
	e.run(human, "change", "branch", "1")
	if got, want := e.run(human, "change", "list"), "#1\topen\tfeature onto main\tfeature\n"; got != want {
		t.Errorf("after change branch 1, change list = %q, want %q", got, want)
	}
}

func TestFollowRenamedBranch(t *testing.T) {
	e := newCLIEnv(t)
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "poc")
	e.repo.Commit("one")
	human := "Human <h@example.com>"
	e.run(human, "comment", "-m", "a start")
	e.run(human, "submit", "-m", "")
	e.repo.Git("branch", "-m", "poc", "feature")
	e.run(human, "review")
	if got, want := e.run(human, "change", "list"), "#1\topen\tfeature onto main\tfeature\n"; got != want {
		t.Errorf("after renaming poc to feature, change list = %q, want %q", got, want)
	}
	var shown changeDetailJSON
	if err := json.Unmarshal([]byte(e.run(human, "change", "show", "1", "--json")), &shown); err != nil {
		t.Fatal(err)
	}
	want := []eventJSON{{Kind: "branch", From: "poc", To: "feature", How: "renamed", Author: authorJSON{Name: "Human", Email: "h@example.com"}}}
	if diff := cmp.Diff(want, shown.Events, cmpopts.IgnoreFields(eventJSON{}, "CreatedAt")); diff != "" {
		t.Errorf("change show --json events (-want +got):\n%s", diff)
	}
	text := e.run(human, "change", "show", "1")
	if _, moves, _ := strings.Cut(text, "\nHistory:\n"); !strings.HasSuffix(moves, " branch poc -> feature, following a rename, by Human <h@example.com>\n") {
		t.Errorf("change show moves = %q", moves)
	}

	// The name it had still finds it, as a change, a target, or --change.
	for _, args := range [][]string{{"change", "show", "poc"}, {"review", "poc"}, {"change", "show", "--change", "poc"}} {
		if got, _, _ := strings.Cut(e.run(human, args...), "\n"); got != "Change #1: feature" {
			t.Errorf("gr %s = %q, want change #1", strings.Join(args, " "), got)
		}
	}

	// A copy is a branch of its own until moved: the change stays on the branch copied.
	e.repo.Git("branch", "-c", "feature", "copy")
	e.repo.Git("checkout", "-q", "copy")
	e.run(human, "review")
	if got, want := e.run(human, "change", "list"), "#2\topen\tcopy onto main\tcopy\n#1\topen\tfeature onto main\tfeature\n"; got != want {
		t.Errorf("after copying, change list = %q, want %q", got, want)
	}
}

// A change whose branch was reset after a squash merge of several commits stays open, and gr says
// how to close it.
func TestEmptiedChangeNotice(t *testing.T) {
	e := newCLIEnv(t)
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Write("a.txt", "a\n")
	e.repo.Commit("one")
	e.repo.Write("b.txt", "b\n")
	e.repo.Commit("two")
	human := "Human <h@example.com>"
	e.run(human, "review")
	e.repo.Git("checkout", "-q", "main")
	e.repo.Git("merge", "-q", "--squash", "feature")
	e.repo.Commit("one, squashed")
	e.repo.Git("checkout", "-q", "feature")
	e.repo.Git("reset", "-q", "--hard", "main")

	var stdout, stderr bytes.Buffer
	a := &app{stdin: strings.NewReader(""), stdout: &stdout, stderr: &stderr, logPath: e.log}
	defer a.close()
	cmd := a.rootCommand()
	cmd.SetArgs([]string{"--db", e.db, "-C", e.repo.Dir, "--author", human, "review"})
	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	want := "feature has none of change #1's commits now, and main has not got them either; gr change merged or gr change abandon closes it\n"
	if got := stderr.String(); got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
	e.run(human, "change", "merged")
	if got, want := e.run(human, "change", "list", "--all"), "#1\tmerged\tfeature onto main\tfeature\n"; got != want {
		t.Errorf("after gr change merged, change list = %q, want %q", got, want)
	}
}

// A branch that landed while gr was closed, as found by pulling main, lists as merged, unless the
// list reads only what is recorded.
func TestChangeListSeesLanded(t *testing.T) {
	e := newCLIEnv(t)
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Commit("one")
	human := "Human <h@example.com>"
	e.run(human, "review")
	e.repo.Git("checkout", "-q", "main")
	e.repo.Git("merge", "-q", "--ff-only", "feature")

	got := []string{
		e.run(human, "change", "list", "--sync=false"),
		e.run(human, "change", "list"),
		e.run(human, "change", "list", "--all"),
	}
	want := []string{"#1\topen\tfeature onto main\tfeature\n", "", "#1\tmerged\tfeature onto main\tfeature\n"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("change lists (-want +got):\n%s", diff)
	}
}

func TestWalkthrough(t *testing.T) {
	e := newCLIEnv(t)
	e.repo.Write("a.go", gittest.Lines(gittest.Numbered(5)...))
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	lines := gittest.Numbered(5)
	lines[2] = "changed 3"
	e.repo.Write("a.go", gittest.Lines(lines...))
	commit := e.repo.Commit("change line 3")
	file := filepath.Join(t.TempDir(), "walk.json")
	write := func(s string) {
		if err := os.WriteFile(file, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write(`{"title": "x", "chapters": [], "extra": 1}`)
	if err := e.runErr("Agent", "walkthrough", "set", "-F", file); !strings.Contains(err.Error(), `unknown object member name "extra"`) {
		t.Errorf("set with an unknown field: %v", err)
	}

	write(`{
		"title": "Change line 3",
		"summary": "Line 3 was wrong.",
		"conclusion": "Check line 3.",
		"chapters": [{"title": "Fix", "stops": [
			{"title": "The line", "body": "Here.", "importance": "critical",
			 "locations": [{"commit": "` + commit + `", "path": "a.go", "lines": "3"}]}
		]}]
	}`)
	e.run("Agent", "walkthrough", "set", "-F", file)

	var got walkthroughJSON
	if err := json.Unmarshal([]byte(e.run("Human", "walkthrough", "show", "--json")), &got); err != nil {
		t.Fatal(err)
	}
	want := walkthroughJSON{
		Title:      "Change line 3",
		Summary:    "Line 3 was wrong.",
		Conclusion: "Check line 3.",
		Author:     authorJSON{Name: "Agent"},
		WrittenOn:  1,
		Revision:   1,
		Chapters: []chapterJSON{{
			Title: "Fix",
			Stops: []stopJSON{{
				Title:      "The line",
				Body:       "Here.",
				Importance: "critical",
				Locations: []stopLocationJSON{{locationJSON: locationJSON{
					Scope: "commit", Revision: 1, Commit: commit, Path: "a.go", Side: "new", StartLine: 3, EndLine: 3,
					Lines: []string{"changed 3"},
				}}},
			}},
		}},
	}
	if diff := cmp.Diff(want, got, cmp.AllowUnexported(stopLocationJSON{}), cmpopts.IgnoreFields(walkthroughJSON{}, "CreatedAt", "UpdatedAt")); diff != "" {
		t.Errorf("walkthrough show --json (-want +got):\n%s", diff)
	}

	wantText := `Change line 3
by Agent, written on revision 1

Line 3 was wrong.

1. Fix

   1.1 The line [critical]
       at commit ` + commit[:10] + ` a.go:3
       Here.

Wrapping up
   Check line 3.
`
	if diff := cmp.Diff(wantText, e.run("Human", "walkthrough", "show")); diff != "" {
		t.Errorf("walkthrough show (-want +got):\n%s", diff)
	}

	e.run("Agent", "walkthrough", "delete")
	if err := e.runErr("Human", "walkthrough", "show"); !strings.Contains(err.Error(), "has no walkthrough") {
		t.Errorf("show after delete: %v", err)
	}
}

// gr wait waits out a branch with no change yet and its author's own review, and prints the first
// review someone else submits.
func TestWait(t *testing.T) {
	outer := newCLIEnv(t)
	outer.repo.Write("f.txt", "one\n")
	outer.repo.Commit("root")
	outer.repo.Git("checkout", "-q", "-b", "feature")
	outer.repo.Write("f.txt", "two\n")
	outer.repo.Commit("change")
	synctest.Test(t, func(t *testing.T) {
		e := *outer
		e.t = t
		human, agent := "Human <h@example.com>", "agent"
		got := make(chan string)
		go func() { got <- e.run(agent, "wait") }()
		time.Sleep(time.Second)
		e.run(agent, "submit", "-m", "my own")
		time.Sleep(time.Second)
		e.run(human, "submit", "--request-changes", "-m", "fix it")
		want := "review #2 on change #1 by Human <h@example.com>: request_changes\n\nfix it\n"
		if diff := cmp.Diff(want, <-got); diff != "" {
			t.Errorf("wait output mismatch (-want +got):\n%s", diff)
		}
	})
}

// --since counts a review submitted before gr wait started.
func TestWaitSince(t *testing.T) {
	outer := newCLIEnv(t)
	outer.repo.Write("f.txt", "one\n")
	outer.repo.Commit("root")
	outer.repo.Git("checkout", "-q", "-b", "feature")
	outer.repo.Write("f.txt", "two\n")
	outer.repo.Commit("change")
	synctest.Test(t, func(t *testing.T) {
		e := *outer
		e.t = t
		since := time.Now().Format(time.RFC3339Nano)
		time.Sleep(time.Second)
		e.run("Human", "submit", "-m", "looks off")
		want := "review #1 on change #1 by Human: comment\n\nlooks off\n"
		if diff := cmp.Diff(want, e.run("agent", "wait", "--since", since)); diff != "" {
			t.Errorf("wait --since output mismatch (-want +got):\n%s", diff)
		}
	})
}

// A wait for a session takes over from the session's earlier wait, and the next one counts a review
// submitted while none was waiting.
func TestWaitSession(t *testing.T) {
	outer := newCLIEnv(t)
	outer.repo.Write("f.txt", "one\n")
	outer.repo.Commit("root")
	outer.repo.Git("checkout", "-q", "-b", "feature")
	outer.repo.Write("f.txt", "two\n")
	outer.repo.Commit("change")
	synctest.Test(t, func(t *testing.T) {
		e := *outer
		e.t = t
		type result struct {
			out string
			err string
		}
		wait := func() <-chan result {
			c := make(chan result, 1)
			go func() {
				out, _, err := e.exec("agent", "wait", "--session", "s1")
				r := result{out: out}
				if err != nil {
					r.err = err.Error()
				}
				c <- r
			}()
			return c
		}
		first := wait()
		time.Sleep(time.Second)
		second := wait()
		var got []result
		got = append(got, <-first)
		time.Sleep(time.Second)
		e.run("Human", "submit", "-m", "one")
		got = append(got, <-second)
		time.Sleep(time.Second)
		// Submitted while nothing waits, as when the agent is busy.
		e.run("Human", "submit", "-m", "two")
		got = append(got, <-wait())

		want := []result{
			{err: "a later gr wait for this session took over"},
			{out: "review #1 on change #1 by Human: comment\n\none\n"},
			{out: "review #2 on change #1 by Human: comment\n\ntwo\n"},
		}
		if diff := cmp.Diff(want, got, cmp.AllowUnexported(result{})); diff != "" {
			t.Errorf("waits mismatch (-want +got):\n%s", diff)
		}
	})
}

// gr wait counts a reply someone else publishes, not one of the author's own.
func TestWaitReplies(t *testing.T) {
	outer := newCLIEnv(t)
	outer.repo.Write("f.txt", "one\n")
	outer.repo.Commit("root")
	outer.repo.Git("checkout", "-q", "-b", "feature")
	outer.repo.Write("f.txt", "two\n")
	outer.repo.Commit("change")
	synctest.Test(t, func(t *testing.T) {
		e := *outer
		e.t = t
		human := "Human <h@example.com>"
		before := time.Now().Format(time.RFC3339Nano)
		time.Sleep(time.Second)
		e.run(human, "submit", "-m", "fix it")
		time.Sleep(time.Second)
		got := make(chan string)
		go func() { got <- e.run("agent", "wait") }()
		time.Sleep(time.Second)
		e.run("agent", "reply", "r1", "-m", "done")
		time.Sleep(time.Second)
		e.run(human, "reply", "r1", "-m", "not quite")
		want := "reply on thread r1 of change #1 by Human <h@example.com>:\n\nnot quite\n"
		if diff := cmp.Diff(want, <-got); diff != "" {
			t.Errorf("wait output mismatch (-want +got):\n%s", diff)
		}

		var all feedbackJSON
		if err := json.Unmarshal([]byte(e.run("agent", "wait", "--json", "--since", before)), &all); err != nil {
			t.Fatal(err)
		}
		hj := authorJSON{Name: "Human", Email: "h@example.com"}
		wantJSON := feedbackJSON{
			Change:  1,
			Reviews: []reviewJSON{{Seq: 1, Author: hj, State: "submitted", Verdict: "comment", Body: "fix it", Revision: 1}},
			Replies: []replyJSON{{Thread: "r1", Comment: commentJSON{Author: hj, Body: "not quite"}}},
		}
		ignore := cmp.Options{
			cmpopts.IgnoreFields(reviewJSON{}, "ID", "CreatedAt", "SubmittedAt"),
			cmpopts.IgnoreFields(commentJSON{}, "ID", "CreatedAt", "UpdatedAt"),
		}
		if diff := cmp.Diff(wantJSON, all, ignore); diff != "" {
			t.Errorf("wait --json mismatch (-want +got):\n%s", diff)
		}
	})
}

// gr wait returns replies published within wait.settle of each other together, and --settle
// overrides the config.
func TestWaitSettle(t *testing.T) {
	outer := newCLIEnv(t)
	if err := os.WriteFile(os.Getenv("GR_CONFIG"), []byte("[wait]\nsettle = \"1m\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outer.repo.Write("f.txt", "one\n")
	outer.repo.Commit("root")
	outer.repo.Git("checkout", "-q", "-b", "feature")
	outer.repo.Write("f.txt", "two\n")
	outer.repo.Commit("change")
	synctest.Test(t, func(t *testing.T) {
		e := *outer
		e.t = t
		e.run("Human", "submit", "-m", "fix it")
		time.Sleep(time.Second)
		wait := func(args ...string) <-chan string {
			c := make(chan string, 1)
			go func() { c <- e.run("agent", append([]string{"wait"}, args...)...) }()
			time.Sleep(time.Second)
			return c
		}
		var got []string
		settled := wait()
		e.run("Human", "reply", "r1", "-m", "first")
		time.Sleep(30 * time.Second)
		e.run("Human", "reply", "r1", "-m", "second")
		got = append(got, <-settled)
		now := wait("--settle", "0s")
		e.run("Human", "reply", "r1", "-m", "third")
		got = append(got, <-now)

		want := []string{
			"reply on thread r1 of change #1 by Human:\n\nfirst\n\nreply on thread r1 of change #1 by Human:\n\nsecond\n",
			"reply on thread r1 of change #1 by Human:\n\nthird\n",
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("waits mismatch (-want +got):\n%s", diff)
		}
	})
}

func TestWaitTimeout(t *testing.T) {
	outer := newCLIEnv(t)
	outer.repo.Write("f.txt", "one\n")
	outer.repo.Commit("root")
	outer.repo.Git("checkout", "-q", "-b", "feature")
	synctest.Test(t, func(t *testing.T) {
		e := *outer
		e.t = t
		err := e.runErr("agent", "wait", "--timeout", "5m")
		if diff := cmp.Diff("no review or reply in 5m0s", err.Error()); diff != "" {
			t.Errorf("wait error mismatch (-want +got):\n%s", diff)
		}
	})
}
