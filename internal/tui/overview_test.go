package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/google/go-cmp/cmp"

	"github.com/chancez/gr/internal/store"
)

func TestMergeEvents(t *testing.T) {
	base := func(from, to string) store.Event {
		return store.Event{Kind: store.EventBase, From: from, To: to, How: store.ByHand}
	}
	branch := func(from, to string, how store.EventHow) store.Event {
		return store.Event{Kind: store.EventBranch, From: from, To: to, How: how}
	}
	var got []string
	for _, m := range mergeEvents([]store.Event{
		base("main", "parent"),
		branch("poc", "wip", store.ByRename),
		base("parent", "other"),
		branch("wip", "feature", store.ByRename),
		base("other", "main"),
		branch("feature", "final", store.ByHand),
	}) {
		got = append(got, m.label("main"))
	}
	// The base went back where it started; the branch moved by hand once, so it was not only renamed.
	if diff := cmp.Diff([]string{"branch moved: poc -> final (3 moves)"}, got); diff != "" {
		t.Errorf("merged (-want +got):\n%s", diff)
	}

	got = nil
	for _, m := range mergeEvents([]store.Event{base("main", "parent"), branch("poc", "feature", store.ByRename)}) {
		got = append(got, m.label("main"))
	}
	if diff := cmp.Diff([]string{"base changed: main -> parent", "branch renamed: poc -> feature"}, got); diff != "" {
		t.Errorf("one of each (-want +got):\n%s", diff)
	}

	state := func(from, to store.ChangeState, how store.EventHow) store.Event {
		return store.Event{Kind: store.EventState, From: string(from), To: string(to), How: how}
	}
	labels := func(events ...store.Event) []string {
		var out []string
		for _, m := range mergeEvents(events) {
			out = append(out, m.label("main"))
		}
		return out
	}
	got = nil
	for _, run := range [][]store.Event{
		{state(store.ChangeOpen, store.ChangeMerged, store.Detected)},
		{state(store.ChangeOpen, store.ChangeMerged, store.ByHand)},
		{state(store.ChangeOpen, store.ChangeAbandoned, store.ByHand)},
		{state(store.ChangeMerged, store.ChangeOpen, store.ByHand)},
		// Abandoned and opened again before anyone looked is nothing.
		{state(store.ChangeOpen, store.ChangeAbandoned, store.ByHand), state(store.ChangeAbandoned, store.ChangeOpen, store.ByHand)},
	} {
		got = append(got, labels(run...)...)
	}
	if diff := cmp.Diff([]string{"merged into main", "marked merged", "abandoned", "reopened"}, got); diff != "" {
		t.Errorf("states (-want +got):\n%s", diff)
	}
}

// Moves show in the overview between the reviews they came between, merged where no review
// separates them.
func TestOverviewShowsEvents(t *testing.T) {
	e := newTUIEnv(t)
	ctx := t.Context()
	e.repo.Git("branch", "a", "main")
	e.repo.Git("branch", "b", "main")
	c := e.chg
	var err error
	for _, base := range []string{"a", "main"} {
		if c, _, err = e.svc.SetBase(ctx, c, base); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.svc.Submit(ctx, c, store.VerdictComment, "first"); err != nil {
		t.Fatal(err)
	}
	for _, base := range []string{"a", "b"} {
		if c, _, err = e.svc.SetBase(ctx, c, base); err != nil {
			t.Fatal(err)
		}
	}
	e.repo.Git("branch", "-m", "feature", "feat")
	if _, _, err := e.svc.SetBranch(ctx, c, "feat", store.ByRename); err != nil {
		t.Fatal(err)
	}
	e.drain(e.m.loadCmd())
	e.openNav("Overview")

	var got []string
	for _, l := range strings.Split(e.screen(), "\n") {
		_, rest, _ := strings.Cut(ansi.Strip(l), "|")
		rest = strings.TrimSpace(rest)
		if strings.HasPrefix(rest, "---") || strings.Contains(rest, "Review #") {
			got = append(got, strings.TrimRight(rest, "- "))
		}
	}
	want := []string{
		// a and back to main before the review moved nothing.
		"v Review #1  Human  commented  revision 1",
		"--- base changed: main -> b (2 moves)",
		"--- branch renamed: feature -> feat",
	}
	for i := range got {
		if i < len(want) && strings.HasPrefix(got[i], want[i]) {
			got[i] = want[i]
		}
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("overview timeline (-want +got):\n%s", diff)
	}
}

// Merging the branch into its base while the change is open shows it merged, in the timeline too.
func TestMergeSeenWhileOpen(t *testing.T) {
	e := newTUIEnv(t)
	e.repo.Git("checkout", "-q", "main")
	e.repo.Git("merge", "-q", "--ff-only", "feature")
	e.repo.Git("checkout", "-q", "feature")
	_, cmd := e.m.Update(e.m.refreshCmd(true)())
	if cmd == nil {
		t.Fatal("moving the base read nothing again")
	}
	e.drain(cmd)
	e.openNav("Overview")
	type seen struct {
		State  store.ChangeState
		Status string
		Merged bool
	}
	got := seen{State: e.m.data.change.State, Status: e.m.status, Merged: strings.Contains(e.screen(), "--- merged into main ---")}
	if diff := cmp.Diff(seen{State: store.ChangeMerged, Status: "change #1 merged into main", Merged: true}, got); diff != "" {
		t.Errorf("after merging (-want +got):\n%s", diff)
	}
}

// tick runs one refresh, as the TUI's timer does, and what it starts.
func (e *tuiEnv) tick() {
	e.t.Helper()
	_, cmd := e.m.Update(e.m.refreshCmd(true)())
	e.drain(cmd)
}

// A branch emptied without landing, as reset to drop its work, asks whether the change merged.
func TestEmptiedBranchAsks(t *testing.T) {
	e := newTUIEnv(t)
	e.repo.Git("reset", "-q", "--hard", "main")
	e.tick()
	type asked struct {
		Mode   mode
		Prompt string
		State  store.ChangeState
	}
	got := asked{Mode: e.m.mode, Prompt: e.m.confirm.prompt, State: e.m.data.change.State}
	want := asked{Mode: modeConfirm, Prompt: "feature has none of #1's commits, and main has not got them: was it merged?", State: store.ChangeOpen}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("after the reset (-want +got):\n%s", diff)
	}
	// Later leaves it open, and is not asked again for the same revision.
	e.pressRun("esc")
	e.tick()
	if diff := cmp.Diff(asked{Mode: modeNormal, State: store.ChangeOpen}, asked{Mode: e.m.mode, Prompt: e.m.confirm.prompt, State: e.m.data.change.State}); diff != "" {
		t.Errorf("after later (-want +got):\n%s", diff)
	}
}

func TestEmptiedBranchAbandoned(t *testing.T) {
	e := newTUIEnv(t)
	e.repo.Git("reset", "-q", "--hard", "main")
	e.tick()
	e.pressRun("n")
	e.drain(e.m.loadCmd())
	if got := e.m.data.change.State; got != store.ChangeAbandoned {
		t.Errorf("after n: change is %s, want abandoned", got)
	}
}

// Work on a merged change's branch is offered a new change.
func TestNewWorkAfterMerge(t *testing.T) {
	e := newTUIEnv(t)
	e.repo.Git("checkout", "-q", "main")
	e.repo.Git("merge", "-q", "--ff-only", "feature")
	e.repo.Git("checkout", "-q", "feature")
	e.tick()
	if e.m.mode != modeNormal || e.m.data.change.State != store.ChangeMerged {
		t.Fatalf("after merging: mode %d, state %s; want no question, merged", e.m.mode, e.m.data.change.State)
	}
	e.repo.Write("next.go", "package main\n")
	e.repo.Commit("next")
	e.tick()
	if want := "feature has 1 new commit since #1 merged. Open a new change for them?"; e.m.mode != modeConfirm || e.m.confirm.prompt != want {
		t.Fatalf("after new work: mode %d prompt %q, want %q", e.m.mode, e.m.confirm.prompt, want)
	}
	e.pressRun("y")
	type shown struct {
		Seq    int
		State  store.ChangeState
		Status string
	}
	c := e.m.data.change
	if diff := cmp.Diff(shown{Seq: 2, State: store.ChangeOpen, Status: "change #2 for feature's new work"}, shown{c.Seq, c.State, e.m.status}); diff != "" {
		t.Errorf("after y (-want +got):\n%s", diff)
	}
}

// A question about new work that is dismissed, or that came while a picker was open, leaves the
// overview saying so, with a button that opens the new change; the waiting one is asked once the
// picker closes.
func TestNewWorkStaysOffered(t *testing.T) {
	e := newTUIEnv(t)
	e.repo.Git("checkout", "-q", "main")
	e.repo.Git("merge", "-q", "--ff-only", "feature")
	e.repo.Git("checkout", "-q", "feature")
	e.tick()
	e.repo.Write("next.go", "package main\n")
	e.repo.Commit("next")

	// The work turns up while the picker is open: not asked over it, and asked once it closes.
	e.press("w")
	e.tick()
	asked := []bool{e.m.mode == modeConfirm}
	e.pressRun("esc")
	e.tick()
	asked = append(asked, e.m.mode == modeConfirm)
	if diff := cmp.Diff([]bool{false, true}, asked); diff != "" {
		t.Errorf("asked over the picker, then after it (-want +got):\n%s", diff)
	}

	// Dismissed, it stays in the overview's details, with its button.
	e.press("j")
	e.tick()
	e.openNav("Overview")
	line := ""
	for _, l := range strings.Split(e.screen(), "\n") {
		if strings.Contains(l, "new commit since") {
			_, line, _ = strings.Cut(l, "| ")
			line = strings.TrimSpace(line)
		}
	}
	if want := "#1 merged into main; feature has 1 new commit since   + New change"; line != want {
		t.Errorf("details line = %q, want %q", line, want)
	}
	e.click("pinned", actOpenNewWork.Title)
	if c := e.m.data.change; c.Seq != 2 || c.State != store.ChangeOpen {
		t.Errorf("after its button: change #%d %s, want #2 open", c.Seq, c.State)
	}
}

// A base rewritten under the branch, as main reset to drop a commit the branch is on, holds the
// change at the base it had, and says so.
func TestBaseRewrittenShows(t *testing.T) {
	e := newTUIEnv(t)
	e.repo.Git("checkout", "-q", "main")
	e.repo.Write("other.go", "package main\n")
	moved := e.repo.Commit("main moves")
	e.repo.Git("checkout", "-q", "feature")
	e.repo.Git("rebase", "-q", "main")
	e.tick()
	e.repo.Git("checkout", "-q", "main")
	e.repo.Git("reset", "-q", "--hard", "main~1")
	e.repo.Write("other.go", "package other\n")
	e.repo.Commit("main moves, rewritten")
	e.repo.Git("checkout", "-q", "feature")
	e.tick()
	e.openNav("Overview")
	type shown struct {
		Base      string
		Rewritten bool
		Line      bool
		Status    bool
	}
	screen := e.screen()
	got := shown{
		Base:      e.m.data.revision.BaseSHA,
		Rewritten: e.m.data.baseRewritten,
		Line:      strings.Contains(screen, "main was rewritten; #1 shows feature from its old base until it is rebased onto main"),
		Status:    strings.Contains(screen, "base rewritten"),
	}
	want := shown{
		Base:      moved,
		Rewritten: true,
		Line:      true,
		Status:    true,
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("after main was rewritten (-want +got):\n%s\n%s", diff, screen)
	}
}
