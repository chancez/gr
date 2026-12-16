package tui

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/google/go-cmp/cmp"

	"github.com/chancez/gr/internal/anchor"
	"github.com/chancez/gr/internal/git"
	"github.com/chancez/gr/internal/gittest"
	"github.com/chancez/gr/internal/review"
	"github.com/chancez/gr/internal/store"
	"github.com/chancez/gr/internal/tui/cells"
	"github.com/chancez/gr/internal/tui/look"
)

type tuiEnv struct {
	t     *testing.T
	repo  *gittest.Repo
	svc   *review.Service
	m     *model
	chg   store.Change
	store *store.Store
}

func newTUIEnv(t *testing.T, opts ...store.Option) *tuiEnv {
	t.Helper()
	r := gittest.New(t)
	r.Write("main.go", gittest.Lines("package main", "", "func main() {", "\tprintln(\"hi\")", "}"))
	r.Commit("root")
	r.Git("checkout", "-q", "-b", "feature")
	r.Write("main.go", gittest.Lines("package main", "", "func main() {", "\tprintln(\"hello\")", "}"))
	r.Commit("say hello\n\nLonger explanation.")

	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "gr.db"), opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	g, err := git.Open(t.Context(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := review.Open(t.Context(), st, g, store.Author{Name: "Human", Email: "h@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	target, err := svc.ParseTarget(t.Context(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	chg, _, err := svc.EnsureChange(t.Context(), target)
	if err != nil {
		t.Fatal(err)
	}
	m, err := newModel(t.Context(), svc, chg)
	if err != nil {
		t.Fatal(err)
	}
	m.syncLoads = true
	// ASCII, as a model starts, so tests read the screen as text; the golden screens cover the
	// other glyphs.
	m.glyphsSet = true
	t.Cleanup(m.close)
	e := &tuiEnv{t: t, repo: r, svc: svc, m: m, chg: chg, store: st}
	e.m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	e.drain(m.loadCmd())
	return e
}

// drain runs a command that is known to finish quickly and feeds its message back, following the
// chain of data loads it starts.
func (e *tuiEnv) drain(cmd tea.Cmd) {
	e.t.Helper()
	for cmd != nil {
		msg := cmd()
		switch msg.(type) {
		case dataMsg, opMsg, movedMsg, openedMsg, pulledMsg:
			_, cmd = e.m.Update(msg)
		default:
			return
		}
	}
}

func keyMsg(s string) tea.KeyPressMsg {
	switch s {
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}
	case "ctrl+pgup":
		return tea.KeyPressMsg{Code: tea.KeyPgUp, Mod: tea.ModCtrl}
	case "ctrl+pgdown":
		return tea.KeyPressMsg{Code: tea.KeyPgDown, Mod: tea.ModCtrl}
	case "ctrl+shift+pgup":
		return tea.KeyPressMsg{Code: tea.KeyPgUp, Mod: tea.ModCtrl | tea.ModShift}
	case "ctrl+shift+pgdown":
		return tea.KeyPressMsg{Code: tea.KeyPgDown, Mod: tea.ModCtrl | tea.ModShift}
	}
	if rest, ok := strings.CutPrefix(s, "alt+"); ok {
		return tea.KeyPressMsg{Code: rune(rest[0]), Mod: tea.ModAlt}
	}
	if rest, ok := strings.CutPrefix(s, "ctrl+"); ok {
		return tea.KeyPressMsg{Code: rune(rest[0]), Mod: tea.ModCtrl}
	}
	r := rune(s[0])
	return tea.KeyPressMsg{Code: r, Text: s}
}

// press sends keys, ignoring the commands they return.
func (e *tuiEnv) press(keys ...string) {
	for _, k := range keys {
		e.m.Update(keyMsg(k))
	}
}

// pressRun sends one key and drains its command.
func (e *tuiEnv) pressRun(k string) {
	e.t.Helper()
	_, cmd := e.m.Update(keyMsg(k))
	e.drain(cmd)
}

func (e *tuiEnv) screen() string { return ansi.Strip(e.m.render()) }

func (e *tuiEnv) typeText(s string) {
	for _, r := range s {
		e.m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

// openNav opens the view whose sidebar label contains s.
func (e *tuiEnv) openNav(s string) {
	e.t.Helper()
	for i, it := range e.m.viewsNav.items {
		if strings.Contains(it.label, s) {
			e.m.viewsNav.pos = i
			e.m.openView()
			return
		}
	}
	e.t.Fatalf("no nav item %q", s)
}

func (e *tuiEnv) cursorTo(match func(row) bool) {
	e.t.Helper()
	for i, r := range e.m.main.rows {
		if match(r) {
			e.m.main.cursor = i
			e.m.main.ensureVisible()
			return
		}
	}
	e.t.Fatal("no matching row")
}

func addedLine(r row) bool { return r.kind == rowLine && r.line != nil && r.line.Kind == git.LineAdded }

func TestOverview(t *testing.T) {
	e := newTUIEnv(t)
	screen := e.screen()
	for _, want := range []string{"#1 feature", "Overview", "All changes", "say h", "Threads: 0 open"} {
		if !strings.Contains(screen, want) {
			t.Errorf("overview missing %q:\n%s", want, screen)
		}
	}
}

func TestCommentOnLineAndSubmit(t *testing.T) {
	e := newTUIEnv(t)
	e.openNav("say hello")
	e.cursorTo(func(r row) bool { return addedLine(r) && r.file == 1 })
	e.press("c")
	if e.m.mode != modeCompose || !strings.Contains(e.m.compose.title, "main.go:4") {
		t.Fatalf("composer not open on main.go:4: mode %d title %q", e.m.mode, e.m.compose.title)
	}
	e.typeText("Why the change?")
	e.pressRun("ctrl+s")

	threads, err := e.svc.Threads(t.Context(), e.chg, review.ThreadFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(threads) != 1 || threads[0].Comments[0].Body != "Why the change?" || threads[0].Location.StartLine != 4 {
		t.Fatalf("threads after commenting = %+v", threads)
	}
	if screen := e.screen(); !strings.Contains(screen, "Why the change?") || !strings.Contains(screen, "draft") {
		t.Errorf("thread not shown inline as a draft:\n%s", screen)
	}

	e.press("S")
	if e.m.mode != modeVerdict {
		t.Fatalf("mode after S = %d, want verdict", e.m.mode)
	}
	e.press("r")
	e.typeText("Needs work")
	e.pressRun("ctrl+s")
	reviews, err := e.svc.Reviews(t.Context(), e.chg)
	if err != nil {
		t.Fatal(err)
	}
	if len(reviews) != 1 || reviews[0].State != store.ReviewSubmitted || reviews[0].Verdict != store.VerdictRequestChanges || reviews[0].Body != "Needs work" {
		t.Errorf("reviews after submit = %+v", reviews)
	}
}

func TestRangeSelection(t *testing.T) {
	e := newTUIEnv(t)
	e.openNav("All changes")
	e.cursorTo(func(r row) bool { return r.kind == rowLine && r.line != nil && r.line.NewLine == 3 })
	e.press("v", "j", "j", "j", "c")
	if !strings.Contains(e.m.compose.title, "main.go:3-5") {
		t.Errorf("range comment title = %q, want main.go:3-5", e.m.compose.title)
	}
}

func TestCommentOnCommitMessageAndThreadActions(t *testing.T) {
	e := newTUIEnv(t)
	e.openNav("say hello")
	// The message's lines are the commit header's.
	e.cursorTo(func(r row) bool { return addedLine(r) && r.file == 0 })
	e.press("c")
	e.typeText("subject nit")
	e.pressRun("ctrl+s")

	e.cursorTo(func(r row) bool { return r.kind == rowThread })
	e.press("r")
	e.typeText("reply")
	e.pressRun("ctrl+s")
	e.cursorTo(func(r row) bool { return r.kind == rowThread })
	e.pressRun("x")

	threads, err := e.svc.Threads(t.Context(), e.chg, review.ThreadFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(threads) != 1 {
		t.Fatalf("threads = %+v", threads)
	}
	got := threads[0]
	if got.Location.Path != review.CommitMsgPath || got.State != store.ThreadResolved || len(got.Comments) != 2 {
		t.Errorf("thread = %+v", got)
	}
}

func TestSplitView(t *testing.T) {
	e := newTUIEnv(t)
	e.openNav("All changes")
	e.press("s")
	screen := e.screen()
	if !strings.Contains(screen, `println("hi")`) || !strings.Contains(screen, `println("hello")`) {
		t.Fatalf("split view missing a side:\n%s", screen)
	}
	for _, line := range strings.Split(screen, "\n") {
		if strings.Contains(line, `println("hi")`) && !strings.Contains(line, `println("hello")`) {
			t.Errorf("old and new lines are not side by side: %q", line)
		}
	}
}

func TestLiveRefresh(t *testing.T) {
	e := newTUIEnv(t)
	// Another process comments.
	other, err := review.Open(t.Context(), e.store, e.svc.Git(), store.Author{Name: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.StartThread(t.Context(), e.chg, review.NewThread{Scope: store.ScopeChange, Body: "from the agent"}); err != nil {
		t.Fatal(err)
	}
	if _, err := other.Submit(t.Context(), e.chg, store.VerdictComment, ""); err != nil {
		t.Fatal(err)
	}
	msg := e.m.refreshCmd(true)().(refreshMsg)
	if !msg.changed {
		t.Fatal("refresh did not notice another connection's write")
	}
	_, cmd := e.m.Update(msg)
	e.drain(cmd)
	if !strings.Contains(e.screen(), "from the agent") {
		t.Errorf("refreshed overview missing the agent's comment:\n%s", e.screen())
	}

	// A new commit on the branch is noticed too.
	e.repo.Write("new.go", "package main\n")
	e.repo.Commit("add file")
	msg = e.m.refreshCmd(true)().(refreshMsg)
	if !msg.headMoved {
		t.Fatal("refresh did not notice the branch moving")
	}
	_, cmd = e.m.Update(msg)
	e.drain(cmd)
	if e.m.data.revision.Seq != 2 {
		t.Errorf("revision after the branch moved = %d, want 2", e.m.data.revision.Seq)
	}
}

// A tick while a refresh, or the load it started, still runs starts no other refresh.
func TestRefreshesDoNotOverlap(t *testing.T) {
	e := newTUIEnv(t)
	synctest.Test(t, func(t *testing.T) {
		// tick gives the model a tick, and reports whether it started a refresh, and the refresh.
		tick := func() (bool, tea.Cmd) {
			_, cmd := e.m.Update(tickMsg{})
			batch, ok := cmd().(tea.BatchMsg)
			if !ok {
				return false, nil
			}
			return true, batch[0]
		}
		var started []bool
		ok, refresh := tick()
		started = append(started, ok)
		ok, _ = tick()
		started = append(started, ok)
		e.m.Update(refresh())
		ok, refresh = tick()
		started = append(started, ok)

		// The branch moves, so the refresh starts a load.
		e.repo.Write("new.go", "package main\n")
		e.repo.Commit("add file")
		_, load := e.m.Update(refresh())
		ok, _ = tick()
		started = append(started, ok)
		e.m.Update(load())
		ok, _ = tick()
		started = append(started, ok)

		if diff := cmp.Diff([]bool{true, false, true, false, true}, started); diff != "" {
			t.Errorf("refreshes started by each tick (-want +got):\n%s", diff)
		}
	})
}

// While the terminal is not focused, a tick looks at git only every blurredPoll, and focus brings
// the next tick to look again.
func TestBlurredRefreshesSkipGit(t *testing.T) {
	e := newTUIEnv(t)
	synctest.Test(t, func(t *testing.T) {
		// tick gives the model a tick, and reports whether its refresh saw the branch move.
		tick := func() bool {
			_, cmd := e.m.Update(tickMsg{})
			msg := cmd().(tea.BatchMsg)[0]().(refreshMsg)
			// Not applied, so the branch moving is seen again on the next look.
			e.m.polling = false
			return msg.headMoved
		}
		e.m.Update(tea.BlurMsg{})
		var moved []bool
		moved = append(moved, tick())
		e.repo.Write("new.go", "package main\n")
		e.repo.Commit("add file")
		moved = append(moved, tick())
		time.Sleep(blurredPoll)
		moved = append(moved, tick())
		moved = append(moved, tick())
		e.m.Update(tea.FocusMsg{})
		moved = append(moved, tick())

		if diff := cmp.Diff([]bool{false, false, true, false, true}, moved); diff != "" {
			t.Errorf("branch moving seen by each tick (-want +got):\n%s", diff)
		}
	})
}

func TestPairLines(t *testing.T) {
	lines := []git.Line{
		{Kind: git.LineContext, Text: "a"},
		{Kind: git.LineDeleted, Text: "b"},
		{Kind: git.LineDeleted, Text: "c"},
		{Kind: git.LineAdded, Text: "B"},
		{Kind: git.LineContext, Text: "d"},
		{Kind: git.LineAdded, Text: "e"},
	}
	var got [][2]string
	for _, p := range pairLines(lines) {
		var pair [2]string
		for i, l := range p {
			if l != nil {
				pair[i] = l.Text
			}
		}
		got = append(got, pair)
	}
	want := [][2]string{{"a", "a"}, {"b", "B"}, {"c", ""}, {"d", "d"}, {"", "e"}}
	if len(got) != len(want) {
		t.Fatalf("pairLines = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("pairLines = %v, want %v", got, want)
			break
		}
	}
}

func TestFocusMovesBetweenPanes(t *testing.T) {
	e := newTUIEnv(t)
	e.openNav("say hello")
	if e.m.focus != focusMain {
		t.Fatalf("initial focus = %d, want main", e.m.focus)
	}
	// h goes to the file list by default, and h again stays in the sidebar.
	e.press("h", "h")
	if e.m.focus != focusFiles {
		t.Errorf("focus after h h from main = %d, want files", e.m.focus)
	}
	e.press("ctrl+k")
	if e.m.focus != focusViews {
		t.Errorf("focus after ctrl+k = %d, want the change list", e.m.focus)
	}
	e.press("l")
	if e.m.focus != focusMain {
		t.Errorf("focus after l from the change list = %d, want main", e.m.focus)
	}
	// h returns to the section used last.
	e.press("h")
	if e.m.focus != focusViews {
		t.Errorf("focus after h = %d, want the change list again", e.m.focus)
	}
	e.press("ctrl+j", "l")
	if e.m.focus != focusMain {
		t.Errorf("focus after ctrl+j l = %d, want main", e.m.focus)
	}
	e.press("h", "right")
	if e.m.focus != focusMain {
		t.Errorf("focus after h right = %d, want main", e.m.focus)
	}

	// In split mode, h goes to the old side before leaving the pane.
	e.press("s", "l", "h")
	if e.m.focus != focusMain || e.m.main.side != "old" {
		t.Errorf("after h in split: focus %d side %s, want main and old", e.m.focus, e.m.main.side)
	}
	e.press("h")
	if e.m.focus != focusFiles {
		t.Errorf("focus after h on the old side = %d, want files", e.m.focus)
	}
}

func TestPaneHeaders(t *testing.T) {
	e := newTUIEnv(t)
	e.openNav("say hello")
	lines := strings.Split(e.screen(), "\n")
	if !strings.Contains(lines[0], "Change #1") || !strings.Contains(lines[0], "Commit 1 of 1") {
		t.Errorf("first line lacks the sidebar and main headers: %q", lines[0])
	}
	if !strings.Contains(e.screen(), " Files") {
		t.Errorf("files section header missing:\n%s", e.screen())
	}
}

func TestSidebarOrderAndFileList(t *testing.T) {
	e := newTUIEnv(t)
	var labels []string
	for _, it := range e.m.viewsNav.items {
		labels = append(labels, it.label)
	}
	want := []string{"Overview", "say hello", "All changes"}
	if len(labels) != len(want) {
		t.Fatalf("views = %q, want %q", labels, want)
	}
	for i := range want {
		if !strings.Contains(labels[i], want[i]) {
			t.Errorf("views = %q, want %q", labels, want)
		}
	}
	e.openNav("say hello")
	if got := len(e.m.filesNav.items); got != 1 {
		t.Errorf("files for the commit = %d, want 1: main.go, as the message is the commit's header", got)
	}
}

func TestDragSidebar(t *testing.T) {
	e := newTUIEnv(t)
	nw, _, _ := e.m.layoutSizes()
	e.m.Update(tea.MouseClickMsg{X: nw, Y: 3, Button: tea.MouseLeft})
	e.m.Update(tea.MouseMotionMsg{X: nw + 10, Y: 3, Button: tea.MouseLeft})
	e.m.Update(tea.MouseReleaseMsg{X: nw + 10, Y: 3, Button: tea.MouseLeft})
	if got, _, _ := e.m.layoutSizes(); got != nw+10 {
		t.Errorf("sidebar width after drag = %d, want %d", got, nw+10)
	}
}

func TestSidebarTruncates(t *testing.T) {
	l := navList{items: []navItem{{label: "a very long label that does not fit"}}}
	got := ansi.Strip(l.render(look.New(true, ThemeDefault), "T", 12, 2, false)[1])
	if got != "a very lo..." {
		t.Errorf("truncated label = %q", got)
	}
}

func TestFileLabelsKeepTheirEnd(t *testing.T) {
	l := navList{items: []navItem{{prefix: "M ", label: "internal/anchor/anchor_test.go"}}}
	got := ansi.Strip(l.render(look.New(true, ThemeDefault), "T", 20, 2, false)[1])
	if got != "M .../anchor_test.go" {
		t.Errorf("file label = %q", got)
	}
}

func TestCommitAndHunkNavigation(t *testing.T) {
	e := newTUIEnv(t)
	lines := gittest.Numbered(30)
	e.repo.Write("long.txt", gittest.Lines(lines...))
	e.repo.Commit("add long file")
	lines[1], lines[27] = "changed 2", "changed 28"
	e.repo.Write("long.txt", gittest.Lines(lines...))
	second := e.repo.Commit("edit both ends")
	e.drain(e.m.loadCmd())

	e.press("}")
	if v := e.m.views[e.m.current]; v.kind != viewCommit || v.commit.Subject() != "say hello" {
		t.Fatalf("} from the overview opened %q", e.m.viewLabel(v))
	}
	e.press("}", "}", "}")
	if v := e.m.views[e.m.current]; v.commit.SHA != second {
		t.Fatalf("} past the last commit opened %q, want the last commit", e.m.viewLabel(v))
	}
	e.press("{")
	if v := e.m.views[e.m.current]; v.commit.Subject() != "add long file" {
		t.Errorf("{ opened %q", e.m.viewLabel(v))
	}
	e.press("}")

	e.cursorTo(func(r row) bool { return r.kind == rowFile && r.file == 1 })
	var hunks []int
	for range 3 {
		e.press("J")
		if r := e.m.main.rows[e.m.main.cursor]; r.kind == rowHunk {
			hunks = append(hunks, r.hunk.NewStart)
		}
	}
	if len(hunks) != 3 || hunks[0] == hunks[1] || hunks[1] != hunks[2] {
		t.Errorf("hunk starts visited by J = %v, want two distinct hunks then a stop", hunks)
	}
	e.press("K")
	if r := e.m.main.rows[e.m.main.cursor]; r.kind != rowHunk || r.hunk.NewStart != hunks[0] {
		t.Errorf("K did not go back to the first hunk")
	}
}

func TestMarkReviewedAdvances(t *testing.T) {
	e := newTUIEnv(t)
	e.repo.Write("other.go", "package main\n")
	e.repo.Commit("add other")
	e.drain(e.m.loadCmd())
	e.openNav("say hello")
	e.press("+")
	if !e.m.autoAdvance {
		t.Fatal("+ did not turn auto-advance on")
	}

	// Mark main.go, its one file: the commit is done and the next one opens.
	e.cursorTo(func(r row) bool { return r.kind == rowFile && r.file == 1 })
	e.pressRun("m")
	if v := e.m.views[e.m.current]; v.kind != viewCommit || v.commit.Subject() != "add other" {
		t.Fatalf("after reviewing every file, view is %q, want the next commit", e.m.viewLabel(v))
	}
	reviewedItem := false
	for _, it := range e.m.viewsNav.items {
		if strings.Contains(it.label, "say hello") {
			reviewedItem = e.m.r.th.TextOf(it.badge...) == e.m.r.th.Glyph(look.GlyphReviewed)
		}
	}
	if !reviewedItem || !strings.Contains(e.screen(), "1/2 commits reviewed") {
		t.Errorf("commit not shown as reviewed:\n%s", e.screen())
	}

	// M reviews the whole commit.
	e.pressRun("M")
	if !strings.Contains(e.screen(), "2/2 commits reviewed") {
		t.Errorf("M did not review the commit:\n%s", e.screen())
	}

	// Marks persist.
	marks, err := e.svc.Marks(t.Context(), e.chg)
	if err != nil {
		t.Fatal(err)
	}
	if len(marks) != 2 {
		t.Errorf("stored marks = %v, want main.go and one commit", marks)
	}

	// Turned off, marking stays put, and unmarking a commit's one file leaves it unreviewed.
	e.press("+")
	e.openNav("say hello")
	e.cursorTo(func(r row) bool { return r.kind == rowFile && r.file == 1 })
	e.pressRun("m")
	if v := e.m.views[e.m.current]; e.m.fileReviewed(v, 1) || e.m.viewReviewed(v) {
		t.Errorf("after unmarking main.go: main.go reviewed %v, commit reviewed %v", e.m.fileReviewed(v, 1), e.m.viewReviewed(v))
	}
}

func TestExpandReviewedFile(t *testing.T) {
	e := newTUIEnv(t)
	e.openNav("All changes")
	e.cursorTo(func(r row) bool { return r.kind == rowFile })
	e.pressRun("m")
	e.cursorTo(func(r row) bool { return r.kind == rowFile })
	if len(e.m.main.rows) != 2 {
		t.Fatalf("collapsed view has %d rows, want only the view's bar and the file header", len(e.m.main.rows))
	}
	e.press("enter")
	if len(e.m.main.rows) == 2 {
		t.Error("enter did not expand the reviewed file")
	}
}

// A file the ignore files match starts collapsed, marked ignored, and enter expands it. The file
// list folds it under one entry, which enter or a click shows and folds again.
func TestIgnoredFile(t *testing.T) {
	e := newTUIEnv(t)
	e.repo.Write(review.IgnoreFile, "*.go\n")
	e.drain(e.m.reloadCmd())
	e.openNav("All changes")
	e.cursorTo(func(r row) bool { return r.kind == rowFile })
	type result struct {
		Rows    int
		Ignored bool
		Header  bool
		Files   []string
		Sel     string
	}
	state := func() result {
		r := e.m.main.rows[e.m.main.cursor]
		var files []string
		for _, it := range e.m.filesNav.items {
			files = append(files, it.prefix+it.label)
		}
		return result{
			Rows:    len(e.m.main.rows),
			Ignored: r.ignored,
			Header:  strings.Contains(e.screen(), "main.go  +1 -1  ignored  collapsed"),
			Files:   files,
			Sel:     e.m.filesNav.items[e.m.filesNav.pos].label,
		}
	}
	// The view's bar, and the file's header.
	want := result{Rows: 2, Ignored: true, Header: true, Files: []string{"> 1 ignored"}, Sel: "1 ignored"}
	if diff := cmp.Diff(want, state()); diff != "" {
		t.Errorf("ignored file (-want +got):\n%s", diff)
	}

	e.m.setFocus(focusFiles)
	e.press("enter")
	want.Files = []string{"v 1 ignored", "M main.go"}
	if diff := cmp.Diff(want, state()); diff != "" {
		t.Errorf("after enter on the ignored entry (-want +got):\n%s", diff)
	}
	e.press("j")
	if got := state().Sel; got != "main.go" {
		t.Errorf("selected %q after j, want main.go", got)
	}
	// A click folds it again.
	for y, line := range strings.Split(e.screen(), "\n") {
		if strings.Contains(line, "v 1 ignored") {
			e.m.Update(tea.MouseClickMsg{X: 2, Y: y, Button: tea.MouseLeft})
		}
	}
	if got := state().Files; !cmp.Equal(got, []string{"> 1 ignored"}) {
		t.Errorf("files after a click on the ignored entry = %q, want it folded", got)
	}

	e.m.setFocus(focusMain)
	e.cursorTo(func(r row) bool { return r.kind == rowFile })
	e.press("enter")
	if got := state(); got.Rows == 1 {
		t.Error("enter did not expand the ignored file")
	}
}

// A file the change's .gitattributes marks generated or vendored is ignored, in the whole diff and
// in the commit that adds it.
func TestAttributedFileIgnored(t *testing.T) {
	e := newTUIEnv(t)
	e.repo.Write(".gitattributes", "gen.go linguist-generated\nvendor/** linguist-vendored\n")
	e.repo.Write("gen.go", "package main\n")
	e.repo.Write("vendor/v.go", "package v\n")
	e.repo.Commit("generate")
	e.drain(e.m.loadCmd())
	files := func() []string {
		var files []string
		for _, it := range e.m.filesNav.items {
			files = append(files, it.prefix+it.label)
		}
		return files
	}
	e.openNav("All changes")
	if diff := cmp.Diff([]string{"A .gitattributes", "M main.go", "> 2 ignored"}, files()); diff != "" {
		t.Errorf("whole diff's files (-want +got):\n%s", diff)
	}
	e.openNav("generate")
	if diff := cmp.Diff([]string{"A .gitattributes", "> 2 ignored"}, files()); diff != "" {
		t.Errorf("commit's files (-want +got):\n%s", diff)
	}
}

func TestAllChangesToggle(t *testing.T) {
	e := newTUIEnv(t)
	e.openNav("say hello")
	e.press("A")
	if v := e.m.views[e.m.current]; v.kind != viewDiff {
		t.Fatalf("A opened %q, want all changes", e.m.viewLabel(v))
	}
	e.press("A")
	if v := e.m.views[e.m.current]; v.kind != viewCommit {
		t.Errorf("second A opened %q, want the commit again", e.m.viewLabel(v))
	}
}

func TestSidebarDividerAndClicks(t *testing.T) {
	e := newTUIEnv(t)
	e.openNav("say hello")
	lines := strings.Split(e.screen(), "\n")
	vh, _ := e.m.sidebarHeights(e.m.height - 1)
	if !strings.HasPrefix(lines[vh], "----") || !strings.Contains(lines[vh+1], "Files") {
		t.Errorf("no divider before the files section:\n%s", e.screen())
	}
	// Clicking a file selects it.
	e.m.Update(tea.MouseClickMsg{X: 2, Y: vh + 2, Button: tea.MouseLeft})
	if e.m.focus != focusFiles || e.m.filesNav.pos != 0 {
		t.Errorf("click on the second file: focus %d pos %d", e.m.focus, e.m.filesNav.pos)
	}
}

func TestActiveHunkMarker(t *testing.T) {
	e := newTUIEnv(t)
	lines := gittest.Numbered(30)
	e.repo.Write("long.txt", gittest.Lines(lines...))
	e.repo.Commit("add long file")
	lines[1], lines[27] = "changed 2", "changed 28"
	e.repo.Write("long.txt", gittest.Lines(lines...))
	e.repo.Commit("edit both ends")
	e.drain(e.m.loadCmd())
	e.openNav("edit both ends")
	e.cursorTo(func(r row) bool { return r.kind == rowFile && r.file == 1 })
	e.press("J", "J")

	screen := e.screen()
	if !strings.Contains(screen, "(hunk 2/2)") {
		t.Errorf("title lacks the hunk position:\n%s", screen)
	}
	// The bar marks the second hunk's lines only: lines 25 to 30.
	var marked []string
	e.m.main.visible(func(i int, state rowState) []string {
		if state.activeHunk {
			r := e.m.main.rows[i]
			text := "@@"
			if r.line != nil {
				text = r.line.Text
			}
			marked = append(marked, text)
		}
		return e.m.renderMainRow(i, state)
	})
	if len(marked) != 8 || !strings.HasPrefix(marked[0], "@@") || !strings.Contains(marked[len(marked)-1], "line 30") {
		t.Errorf("marked rows = %q, want the second hunk's header and its 7 lines", marked)
	}
}

func TestChangeNavigation(t *testing.T) {
	e := newTUIEnv(t)
	lines := gittest.Numbered(12)
	e.repo.Write("long.txt", gittest.Lines(lines...))
	e.repo.Commit("add long file")
	// Two runs of changes in one hunk: line 3, and lines 6 and 7.
	lines[2], lines[5], lines[6] = "changed 3", "changed 6", "changed 7"
	e.repo.Write("long.txt", gittest.Lines(lines...))
	e.repo.Commit("edit")
	e.drain(e.m.loadCmd())
	e.openNav("edit")
	e.cursorTo(func(r row) bool { return r.kind == rowFile && r.file == 1 })

	var starts []string
	for range 3 {
		e.press(")")
		r := e.m.main.rows[e.m.main.cursor]
		starts = append(starts, r.line.Text)
	}
	want := []string{"line 3", "line 6", "line 6"}
	if strings.Join(starts, ",") != strings.Join(want, ",") {
		t.Errorf(") visited %q, want %q", starts, want)
	}
	e.press("(")
	if r := e.m.main.rows[e.m.main.cursor]; r.line.Text != "line 3" {
		t.Errorf("( went to %q, want line 3", r.line.Text)
	}
}

func TestSearch(t *testing.T) {
	e := newTUIEnv(t)
	e.openNav("All changes")
	e.press("/")
	if e.m.mode != modeSearch {
		t.Fatalf("mode after / = %d, want search", e.m.mode)
	}
	e.typeText("PRINTLN")
	e.press("enter")
	if !strings.Contains(e.m.status, "no match") {
		t.Errorf("uppercase pattern matched case-insensitively: %q", e.m.status)
	}
	e.press("/")
	e.typeText("println")
	e.press("enter")
	first := e.m.main.cursor
	if r := e.m.main.rows[first]; r.line == nil || !strings.Contains(r.line.Text, "println") {
		t.Fatalf("cursor after search on %+v", r)
	}
	if !strings.Contains(ansi.Strip(e.m.renderStatus()), "/println 1/2 esc clears") {
		t.Errorf("status bar = %q, want the search and its position", ansi.Strip(e.m.renderStatus()))
	}
	e.press("n")
	second := e.m.main.cursor
	e.press("n")
	if second == first || e.m.main.cursor != first || !strings.Contains(e.m.status, "wrapped") {
		t.Errorf("n did not visit both matches and wrap: %d %d %d %q", first, second, e.m.main.cursor, e.m.status)
	}
	e.press("N")
	if e.m.main.cursor != second {
		t.Errorf("N went to %d, want %d", e.m.main.cursor, second)
	}
}

func TestSearchPaste(t *testing.T) {
	e := newTUIEnv(t)
	e.openNav("All changes")
	e.press("/")
	e.m.Update(tea.PasteMsg{Content: "println"})
	e.press("enter")
	if e.m.search != "println" {
		t.Fatalf("search after paste = %q, want println", e.m.search)
	}
	if r := e.m.main.rows[e.m.main.cursor]; r.line == nil || !strings.Contains(r.line.Text, "println") {
		t.Errorf("cursor after pasted search on %+v", r)
	}
}

// A search finds matches in a file collapsed as reviewed, and expands it to show the one it goes to.
func TestSearchInReviewedFile(t *testing.T) {
	e := newTUIEnv(t)
	e.openNav("All changes")
	e.cursorTo(func(r row) bool { return r.kind == rowFile })
	e.pressRun("m")
	e.press("/")
	e.typeText("println")
	e.press("enter")
	v := e.m.views[e.m.current]
	type result struct {
		Collapsed bool
		Cursor    string
		Status    string
	}
	got := result{
		Collapsed: e.m.collapsed(v, 0),
		Cursor:    e.m.main.rows[e.m.main.cursor].line.Text,
		Status:    ansi.Strip(e.m.searchLabel()),
	}
	want := result{
		Cursor: "\tprintln(\"hi\")",
		Status: "/println 1/2",
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("search in a reviewed file (-want +got):\n%s", diff)
	}
}

func TestGaps(t *testing.T) {
	f := git.FileDiff{OldPath: "f", NewPath: "f", Hunks: []git.Hunk{
		{OldStart: 5, OldLines: 3, NewStart: 5, NewLines: 4},
		// Deletes old lines 20 and 21, after new line 20.
		{OldStart: 20, OldLines: 2, NewStart: 20, NewLines: 0},
	}}
	got := gaps(f)
	want := []gap{
		{index: 0, start: 1, end: 4, offset: 0},
		{index: 1, start: 9, end: 20, offset: -1},
		{index: 2, start: 21, offset: 1},
	}
	if len(got) != len(want) {
		t.Fatalf("gaps = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("gaps = %+v, want %+v", got, want)
		}
	}
	if gaps(git.FileDiff{NewPath: "added", Hunks: f.Hunks}) != nil {
		t.Error("an added file has gaps")
	}
}

func TestFolds(t *testing.T) {
	e := newTUIEnv(t)
	lines := gittest.Numbered(30)
	e.repo.Write("long.txt", gittest.Lines(lines...))
	e.repo.Commit("add long file")
	lines[1], lines[27] = "changed 2", "changed 28"
	e.repo.Write("long.txt", gittest.Lines(lines...))
	e.repo.Commit("edit both ends")
	e.drain(e.m.loadCmd())
	e.openNav("edit both ends")

	// Lines 6 to 24 sit between the hunks, and there is nothing after line 30.
	if !strings.Contains(e.screen(), "... 19 unchanged lines") {
		t.Fatalf("no fold between hunks:\n%s", e.screen())
	}
	e.cursorTo(func(r row) bool { return r.kind == rowGap && r.gap.index == 1 })
	// The fold itself cannot be commented on either, rather than commenting on its file.
	e.press("c")
	if e.m.mode != modeNormal || !strings.Contains(e.m.status, "cannot be commented") {
		t.Errorf("c on a fold: mode %d, status %q", e.m.mode, e.m.status)
	}
	e.press("z", "o")
	if r := e.m.main.rows[e.m.main.cursor]; r.kind != rowLine || r.line.Text != "line 6" || r.line.OldLine != 6 {
		t.Fatalf("after zo, cursor on %+v, want line 6", r)
	}
	if strings.Contains(e.screen(), "19 unchanged") {
		t.Error("fold still shown after zo")
	}
	e.press("c")
	if !strings.Contains(e.m.status, "cannot be commented") {
		t.Errorf("commenting on folded context: status %q", e.m.status)
	}
	e.press("j", "z", "c")
	if r := e.m.main.rows[e.m.main.cursor]; r.kind != rowGap {
		t.Errorf("after zc, cursor on %+v, want the closed fold", r)
	}

	// The trailing fold opens to nothing when the last hunk reaches the end of the file.
	e.press("z", "R")
	for _, r := range e.m.main.rows {
		if r.kind == rowGap {
			t.Errorf("fold left closed after zR: %+v", *r.gap)
		}
	}
	e.press("z", "M")
	for _, r := range e.m.main.rows {
		if r.kind == rowLine && !isMessage(e.m.views[e.m.current].files[r.file]) {
			t.Fatalf("line shown after zM: %+v", r)
		}
	}
	e.press("z", "R")
	if !strings.Contains(e.screen(), "line 15") {
		t.Errorf("zR did not open the file and its folds:\n%s", e.screen())
	}
}

func TestSidebarMarks(t *testing.T) {
	e := newTUIEnv(t)
	e.openNav("say hello")
	e.cursorTo(func(r row) bool { return addedLine(r) && r.file == 1 })
	e.press("c")
	e.typeText("draft")
	e.pressRun("ctrl+s")

	for _, it := range e.m.viewsNav.items {
		if strings.Contains(it.label, "say hello") && e.m.r.th.TextOf(it.badge...) != e.m.r.th.Glyph(look.GlyphDraft) {
			t.Errorf("commit badge %q, want the draft mark", e.m.r.th.TextOf(it.badge...))
		}
	}
	for _, it := range e.m.filesNav.items {
		if strings.Contains(it.label, "main.go") && e.m.r.th.TextOf(it.badge...) != "+1 -1 (1) "+e.m.r.th.Glyph(look.GlyphDraft) {
			t.Errorf("main.go badge %q, want the open thread count and the draft mark", e.m.r.th.TextOf(it.badge...))
		}
		if strings.Contains(it.label, "COMMIT_MSG") && len(it.badge) != 0 {
			t.Errorf("message badge %q, want none", e.m.r.th.TextOf(it.badge...))
		}
	}
	ascii := look.New(true, ThemeDefault)
	ascii.SetGlyphs(look.GlyphsASCII)
	if got := ascii.TextOf(look.Badge(0, true, true)...); got != "*x" {
		t.Errorf("marks = %q, want drafts first", got)
	}

	// A badge survives truncation.
	it := navItem{label: "a very long commit subject", badge: look.Badge(2, true, true)}
	if got := ansi.Strip(it.render(look.New(true, ThemeDefault), 20, 0, false, false)); got != "a very lon... (2) *x" {
		t.Errorf("rendered = %q", got)
	}
}

func TestStatusExpires(t *testing.T) {
	e := newTUIEnv(t)
	e.m.setStatus("submitted")
	e.m.expireStatus(e.m.statusAt.Add(statusTTL - time.Second))
	if e.m.status != "submitted" {
		t.Fatal("status cleared early")
	}
	header := ansi.Strip(strings.Split(e.screen(), "\n")[0])
	if !strings.HasSuffix(header, " submitted ") || !strings.Contains(ansi.Strip(e.m.renderStatus()), "q quit") {
		t.Fatalf("status not in the title bar beside intact hints: header %q, bar %q", header, ansi.Strip(e.m.renderStatus()))
	}
	e.m.expireStatus(e.m.statusAt.Add(statusTTL))
	if e.m.status != "" || !strings.Contains(ansi.Strip(e.m.renderStatus()), "q quit") {
		t.Errorf("after expiry status = %q, bar = %q", e.m.status, ansi.Strip(e.m.renderStatus()))
	}

	e.m.setError(errors.New("boom"))
	e.m.expireStatus(e.m.statusAt.Add(statusTTL))
	if e.m.status != "boom" {
		t.Error("error expired as fast as a status")
	}
	e.m.expireStatus(e.m.statusAt.Add(errorTTL))
	if e.m.status != "" {
		t.Error("error never expired")
	}
}

func TestKeyHintsFit(t *testing.T) {
	e := newTUIEnv(t)
	for _, width := range []int{120, 80} {
		e.m.Update(tea.WindowSizeMsg{Width: width, Height: 40})
		bar := strings.TrimRight(ansi.Strip(e.m.renderStatus()), " ")
		if !strings.HasSuffix(bar, "? help | q quit") {
			t.Errorf("width %d: help and quit not kept: %q", width, bar)
		}
	}
	e.m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	if bar := ansi.Strip(e.m.renderStatus()); !strings.Contains(bar, "? help | q quit") {
		t.Errorf("width 140: hints = %q", bar)
	}
}

func TestKeyHintsOnce(t *testing.T) {
	// On an overview without threads the cursor is on the change, whose keys include submit.
	e := newTUIEnv(t)
	e.m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	var got []string
	for _, k := range e.m.shortHelp() {
		got = append(got, k.Help().Key+" "+k.Help().Desc)
	}
	want := []string{"F filter", "c comment", "S submit", "? help", "q quit"}
	if !slices.Equal(got, want) {
		t.Errorf("hints = %q, want %q", got, want)
	}
}

func TestConversationView(t *testing.T) {
	e := newTUIEnv(t)
	ctx := t.Context()
	commit := e.m.data.commits[0].SHA
	line, err := e.svc.StartThread(ctx, e.chg, review.NewThread{
		Scope: store.ScopeCommit, Commit: commit, Path: "main.go", StartLine: 4, Body: "why hello?",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Submit(ctx, e.chg, store.VerdictRequestChanges, "Two things."); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.SetThreadState(ctx, line.ID, store.ThreadAddressed); err != nil {
		t.Fatal(err)
	}
	e.drain(e.m.loadCmd())
	e.openNav("Overview")

	screen := e.screen()
	for _, want := range []string{"requested changes", "Two things.", "summary open", "why hello?", `+     println("hello")`, "commit "} {
		if !strings.Contains(screen, want) {
			t.Errorf("conversation missing %q:\n%s", want, screen)
		}
	}
	// The summary leads its review.
	if strings.Index(screen, "Two things.") > strings.Index(screen, "why hello?") {
		t.Error("summary is not first in its review")
	}

	// F cycles the filter: all, unresolved, open, addressed.
	e.press("F", "F")
	if screen := e.screen(); strings.Contains(screen, "why hello?") || !strings.Contains(screen, "Two things.") {
		t.Errorf("open filter shows the addressed thread or hides the open summary:\n%s", screen)
	}
	e.press("F")
	if screen := e.screen(); !strings.Contains(screen, "why hello?") || strings.Contains(screen, "Two things.") {
		t.Errorf("addressed filter:\n%s", screen)
	}

	// O opens the line thread in its commit.
	e.cursorTo(func(r row) bool { return r.kind == rowThread && r.thread.ID == line.ID })
	e.press("O")
	v := e.m.views[e.m.current]
	cur := e.m.main.rows[e.m.main.cursor]
	if v.kind != viewCommit || v.commit.SHA != commit || cur.kind != rowThread || cur.thread.ID != line.ID {
		t.Errorf("enter opened %q at %+v", e.m.viewLabel(v), cur)
	}
}

func TestResolvedThreadsCollapse(t *testing.T) {
	e := newTUIEnv(t)
	e.openNav("say hello")
	e.cursorTo(func(r row) bool { return addedLine(r) && r.file == 1 })
	e.press("c")
	e.typeText("needs a test")
	e.pressRun("ctrl+s")
	e.cursorTo(func(r row) bool { return r.kind == rowThread })
	thread := func() row { return e.m.main.rows[e.m.main.cursor] }
	if thread().collapsed {
		t.Fatal("open thread starts collapsed")
	}

	e.pressRun("x")
	e.cursorTo(func(r row) bool { return r.kind == rowThread })
	if !thread().collapsed || e.m.main.rowHeight(e.m.main.cursor) != 1 {
		t.Fatalf("resolved thread is not one collapsed line")
	}
	if !strings.Contains(e.screen(), "> #1 resolved") {
		t.Errorf("collapsed thread line missing:\n%s", e.screen())
	}
	e.press("enter")
	if thread().kind != rowThread || thread().collapsed {
		t.Error("enter did not expand the resolved thread")
	}
	e.press("z", "c")
	if !thread().collapsed {
		t.Error("zc did not collapse the thread")
	}

	// Reopening expands it again.
	e.pressRun("x")
	e.cursorTo(func(r row) bool { return r.kind == rowThread })
	if thread().collapsed {
		t.Error("reopened thread is still collapsed")
	}
}

// TestResolvingKeepsTheCursorStill checks that a row collapsing above or at the cursor does not
// scroll the view: the cursor row stays on the same screen line.
func TestResolvingKeepsTheCursorStill(t *testing.T) {
	e := newTUIEnv(t)
	ctx := t.Context()
	for _, body := range []string{"first", "second", "third"} {
		if _, err := e.svc.StartThread(ctx, e.chg, review.NewThread{Scope: store.ScopeChange, Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.svc.Submit(ctx, e.chg, store.VerdictComment, ""); err != nil {
		t.Fatal(err)
	}
	e.m.Update(tea.WindowSizeMsg{Width: 120, Height: 16})
	e.drain(e.m.loadCmd())
	e.openNav("Overview")
	e.press("t", "t")
	before := e.m.main.cursorY()
	id := e.m.main.rows[e.m.main.cursor].thread.ID
	e.pressRun("x")
	if got := e.m.main.rows[e.m.main.cursor]; got.kind != rowThread || got.thread.ID != id {
		t.Fatalf("cursor moved off the resolved thread to %+v", got)
	}
	if after := e.m.main.cursorY(); after != before {
		t.Errorf("cursor moved from screen line %d to %d", before, after)
	}
}

func TestContextualHelp(t *testing.T) {
	e := newTUIEnv(t)
	e.m.Update(tea.WindowSizeMsg{Width: 200, Height: 40})
	bar := func() string { return ansi.Strip(e.m.renderStatus()) }

	e.openNav("Overview")
	if !strings.Contains(bar(), "c comment") || !strings.Contains(bar(), "S submit") {
		t.Errorf("overview hints = %q", bar())
	}
	e.press("h")
	if !strings.Contains(bar(), "enter/l open") || !strings.Contains(bar(), "S submit") {
		t.Errorf("sidebar hints = %q", bar())
	}
	e.press("l")
	e.openNav("say hello")
	e.cursorTo(addedLine)
	if !strings.Contains(bar(), "c comment") || !strings.Contains(bar(), "v select") {
		t.Errorf("diff line hints = %q", bar())
	}

	e.press("?")
	help := ansi.Strip(e.m.render())
	for _, want := range []string{"Diff (here)", "Overview", "Sidebar", "Folds", "zo  open the fold"} {
		if !strings.Contains(help, want) {
			t.Errorf("help missing %q:\n%s", want, help)
		}
	}
	if strings.Index(help, "Diff (here)") > strings.Index(help, "Sidebar") {
		t.Error("the current context is not listed first")
	}
}

func TestOverviewEnterExpandsResolved(t *testing.T) {
	e := newTUIEnv(t)
	ctx := t.Context()
	v, err := e.svc.StartThread(ctx, e.chg, review.NewThread{Scope: store.ScopeChange, Body: "done?"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Submit(ctx, e.chg, store.VerdictComment, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.SetThreadState(ctx, v.ID, store.ThreadResolved); err != nil {
		t.Fatal(err)
	}
	e.drain(e.m.loadCmd())
	e.openNav("Overview")
	e.cursorTo(func(r row) bool { return r.kind == rowThread })
	if !e.m.main.rows[e.m.main.cursor].collapsed {
		t.Fatal("resolved thread not collapsed")
	}
	e.press("enter")
	if e.m.main.rows[e.m.main.cursor].collapsed {
		t.Error("enter did not expand the resolved thread in the overview")
	}
}

func TestOverviewGroupsReviews(t *testing.T) {
	e := newTUIEnv(t)
	ctx := t.Context()
	start := func(body string) {
		if _, err := e.svc.StartThread(ctx, e.chg, review.NewThread{Scope: store.ScopeChange, Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	start("from the first round")
	if _, err := e.svc.Submit(ctx, e.chg, store.VerdictRequestChanges, ""); err != nil {
		t.Fatal(err)
	}
	e.repo.Write("more.go", "package main\n")
	e.repo.Commit("more")
	if _, _, err := e.svc.Sync(ctx, e.chg); err != nil {
		t.Fatal(err)
	}
	start("from the second round")
	if _, err := e.svc.Submit(ctx, e.chg, store.VerdictApprove, ""); err != nil {
		t.Fatal(err)
	}
	start("not yet submitted")
	e.m.Update(tea.WindowSizeMsg{Width: 120, Height: 60})
	e.drain(e.m.loadCmd())
	e.openNav("Overview")

	screen := e.screen()
	order := []string{
		"Review #1  Human  requested changes  revision 1", "from the first round",
		"--- branch updated: revision 1 -> 2", "Review #2  Human  approved  revision 2", "from the second round",
		"Your pending review  1 new threads", "not yet submitted",
	}
	last := -1
	for _, want := range order {
		i := strings.Index(screen, want)
		if i < 0 || i < last {
			t.Fatalf("%q missing or out of order in:\n%s", want, screen)
		}
		last = i
	}
}

// The overview's timeline shows each run of revisions between reviews, reviewed or not, and says
// when the branch was rebased.
func TestOverviewShowsRevisions(t *testing.T) {
	e := newTUIEnv(t)
	ctx := t.Context()
	sync := func() {
		t.Helper()
		if _, _, err := e.svc.Sync(ctx, e.chg); err != nil {
			t.Fatal(err)
		}
	}
	e.repo.Write("more.go", "package main\n")
	e.repo.Commit("more")
	sync()
	if _, err := e.svc.StartThread(ctx, e.chg, review.NewThread{Scope: store.ScopeChange, Body: "looked"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Submit(ctx, e.chg, store.VerdictComment, ""); err != nil {
		t.Fatal(err)
	}
	e.repo.Git("checkout", "-q", "main")
	e.repo.Write("other.go", "package main\n")
	e.repo.Commit("landed")
	e.repo.Git("checkout", "-q", "feature")
	e.repo.Git("rebase", "-q", "main")
	sync()
	e.repo.Write("last.go", "package main\n")
	e.repo.Commit("last")
	sync()
	e.m.Update(tea.WindowSizeMsg{Width: 120, Height: 60})
	e.drain(e.m.loadCmd())
	e.openNav("Overview")

	screen := e.screen()
	order := []string{
		"--- branch updated: revision 1 -> 2", "Review #1", "looked",
		"--- rebased: revision 2 -> 4",
	}
	last := -1
	for _, want := range order {
		i := strings.Index(screen, want)
		if i < 0 || i < last {
			t.Fatalf("%q missing or out of order in:\n%s", want, screen)
		}
		last = i
	}
}

func TestCommentFromTheSidebar(t *testing.T) {
	e := newTUIEnv(t)
	e.openNav("say hello")
	// Leave the diff cursor on a line, then comment from the commit list.
	e.cursorTo(addedLine)
	e.press("h", "ctrl+k")
	if !strings.Contains(ansi.Strip(e.m.renderStatus()), "c/C comment") {
		t.Errorf("commit list hints = %q", ansi.Strip(e.m.renderStatus()))
	}
	e.press("C")
	if e.m.mode != modeCompose || !strings.HasPrefix(e.m.compose.title, "Comment on commit") {
		t.Fatalf("C in the commit list: mode %d, title %q", e.m.mode, e.m.compose.title)
	}
	e.press("esc", "ctrl+j")
	e.press("C")
	if e.m.mode != modeCompose || !strings.Contains(e.m.compose.title, "main.go") {
		t.Errorf("C in the file list: mode %d, title %q, want the selected file", e.m.mode, e.m.compose.title)
	}
}

// readerEnv has an overview with one thread of three comments, one with a long body, and a second
// thread.
func readerEnv(t *testing.T, height int) (*tuiEnv, review.ThreadView) {
	t.Helper()
	e := newTUIEnv(t)
	ctx := t.Context()
	first, err := e.svc.StartThread(ctx, e.chg, review.NewThread{Scope: store.ScopeChange, Body: "first comment"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.StartThread(ctx, e.chg, review.NewThread{Scope: store.ScopeChange, Body: "second thread"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Submit(ctx, e.chg, store.VerdictComment, ""); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("long reply line\n\n", 30)
	for _, body := range []string{"short reply", long} {
		if _, err := e.svc.Reply(ctx, e.chg, first.ID, body, false); err != nil {
			t.Fatal(err)
		}
	}
	e.m.Update(tea.WindowSizeMsg{Width: 120, Height: height})
	e.drain(e.m.loadCmd())
	e.openNav("Overview")
	return e, first
}

// threadItem is the index of the first item of thread id in the overview.
func threadItem(t *testing.T, p *pane, id string) int {
	t.Helper()
	for k, it := range p.items {
		if r := p.rows[it.row]; r.kind == rowThread && r.thread.ID == id {
			return k
		}
	}
	t.Fatalf("thread %s has no item", id)
	return 0
}

func TestReaderStepsByComment(t *testing.T) {
	e, first := readerEnv(t, 30)
	p := &e.m.main
	b := threadItem(t, p, first.ID)
	// The review is an item, then the first thread's three comments, then the second thread.
	var rows []int
	for _, it := range p.items {
		rows = append(rows, it.row)
	}
	if len(p.items) != 5 || p.rows[rows[0]].kind != rowReview || rows[b] != rows[b+1] || rows[b+1] != rows[b+2] || rows[b+2] == rows[b+3] {
		t.Fatalf("items = %+v", p.items)
	}

	e.press("g")
	if p.item != 0 || p.rows[p.cursor].kind != rowReview {
		t.Fatalf("g selected item %d", p.item)
	}
	sel := func() item { return p.items[p.item] }
	e.press("j", "j")
	if p.item != b+1 || p.rows[p.cursor].thread.ID != first.ID {
		t.Fatalf("j j selected item %d, want the short reply", p.item)
	}
	// The thread's top and the selected comment are both in view.
	if top := p.starts[sel().row]; top < p.offset || sel().end > p.offset+p.height {
		t.Errorf("thread top %d or comment end %d out of view at offset %d", top, sel().end, p.offset)
	}

	// The long comment is read in half pages before moving on.
	e.press("j")
	long := sel()
	if p.item != b+2 || long.end-long.start <= p.height {
		t.Fatalf("item %d of %d lines, want the long reply", p.item, long.end-long.start)
	}
	steps := 0
	for p.item == b+2 && steps < 20 {
		before := p.offset
		e.press("j")
		steps++
		if p.item == b+2 && p.offset <= before {
			t.Fatalf("j inside the long comment did not scroll")
		}
	}
	if steps < 2 || p.item != b+3 {
		t.Errorf("left the long comment after %d steps at item %d", steps, p.item)
	}

	// k reads back up through it, then to the short reply.
	for p.item != b+1 && steps < 40 {
		e.press("k")
		steps++
	}
	if p.item != b+1 {
		t.Errorf("k never returned to the short reply")
	}
}

func TestReaderMarksAndEditsTheSelectedComment(t *testing.T) {
	e, _ := readerEnv(t, 30)
	p := &e.m.main
	e.press("g", "j", "j")
	// The margin bar spans the selected comment only.
	marked := 0
	marker := e.m.r.hunkMarker(rowState{activeHunk: true})
	for _, l := range p.visible(e.m.renderMainRow) {
		if strings.HasPrefix(l, marker) {
			marked++
		}
	}
	if want := p.items[p.item].end - p.items[p.item].start; marked != want {
		t.Errorf("marked %d lines, want the selected item's %d", marked, want)
	}
	// e edits the selected comment, not the latest one.
	e.press("e")
	if e.m.mode != modeCompose || e.m.compose.area.Value() != "short reply" {
		t.Errorf("e opened %q, want the selected comment", e.m.compose.area.Value())
	}
}

func TestReaderScrollSelectsAtReadingPosition(t *testing.T) {
	e, _ := readerEnv(t, 30)
	p := &e.m.main
	e.press("g", "d")
	line := p.offset + p.margin()
	it := p.items[p.item]
	if !(it.start <= line && line < it.end) && it.start < line {
		t.Errorf("after d, item %+v does not cover or follow the reading line %d", it, line)
	}
}

func TestSearchHighlights(t *testing.T) {
	e := newTUIEnv(t)
	e.openNav("All changes")
	e.press("/")
	e.typeText("hello")
	e.press("enter")
	match := e.m.r.th.Render(look.SearchMatch, look.Text("hello"))
	if !strings.Contains(e.m.render(), match) {
		t.Errorf("match not highlighted:\n%q", e.m.render())
	}
	// The rest of the line keeps its text.
	if !strings.Contains(e.screen(), `println("hello")`) {
		t.Errorf("highlighting changed the line's text:\n%s", e.screen())
	}
	e.press("esc")
	if strings.Contains(e.m.render(), match) || strings.Contains(ansi.Strip(e.m.renderStatus()), "/hello") {
		t.Error("esc did not clear the search")
	}
}

func TestMatchSpans(t *testing.T) {
	got := matchSpans("Foo foo FOO", "foo")
	if len(got) != 3 || got[1] != [2]int{4, 7} {
		t.Errorf("smartcase spans = %v", got)
	}
	if got := matchSpans("Foo foo", "Foo"); len(got) != 1 {
		t.Errorf("case-sensitive spans = %v", got)
	}
}

// TestReaderKeepsTheThreadInView selects the last comment of a thread that fits on screen and
// checks the thread's top, where its code is, stays in view.
func TestReaderKeepsTheThreadInView(t *testing.T) {
	e := newTUIEnv(t)
	ctx := t.Context()
	commit := e.m.data.commits[0].SHA
	v, err := e.svc.StartThread(ctx, e.chg, review.NewThread{
		Scope: store.ScopeCommit, Commit: commit, Path: "main.go", StartLine: 4, Body: "why?",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range []string{"some", "more", "replies"} {
		if _, err := e.svc.Reply(ctx, e.chg, v.ID, b, false); err != nil {
			t.Fatal(err)
		}
	}
	for range 6 {
		if _, err := e.svc.StartThread(ctx, e.chg, review.NewThread{Scope: store.ScopeChange, Body: "later\n\nthread\n\nfiller"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.svc.Submit(ctx, e.chg, store.VerdictComment, ""); err != nil {
		t.Fatal(err)
	}
	e.m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	e.drain(e.m.loadCmd())
	e.openNav("Overview")
	p := &e.m.main
	// Walk to the line thread's last comment.
	for range 20 {
		if it := p.items[p.item]; p.rows[it.row].thread != nil && p.rows[it.row].thread.ID == v.ID && p.itemSegment() == 3 {
			break
		}
		e.press("j")
	}
	it := p.items[p.item]
	if p.itemSegment() != 3 {
		t.Fatalf("never reached the last comment")
	}
	if top := p.starts[it.row]; top < p.offset {
		t.Errorf("the thread's code scrolled out: top %d above offset %d", top, p.offset)
	}
	if !strings.Contains(e.screen(), `println("hello")`) {
		t.Errorf("excerpt not on screen:\n%s", e.screen())
	}
}

func TestReviewBarColorsTheVerdict(t *testing.T) {
	e := newTUIEnv(t)
	if _, err := e.svc.Submit(t.Context(), e.chg, store.VerdictRequestChanges, "fix"); err != nil {
		t.Fatal(err)
	}
	e.drain(e.m.loadCmd())
	e.openNav("Overview")
	verdict := e.m.r.th.Render(look.HeadingBar, look.Verdict(store.VerdictRequestChanges))
	if !strings.Contains(e.m.render(), verdict) {
		t.Error("the review bar's verdict is not in its own color")
	}
}

func TestReviewedEntriesAndHeadersAreStyled(t *testing.T) {
	th := look.New(true, ThemeDefault)
	done := navItem{label: "M a.go", badge: look.Badge(2, true, true), done: true}
	want := th.Draw(look.Plain, 23, look.Default("M a.go").With(look.Dim)) +
		th.Render(look.Plain, append([]look.Span{look.Default(" ")}, look.Badge(2, true, true)...)...)
	if got := done.render(th, 30, 0, false, false); !reflect.DeepEqual(cells.Parse(got), cells.Parse(want)) {
		t.Errorf("reviewed entry = %q, want it dimmed with a colored badge: %q", got, want)
	}

	e := newTUIEnv(t)
	e.openNav("All changes")
	e.cursorTo(func(r row) bool { return r.kind == rowFile })
	e.pressRun("m")
	e.cursorTo(func(r row) bool { return r.kind == rowFile })
	header, _ := look.Scan(e.m.renderMainRow(e.m.main.cursor, rowState{})[0])
	if got, want := strings.Join(strings.Fields(ansi.Strip(header)), " "), "> M main.go +1 -1 collapsed [x] Viewed"; got != want {
		t.Errorf("file header = %q", ansi.Strip(header))
	}
	viewed := th.Render(look.HeadingBar, look.QuietCheckbox("Viewed", "m", true, false)...)
	if !strings.Contains(header, viewed) {
		t.Error("the Viewed box is not styled as a quiet control in the file header")
	}
}

func TestEditingAResolvedThreadWarns(t *testing.T) {
	e := newTUIEnv(t)
	ctx := t.Context()
	v, err := e.svc.StartThread(ctx, e.chg, review.NewThread{Scope: store.ScopeChange, Body: "mine"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Submit(ctx, e.chg, store.VerdictComment, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.SetThreadState(ctx, v.ID, store.ThreadResolved); err != nil {
		t.Fatal(err)
	}
	e.drain(e.m.loadCmd())
	e.openNav("Overview")
	e.cursorTo(func(r row) bool { return r.kind == rowThread })
	e.press("e")
	if e.m.mode != modeCompose || !e.m.compose.warn || !strings.Contains(e.m.compose.title, "will not reopen") {
		t.Errorf("editing a resolved thread: mode %d, title %q", e.m.mode, e.m.compose.title)
	}
}

func TestSidebarShowsMoreAboveAndBelow(t *testing.T) {
	var items []navItem
	for i := range 10 {
		items = append(items, navItem{label: fmt.Sprintf("item %d", i)})
	}
	th := look.New(true, ThemeDefault)
	render := func(l *navList) []string {
		var out []string
		for _, line := range l.render(th, "List", 30, 6, false)[1:] {
			out = append(out, strings.TrimSpace(ansi.Strip(line)))
		}
		return out
	}

	l := navList{items: items, pos: 0}
	// Five rows at the top: four entries, then the indicator over the fifth.
	want := []string{"item 0", "item 1", "item 2", "item 3", "v 6 more"}
	if got := render(&l); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("at the top = %q, want %q", got, want)
	}
	l.pos = 5
	got := render(&l)
	if got[0] != "^ 3 more" || got[len(got)-1] != "v 4 more" {
		t.Errorf("in the middle = %q", got)
	}
	// The selection is never under an indicator.
	for y, line := range got {
		if strings.Contains(line, "item 5") && (y == 0 || y == len(got)-1) {
			t.Errorf("selection drawn under an indicator: %q", got)
		}
	}
	if !strings.Contains(strings.Join(got, "|"), "item 5") {
		t.Errorf("selection not shown: %q", got)
	}
	l.pos = 9
	if got := render(&l); got[0] != "^ 6 more" || got[len(got)-1] != "item 9" {
		t.Errorf("at the bottom = %q", got)
	}
	// A list that fits has no indicators.
	short := navList{items: items[:3]}
	if got := render(&short); strings.Contains(strings.Join(got, "|"), "more") {
		t.Errorf("a list that fits = %q", got)
	}
}

func TestDragSidebarSplit(t *testing.T) {
	e := newTUIEnv(t)
	e.openNav("say hello")
	_, _, bh := e.m.layoutSizes()
	vh, _ := e.m.sidebarHeights(bh)
	e.m.Update(tea.MouseClickMsg{X: 2, Y: vh, Button: tea.MouseLeft})
	e.m.Update(tea.MouseMotionMsg{X: 2, Y: vh + 6, Button: tea.MouseLeft})
	e.m.Update(tea.MouseReleaseMsg{X: 2, Y: vh + 6, Button: tea.MouseLeft})
	if got, _ := e.m.sidebarHeights(bh); got != vh+6 {
		t.Errorf("commit list height after drag = %d, want %d", got, vh+6)
	}
	// The divider follows, and clicks below it still reach the file list.
	e.m.Update(tea.MouseClickMsg{X: 2, Y: vh + 6 + 2, Button: tea.MouseLeft})
	if e.m.focus != focusFiles || e.m.filesNav.pos != 0 {
		t.Errorf("click on the first file after resizing: focus %d pos %d", e.m.focus, e.m.filesNav.pos)
	}
}

func TestWheelKeepsTheSelection(t *testing.T) {
	e, _ := readerEnv(t, 20)
	p := &e.m.main
	e.press("g", "j")
	selected := p.item
	nw, _, _ := e.m.layoutSizes()
	wheel := func(b tea.MouseButton) { e.m.Update(tea.MouseWheelMsg{X: nw + 5, Y: 5, Button: b}) }
	wheel(tea.MouseWheelDown)
	if p.item != selected {
		t.Errorf("a wheel step changed the selection from %d to %d", selected, p.item)
	}
	// Scroll the selection out of view, then j picks the comment at the top instead of jumping back.
	for range 20 {
		wheel(tea.MouseWheelDown)
	}
	offset := p.offset
	e.press("j")
	if p.offset != offset {
		t.Errorf("j after the wheel scrolled from %d to %d, want the view kept", offset, p.offset)
	}
	if it := p.items[p.item]; it.end <= p.offset || it.start >= p.offset+p.height {
		t.Errorf("j selected item %d, which is out of view", p.item)
	}
}

// TestCommitThreadsShowInTheWholeDiff leaves a thread on a commit, fixes its line in a later commit,
// and checks the thread shows in the whole diff beside the fix, and that o and O open it in each.
func TestCommitThreadsShowInTheWholeDiff(t *testing.T) {
	e := newTUIEnv(t)
	ctx := t.Context()
	first := e.m.data.commits[0].SHA
	v, err := e.svc.StartThread(ctx, e.chg, review.NewThread{
		Scope: store.ScopeCommit, Commit: first, Path: "main.go", StartLine: 4, Body: "say goodbye instead",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Submit(ctx, e.chg, store.VerdictRequestChanges, ""); err != nil {
		t.Fatal(err)
	}
	// The fix, a line above, so the thread's line moves.
	e.repo.Write("main.go", gittest.Lines("package main", "", "// greets", "func main() {", "\tprintln(\"goodbye\")", "}"))
	e.repo.Commit("say goodbye")
	e.drain(e.m.loadCmd())

	// Placements are made when the whole diff loads, which opening it does.
	if _, ok := e.m.data.diffPlacements[v.ID]; ok {
		t.Error("placed before the whole diff loaded")
	}
	e.openNav("All changes")
	loc, ok := e.m.data.diffPlacements[v.ID]
	if !ok || loc.StartLine != 5 {
		t.Fatalf("placement in the whole diff = %+v, %v; want line 5", loc, ok)
	}
	e.press("t")
	cur := e.m.main.rows[e.m.main.cursor]
	if cur.kind != rowThread || cur.thread.ID != v.ID {
		t.Fatalf("t in the whole diff selected %+v, want the commit's thread", cur)
	}

	e.openNav("Overview")
	e.cursorTo(func(r row) bool { return r.kind == rowThread && r.thread.ID == v.ID })
	e.press("o")
	if got := e.m.views[e.m.current]; got.kind != viewDiff {
		t.Errorf("o opened %q, want the whole diff", e.m.viewLabel(got))
	}
	e.openNav("Overview")
	e.cursorTo(func(r row) bool { return r.kind == rowThread && r.thread.ID == v.ID })
	e.press("O")
	if got := e.m.views[e.m.current]; got.kind != viewCommit || got.commit.SHA != first {
		t.Errorf("O opened %q, want the thread's commit", e.m.viewLabel(got))
	}
}

func TestJumpList(t *testing.T) {
	e := newTUIEnv(t)
	e.openNav("say hello")
	e.cursorTo(addedLine)
	start := e.m.here()
	e.press("A")
	if e.m.views[e.m.current].kind != viewDiff {
		t.Fatal("A did not open the whole diff")
	}
	e.press("t")
	e.press("ctrl+o")
	if got := e.m.here(); got.view != start.view || got.row != start.row || got.y != start.y {
		t.Errorf("ctrl+o went to %+v, want %+v", got, start)
	}
	e.press("ctrl+i")
	if e.m.views[e.m.current].kind != viewDiff {
		t.Errorf("ctrl+i did not return to the whole diff")
	}
	// A new jump from the middle of the list drops the places ahead.
	e.press("ctrl+o", "A")
	e.press("ctrl+i")
	if !strings.Contains(e.m.status, "newest") {
		t.Errorf("forward history survived a new jump: status %q", e.m.status)
	}
}

func TestReviewEntries(t *testing.T) {
	e := newTUIEnv(t)
	ctx := t.Context()
	if _, err := e.svc.StartThread(ctx, e.chg, review.NewThread{Scope: store.ScopeChange, Body: "a thread"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Submit(ctx, e.chg, store.VerdictComment, "the summary"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Submit(ctx, e.chg, store.VerdictApprove, ""); err != nil {
		t.Fatal(err)
	}
	e.drain(e.m.loadCmd())
	e.openNav("Overview")

	// Both reviews are selectable entries, even the one with nothing in it.
	var reviews []row
	for _, r := range e.m.main.rows {
		if r.kind == rowReview {
			reviews = append(reviews, r)
		}
	}
	if len(reviews) != 2 || reviews[0].thread == nil || reviews[1].thread != nil {
		t.Fatalf("review entries = %+v", reviews)
	}
	// The summary is drawn with its review, not as a boxed thread.
	if !strings.Contains(e.screen(), "the summary") || strings.Contains(e.screen(), "Summary (r1)") {
		t.Errorf("summary not drawn with its review:\n%s", e.screen())
	}
	// enter collapses the summary from the review entry, x resolves it.
	e.cursorTo(func(r row) bool { return r.kind == rowReview && r.thread != nil })
	e.press("enter")
	if !e.m.main.rows[e.m.main.cursor].collapsed {
		t.Error("enter did not collapse the summary")
	}
	e.pressRun("x")
	if v := mustThread(t, e, "r1"); v.State != store.ThreadResolved {
		t.Errorf("x on the review left its summary %s", v.State)
	}

	// D on the empty approval deletes it, after y.
	e.cursorTo(func(r row) bool { return r.kind == rowReview && r.review.Seq == 2 })
	e.press("D")
	if e.m.mode != modeConfirm || !strings.Contains(e.m.confirm.prompt, "review #2") {
		t.Fatalf("D on review 2: mode %d prompt %q", e.m.mode, e.m.confirm.prompt)
	}
	e.pressRun("y")
	if rs, _ := e.svc.Reviews(ctx, e.chg); len(rs) != 1 {
		t.Errorf("reviews after deleting #2 = %d, want 1", len(rs))
	}
}

func TestDeleteCommentAsks(t *testing.T) {
	e := newTUIEnv(t)
	ctx := t.Context()
	v, err := e.svc.StartThread(ctx, e.chg, review.NewThread{Scope: store.ScopeChange, Body: "oops"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Submit(ctx, e.chg, store.VerdictComment, ""); err != nil {
		t.Fatal(err)
	}
	e.drain(e.m.loadCmd())
	e.openNav("Overview")
	e.cursorTo(func(r row) bool { return r.kind == rowThread })
	e.press("X")
	if e.m.mode != modeConfirm || !strings.Contains(e.m.confirm.prompt, "Delete thread #1") {
		t.Fatalf("X: mode %d prompt %q", e.m.mode, e.m.confirm.prompt)
	}
	e.press("n")
	if _, err := e.svc.ThreadByRef(ctx, e.chg, strconv.Itoa(v.Seq)); err != nil {
		t.Fatal("n deleted the thread")
	}
	e.press("X")
	e.pressRun("y")
	if _, err := e.svc.ThreadByRef(ctx, e.chg, strconv.Itoa(v.Seq)); err == nil {
		t.Error("y did not delete the thread")
	}
}

func mustThread(t *testing.T, e *tuiEnv, ref string) review.ThreadView {
	t.Helper()
	v, err := e.svc.ThreadByRef(t.Context(), e.chg, ref)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestOverviewKeyAndBack(t *testing.T) {
	e := newTUIEnv(t)
	e.openNav("say hello")
	e.cursorTo(addedLine)
	start := e.m.here()
	e.press("H")
	if e.m.views[e.m.current].kind != viewOverview {
		t.Fatal("H did not open the overview")
	}
	e.press("H")
	if got := e.m.here(); got != start {
		t.Errorf("H from the overview went to %+v, want %+v", got, start)
	}
	// A returns exactly too.
	e.press("A", "A")
	if got := e.m.here(); got != start {
		t.Errorf("A A went to %+v, want %+v", got, start)
	}
}

func TestSubmitWithoutSummary(t *testing.T) {
	e := newTUIEnv(t)
	e.openNav("say hello")
	e.press("S")
	if !strings.Contains(ansi.Strip(e.m.renderStatus()), "A R C skip the summary") {
		t.Errorf("verdict prompt = %q", ansi.Strip(e.m.renderStatus()))
	}
	e.pressRun("A")
	if e.m.mode != modeNormal {
		t.Fatalf("mode after A = %d", e.m.mode)
	}
	reviews, err := e.svc.Reviews(t.Context(), e.chg)
	if err != nil {
		t.Fatal(err)
	}
	if len(reviews) != 1 || reviews[0].State != store.ReviewSubmitted || reviews[0].Verdict != store.VerdictApprove {
		t.Fatalf("reviews after S A = %+v", reviews)
	}
	// An empty comment review is refused, as from the CLI.
	e.press("S")
	e.pressRun("C")
	if !e.m.statusErr || !strings.Contains(e.m.status, "empty") {
		t.Errorf("S C on an empty review: status %q", e.m.status)
	}
}

func TestStepUnreviewed(t *testing.T) {
	e := newTUIEnv(t)
	e.repo.Write("b.go", "package main\n")
	e.repo.Commit("second")
	e.repo.Write("c.go", "package main\n")
	third := e.repo.Commit("third")
	e.drain(e.m.loadCmd())
	// Mark the second commit reviewed: > from the first skips it.
	e.openNav("second")
	e.pressRun("M")
	e.openNav("say hello")
	e.press(">")
	if v := e.m.views[e.m.current]; v.commit.SHA != third {
		t.Fatalf("> opened %q, want the third commit", e.m.viewLabel(v))
	}
	e.press(">")
	if !strings.Contains(e.m.status, "no unreviewed commit after") {
		t.Errorf("> at the last unreviewed commit: status %q", e.m.status)
	}
	e.press("<")
	if v := e.m.views[e.m.current]; v.commit.Subject() != "say hello" {
		t.Errorf("< opened %q, want the first commit", e.m.viewLabel(v))
	}
}

// TestDiffsLoadLazily checks that a change opens with file lists only, that a view's diff loads
// when it opens, and that a database reload keeps what was loaded.
func TestDiffsLoadLazily(t *testing.T) {
	e := newTUIEnv(t)
	sha := e.m.data.commits[0].SHA
	for _, f := range e.m.data.commitFiles[sha] {
		if len(f.Hunks) > 0 {
			t.Fatalf("%s loaded hunks before its commit was opened", f.Path())
		}
	}
	if len(e.m.data.commitFiles[sha]) != 2 {
		t.Fatalf("file list = %+v, want the message and main.go", e.m.data.commitFiles[sha])
	}
	e.openNav("say hello")
	if !e.m.data.loaded["commit:"+sha] || len(e.m.data.commitFiles[sha][1].Hunks) == 0 {
		t.Fatal("opening the commit did not load its diff")
	}
	// An action reloads the database only, keeping the loaded diff.
	e.cursorTo(addedLine)
	e.press("c")
	e.typeText("note")
	e.pressRun("ctrl+s")
	if !e.m.data.loaded["commit:"+sha] || len(e.m.data.commitFiles[sha][1].Hunks) == 0 {
		t.Error("the reload after an action dropped the loaded diff")
	}
	if len(e.m.data.threads) != 1 {
		t.Errorf("threads after the reload = %d, want 1", len(e.m.data.threads))
	}
}

// TestAsyncViewLoad walks the asynchronous path: opening a view queues its load, the title says it
// is loading, and the loaded message fills it in. o on a commit's thread waits for the whole diff.
func TestAsyncViewLoad(t *testing.T) {
	e := newTUIEnv(t)
	e.m.syncLoads = false
	ctx := t.Context()
	first := e.m.data.commits[0].SHA
	v, err := e.svc.StartThread(ctx, e.chg, review.NewThread{
		Scope: store.ScopeCommit, Commit: first, Path: "main.go", StartLine: 4, Body: "hm",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Submit(ctx, e.chg, store.VerdictComment, ""); err != nil {
		t.Fatal(err)
	}
	e.drain(e.m.reloadCmd())

	e.openNav("say hello")
	if len(e.m.pendingLoads) != 1 || !strings.Contains(e.screen(), "(loading)") {
		t.Fatalf("opening a commit: pending %v, screen:\n%s", e.m.pendingLoads, e.screen())
	}
	i := e.m.pendingLoads[0]
	e.m.pendingLoads = nil
	e.m.Update(e.m.loadViewCmd(i)())
	if strings.Contains(e.screen(), "(loading)") || !e.m.data.loaded["commit:"+first] {
		t.Fatalf("after the load:\n%s", e.screen())
	}

	e.openNav("Overview")
	e.cursorTo(func(r row) bool { return r.kind == rowThread && r.thread.ID == v.ID })
	_, cmd := e.m.Update(keyMsg("o"))
	if e.m.pendingThread == nil || e.m.views[e.m.current].kind != viewDiff {
		t.Fatalf("o before the whole diff loaded: pending %v, view %q", e.m.pendingThread, e.m.viewLabel(e.m.views[e.m.current]))
	}
	runViewLoads(e, cmd)
	if cur := e.m.main.rows[e.m.main.cursor]; cur.kind != rowThread || cur.thread.ID != v.ID {
		t.Errorf("after the whole diff loaded, cursor on %+v, want the thread", cur)
	}
}

// runViewLoads runs a command's view loads, including those inside a batch, and feeds them back.
func runViewLoads(e *tuiEnv, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			runViewLoads(e, c)
		}
	case viewLoadedMsg:
		e.m.Update(msg)
	}
}

// TestBranchMovingKeepsTheDiff moves the branch while an older commit is open, as an agent committing
// a fix does, and checks the commit's diff stays on screen with the cursor where it was.
func TestBranchMovingKeepsTheDiff(t *testing.T) {
	e := newTUIEnv(t)
	e.m.syncLoads = false
	e.openNav("say hello")
	runViewLoads(e, e.m.loadViewCmd(e.m.pendingLoads[0]))
	e.m.pendingLoads = nil
	e.cursorTo(addedLine)
	before := e.m.here()

	e.repo.Write("fix.go", "package main\n")
	e.repo.Commit("fix")
	msg := e.m.refreshCmd(true)().(refreshMsg)
	if !msg.headMoved {
		t.Fatal("the branch moving went unnoticed")
	}
	_, cmd := e.m.Update(msg)
	e.drain(cmd)
	if e.m.data.revision.Seq != 2 {
		t.Fatalf("revision = %d, want 2", e.m.data.revision.Seq)
	}
	if e.m.needsLoad(e.m.views[e.m.current]) {
		t.Error("the open commit lost its diff when the branch moved")
	}
	if got := e.m.here(); got != before {
		t.Errorf("cursor moved from %+v to %+v", before, got)
	}
}

func TestMarkingStaysPutByDefault(t *testing.T) {
	e := newTUIEnv(t)
	e.repo.Write("other.go", "package main\n")
	e.repo.Commit("add other")
	e.drain(e.m.loadCmd())
	e.openNav("say hello")
	// Marking every file of the commit leaves you on it, on the file just marked.
	e.cursorTo(func(r row) bool { return r.kind == rowFile && r.file == 1 })
	e.pressRun("m")
	if v := e.m.views[e.m.current]; v.commit.Subject() != "say hello" {
		t.Fatalf("marking moved to %q", e.m.viewLabel(v))
	}
	if r := e.m.main.rows[e.m.main.cursor]; r.kind != rowFile || r.file != 1 {
		t.Errorf("cursor on %+v, want the file just marked", r)
	}
}

func TestAutoAdvanceOnlyMovesForward(t *testing.T) {
	e := newTUIEnv(t)
	e.repo.Write("a.go", "package main\n", "b.go", "package main\n")
	e.repo.Commit("two files")
	e.drain(e.m.loadCmd())
	e.openNav("two files")
	e.press("+")
	// Mark b.go, the last file, while a.go above it is unreviewed: stay, and say so.
	e.cursorTo(func(r row) bool { return r.kind == rowFile && r.file == 2 })
	e.pressRun("m")
	if r := e.m.main.rows[e.m.main.cursor]; r.kind != rowFile || r.file != 2 {
		t.Errorf("cursor moved to %+v, want it kept on b.go", r)
	}
	if !strings.Contains(e.m.status, "1 earlier file is still unreviewed") {
		t.Errorf("status = %q", e.m.status)
	}
}

// The interdiff takes no comments or marks: its keys say so, rather than passing to the change.
func TestInterdiffIsReadOnly(t *testing.T) {
	e := newTUIEnv(t)
	e.repo.Write("main.go", gittest.Lines("package main", "", "func main() {", "\tprintln(\"hello, world\")", "}"))
	e.repo.Commit("greet the world")
	e.drain(e.m.loadCmd())
	e.openNav("Since rev 1")
	e.press("l")
	e.cursorTo(addedLine)
	for _, k := range []string{"c", "C", "m"} {
		e.m.status = ""
		e.press(k)
		if e.m.mode != modeNormal || !strings.Contains(e.m.status, "read-only") {
			t.Errorf("%s in the interdiff: mode %d, status %q", k, e.m.mode, e.m.status)
		}
	}
}

// zR and zM open and close every thread in the overview, and zO and zC on a review's bar those of
// that review alone.
func TestOverviewFoldsThreads(t *testing.T) {
	e := newTUIEnv(t)
	ctx := t.Context()
	var first, second []string
	for _, round := range []*[]string{&first, &second} {
		for _, body := range []string{"one", "two"} {
			v, err := e.svc.StartThread(ctx, e.chg, review.NewThread{Scope: store.ScopeChange, Body: body})
			if err != nil {
				t.Fatal(err)
			}
			*round = append(*round, v.ID)
		}
		if _, err := e.svc.Submit(ctx, e.chg, store.VerdictComment, "summary"); err != nil {
			t.Fatal(err)
		}
	}
	e.drain(e.m.loadCmd())
	e.openNav("Overview")
	collapsed := func() map[string]bool {
		out := map[string]bool{}
		for _, th := range e.m.data.threads {
			if !th.Summary {
				out[th.ID] = e.m.threadCollapsed(th)
			}
		}
		return out
	}
	all := func(ids []string, c bool, into map[string]bool) map[string]bool {
		for _, id := range ids {
			into[id] = c
		}
		return into
	}
	e.press("z", "M")
	if got, want := collapsed(), all(second, true, all(first, true, map[string]bool{})); !reflect.DeepEqual(got, want) {
		t.Errorf("after zM: %v, want every thread collapsed", got)
	}
	e.press("z", "R")
	if got, want := collapsed(), all(second, false, all(first, false, map[string]bool{})); !reflect.DeepEqual(got, want) {
		t.Errorf("after zR: %v, want every thread open", got)
	}
	e.cursorTo(func(r row) bool { return r.kind == rowReview && r.review != nil && r.review.Seq == 1 })
	e.press("z", "C")
	if got, want := collapsed(), all(second, false, all(first, true, map[string]bool{})); !reflect.DeepEqual(got, want) {
		t.Errorf("after zC on review 1: %v, want its threads collapsed and review 2's open", got)
	}
	e.press("z", "O")
	if got, want := collapsed(), all(second, false, all(first, false, map[string]bool{})); !reflect.DeepEqual(got, want) {
		t.Errorf("after zO on review 1: %v, want every thread open", got)
	}
}

// i and I go to the next and previous unresolved thread, in this commit or else the nearest commit
// that has one, passing over resolved threads.
func TestStepUnresolved(t *testing.T) {
	e := newTUIEnv(t)
	ctx := t.Context()
	first := strings.TrimSpace(e.repo.Git("rev-parse", "HEAD"))
	e.repo.Write("main.go", gittest.Lines("package main", "", "func main() {", "\tprintln(\"hello, world\")", "}"))
	second := e.repo.Commit("greet the world")
	if _, _, err := e.svc.Sync(ctx, e.chg); err != nil {
		t.Fatal(err)
	}
	start := func(sha, body string) review.ThreadView {
		v, err := e.svc.StartThread(ctx, e.chg, review.NewThread{Scope: store.ScopeCommit, Commit: sha,
			Path: "main.go", StartLine: 4, Body: body})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	a := start(first, "in the first commit")
	resolved := start(second, "resolved in the second")
	b := start(second, "open in the second")
	if _, err := e.svc.Submit(ctx, e.chg, store.VerdictComment, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.SetThreadState(ctx, resolved.ID, store.ThreadResolved); err != nil {
		t.Fatal(err)
	}
	e.drain(e.m.loadCmd())
	e.openNav("say hello")
	e.press("l", "g")
	at := func() string {
		if r := e.m.main.rows[e.m.main.cursor]; r.kind == rowThread {
			return r.thread.ID
		}
		return ""
	}
	e.press("i")
	if at() != a.ID {
		t.Fatalf("i from the top of the first commit: cursor on %q, want its thread", at())
	}
	e.press("i")
	if v := e.m.views[e.m.current]; v.kind != viewCommit || v.commit.Subject() != "greet the world" || at() != b.ID {
		t.Fatalf("i past the first commit's last thread: view %q, cursor on %q, want the second commit's open thread", v.commit.Subject(), at())
	}
	e.press("i")
	if at() != b.ID || !strings.Contains(e.m.status, "no unresolved thread after") {
		t.Errorf("i on the last unresolved thread: cursor on %q, status %q", at(), e.m.status)
	}
	e.press("I")
	if v := e.m.views[e.m.current]; v.commit.Subject() != "say hello" || at() != a.ID {
		t.Errorf("I back: view %q, cursor on %q, want the first commit's thread", v.commit.Subject(), at())
	}
}

// A commit's header shows its whole message, reviewed or not, and a thread on the message shows
// while the message's own file is folded.
func TestCommitHeaderShowsTheMessage(t *testing.T) {
	e := newTUIEnv(t)
	ctx := t.Context()
	sha := strings.TrimSpace(e.repo.Git("rev-parse", "HEAD"))
	v, err := e.svc.StartThread(ctx, e.chg, review.NewThread{Scope: store.ScopeCommit, Commit: sha,
		Path: review.CommitMsgPath, StartLine: 1, Body: "capitalize"})
	if err != nil {
		t.Fatal(err)
	}
	e.drain(e.m.loadCmd())
	e.openNav("say hello")
	e.press("l", "M")
	screen := e.screen()
	for _, want := range []string{"say hello", "Longer explanation.", "Test committed", "+1 -1  commit " + shortSHA(sha)} {
		if !strings.Contains(screen, want) {
			t.Errorf("header lacks %q once reviewed:\n%s", want, screen)
		}
	}
	shown := false
	for _, r := range e.m.main.rows {
		shown = shown || r.kind == rowThread && r.thread.ID == v.ID
	}
	if !shown {
		t.Errorf("the message's thread is hidden with its folded file")
	}
}

// j and k move through the file list both ways, though the commit message is not one of its
// entries.
func TestFileListMovesBothWays(t *testing.T) {
	e := newTUIEnv(t)
	e.repo.Write("a.go", "package main\n", "b.go", "package main\n")
	e.repo.Commit("two files")
	e.drain(e.m.loadCmd())
	e.openNav("two files")
	e.m.setFocus(focusFiles)
	e.press("g")
	var got []int
	for _, k := range []string{"j", "k", "down", "up"} {
		e.press(k)
		got = append(got, e.m.filesNav.pos)
	}
	if want := []int{1, 0, 1, 0}; !reflect.DeepEqual(got, want) {
		t.Errorf("file list positions after j k down up = %v, want %v", got, want)
	}
}

// In every view, every view and file the main pane shows has its own entry in the sidebar, found
// by what it shows: the cursor on any file selects that file's entry.
func TestSidebarFollowsEveryFile(t *testing.T) {
	e := goldenEnv(t)
	for vi := range e.m.views {
		// Setting the view loads its diff, so read it after.
		e.m.setView(vi)
		v := e.m.views[vi]
		if !e.m.viewsNav.show(vi, -1) || e.m.viewsNav.items[e.m.viewsNav.pos].view != vi {
			t.Errorf("view %q has no entry of its own", e.m.viewLabel(v))
		}
		for i, r := range e.m.main.rows {
			if r.file < 0 || isMessage(v.files[r.file]) {
				continue
			}
			e.m.main.cursor = i
			e.m.syncNav()
			if it := e.m.filesNav.items[e.m.filesNav.pos]; it.view != vi || it.file != r.file {
				t.Errorf("view %q, cursor on %s: sidebar selects file %d of view %d", e.m.viewLabel(v), v.files[r.file].Path(), it.file, it.view)
			}
		}
	}
}

// Scrolled into a file, its header stays pinned at the top of the diff, and a click there is on
// the header.
func TestStickyFileHeader(t *testing.T) {
	e := newTUIEnv(t)
	e.repo.Write("long.txt", gittest.Lines(gittest.Numbered(40)...))
	e.repo.Commit("add long file")
	e.drain(e.m.loadCmd())
	e.m.Update(tea.WindowSizeMsg{Width: 120, Height: 20})
	e.openNav("add long file")
	e.press("l")
	e.cursorTo(func(r row) bool { return r.kind == rowLine && r.line != nil && r.line.Text == "line 30" })
	nw, _, _ := e.m.layoutSizes()
	// Under the commit's header, pinned above it.
	top := func() string { return strings.Split(e.screen(), "\n")[2][nw+1:] }
	if !strings.Contains(top(), "A long.txt") {
		t.Fatalf("top of the diff, scrolled into long.txt: %q", top())
	}
	e.m.Update(tea.MouseClickMsg{X: nw + 10, Y: 2, Button: tea.MouseLeft})
	if r := e.m.main.rows[e.m.main.cursor]; r.kind != rowFile {
		t.Errorf("click on the pinned header put the cursor on %+v", r)
	}
	e.press("g")
	shown := 0
	for _, l := range strings.Split(e.screen(), "\n")[1:] {
		if len(l) > nw && strings.Contains(l[nw+1:], "A long.txt") {
			shown++
		}
	}
	if shown != 1 {
		t.Errorf("at the top, the header shows %d times in the diff:\n%s", shown, e.screen())
	}
}

// The sidebar is split in half between the views and the files, the file list there even on the
// overview, so the divider stays put as views change.
func TestSidebarSplitStaysPut(t *testing.T) {
	e := goldenEnv(t)
	divider := func() int {
		t.Helper()
		for y, line := range strings.Split(e.screen(), "\n") {
			if strings.HasPrefix(line, "-----") {
				return y
			}
		}
		t.Fatalf("no divider:\n%s", e.screen())
		return 0
	}
	e.openNav("Overview")
	on := divider()
	e.openNav("say hello")
	if got := divider(); got != on || on != 19 {
		t.Errorf("divider on line %d on the overview and %d on a commit, want 19 on both", on, got)
	}
}

// o and O never end silently. A thread whose lines change in a later commit opens in its commit,
// saying so; an outdated thread opens its file at about where its lines were, saying so; and one
// whose file is gone says that.
func TestOpenThreadsThatMoved(t *testing.T) {
	e := newTUIEnv(t)
	e.repo.Write("gone.txt", gittest.Lines("one", "two", "three"))
	e.repo.Commit("add gone")
	sha := strings.TrimSpace(e.repo.Git("rev-parse", "HEAD"))
	e.repo.Git("rm", "-q", "gone.txt")
	e.repo.Commit("remove gone")
	lines := gittest.Numbered(12)
	e.repo.Write("notes.txt", gittest.Lines(lines...))
	e.repo.Commit("change notes")
	if _, _, err := e.svc.Sync(t.Context(), e.chg); err != nil {
		t.Fatal(err)
	}
	later, err := e.svc.StartThread(t.Context(), e.chg, review.NewThread{Scope: store.ScopeCommit, Commit: sha, Path: "gone.txt", StartLine: 2, Body: "two?"})
	if err != nil {
		t.Fatal(err)
	}
	onDiff, err := e.svc.StartThread(t.Context(), e.chg, review.NewThread{Scope: store.ScopeDiff, Path: "notes.txt", StartLine: 6, Body: "still six?"})
	if err != nil {
		t.Fatal(err)
	}
	open := func(id, key string) {
		t.Helper()
		e.drain(e.m.loadCmd())
		e.openNav("Overview")
		e.pressRun("l")
		e.cursorTo(func(r row) bool { return r.kind == rowThread && r.thread.ID == id })
		e.m.status = ""
		e.press(key)
	}
	open(later.ID, "o")
	if v := e.m.views[e.m.current]; v.kind != viewCommit || !strings.Contains(e.m.status, "a later commit changes its lines") {
		t.Errorf("o on a thread changed later opened %q, status %q", e.m.viewLabel(v), e.m.status)
	}

	// A new revision rewrites the line the diff's thread is on, which makes it outdated.
	lines[5] = "line six, rewritten entirely"
	e.repo.Write("notes.txt", gittest.Lines(lines...))
	e.repo.Git("commit", "-q", "--amend", "-am", "change notes")
	if _, _, err := e.svc.Sync(t.Context(), e.chg); err != nil {
		t.Fatal(err)
	}
	open(onDiff.ID, "o")
	r := e.m.main.rows[e.m.main.cursor]
	if v := e.m.views[e.m.current]; v.kind != viewDiff || r.kind != rowLine || lineOn(r, anchor.SideNew) != 6 || !strings.Contains(e.m.status, "outdated") {
		t.Errorf("o on an outdated thread opened %q at %+v, status %q; want line 6 of the whole diff", e.m.viewLabel(v), r, e.m.status)
	}

	e.repo.Git("rm", "-q", "notes.txt")
	e.repo.Git("commit", "-q", "--amend", "--allow-empty", "-m", "change notes")
	if _, _, err := e.svc.Sync(t.Context(), e.chg); err != nil {
		t.Fatal(err)
	}
	open(onDiff.ID, "o")
	if !e.m.statusErr || !strings.Contains(e.m.status, "notes.txt is no longer in") {
		t.Errorf("o on a thread whose file is gone: status %q", e.m.status)
	}
}

// Advancing to the next commit opens it at its top, with its message in view, and the cursor on
// its first unreviewed file.
func TestAdvancingToACommitShowsItsMessage(t *testing.T) {
	e := newTUIEnv(t)
	e.repo.Write("notes.txt", gittest.Lines(gittest.Numbered(80)...))
	e.repo.Commit("Add notes\n\n" + strings.Repeat("A paragraph of the why, at some length.\n", 10))
	e.drain(e.m.loadCmd())
	e.m.autoAdvance = true
	e.openNav("say hello")
	e.pressRun("l")
	e.cursorTo(func(r row) bool { return r.kind == rowCommit })
	e.pressRun("m")
	v := e.m.views[e.m.current]
	r := e.m.main.rows[e.m.main.cursor]
	if v.commit.Subject() != "Add notes" || r.kind != rowFile || e.m.main.offset != 0 {
		t.Errorf("advanced to %q, cursor on %+v, offset %d; want the next commit at its top, on its first file", v.commit.Subject(), r, e.m.main.offset)
	}
}

// A thread a fixup moved says its lines changed, and shows the line it was made on.
func TestCarriedThreadShowsWhatItWasOn(t *testing.T) {
	e := newTUIEnv(t)
	sha := strings.TrimSpace(e.repo.Git("rev-parse", "HEAD"))
	if _, err := e.svc.StartThread(t.Context(), e.chg, review.NewThread{Scope: store.ScopeCommit, Commit: sha, Path: "main.go", StartLine: 4, Body: "greet the world"}); err != nil {
		t.Fatal(err)
	}
	e.repo.Write("main.go", gittest.Lines("package main", "", "func main() {", "\tprintln(\"hello, world\")", "}"))
	e.repo.Git("commit", "-q", "--amend", "-a", "--no-edit")
	if _, _, err := e.svc.Sync(t.Context(), e.chg); err != nil {
		t.Fatal(err)
	}
	e.drain(e.m.loadCmd())
	e.openNav("say hello")
	screen := e.screen()
	for _, want := range []string{"lines changed", `was:     println("hello")`, "greet the world"} {
		if !strings.Contains(screen, want) {
			t.Errorf("the commit does not show %q:\n%s", want, screen)
		}
	}
}

// Quitting saves where you were in the change, and opening it again goes back there: the view,
// the row the cursor is on, how far down the screen, and split mode.
func TestReopenWhereYouWere(t *testing.T) {
	e := goldenEnv(t)
	e.openNav("say hello")
	e.pressRun("l")
	e.cursorTo(func(r row) bool { return addedLine(r) && strings.Contains(r.line.Text, "println") })
	e.press("s")
	was := e.m.here()
	e.m.savePlace()

	m, err := newModel(t.Context(), e.svc, e.chg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.close)
	m.syncLoads, m.glyphsSet = true, true
	p, ok := m.readPlace(e.chg)
	if !ok {
		t.Fatal("no place saved")
	}
	m.savedPlace = &p
	again := &tuiEnv{t: t, repo: e.repo, svc: e.svc, m: m, chg: e.chg, store: e.store}
	again.m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	again.drain(m.loadCmd())
	if got := m.here(); got != was || !m.split || m.focus != focusMain {
		t.Errorf("reopened at %+v, split %v, focus %d; want %+v, split, the diff focused", got, m.split, m.focus, was)
	}
}

// The line numbers of the lines a thread is on are tinted, and the lines themselves while the
// cursor is on the thread.
func TestThreadRanges(t *testing.T) {
	e := newTUIEnv(t)
	lines := gittest.Numbered(8)
	e.repo.Write("notes.txt", gittest.Lines(lines...))
	e.repo.Commit("add notes")
	e.drain(e.m.loadCmd())
	if _, err := e.svc.StartThread(t.Context(), e.chg, review.NewThread{Scope: store.ScopeDiff, Path: "notes.txt", StartLine: 3, EndLine: 5, Body: "these three"}); err != nil {
		t.Fatal(err)
	}
	e.drain(e.m.loadCmd())
	e.openNav("All changes")
	e.pressRun("l")
	// The line numbers of lines a thread is on are on the commented surface's background.
	_, sample, _ := strings.Cut(e.m.r.th.Render(look.Commented, look.Default(" ")), "48;2;")
	bg, _, _ := strings.Cut(sample, "m")
	bg = "48;2;" + bg
	tinted := map[int]bool{}
	for i, r := range e.m.main.rows {
		if r.kind == rowLine && r.line != nil && e.m.views[e.m.current].files[r.file].Path() == "notes.txt" {
			tinted[r.line.NewLine] = strings.Contains(e.m.renderMainRow(i, rowState{})[0], bg)
		}
	}
	want := map[int]bool{1: false, 2: false, 3: true, 4: true, 5: true, 6: false, 7: false, 8: false}
	if !reflect.DeepEqual(tinted, want) {
		t.Errorf("tinted line numbers = %v, want %v", tinted, want)
	}
	focused := func() []bool {
		var out []bool
		for i, r := range e.m.main.rows {
			if r.kind == rowLine && r.line != nil && r.line.NewLine >= 2 && r.line.NewLine <= 6 && e.m.views[e.m.current].files[r.file].Path() == "notes.txt" {
				_, n := e.m.main.rows[i].covers(e.m.focusedThread())
				out = append(out, n)
			}
		}
		return out
	}
	e.cursorTo(func(r row) bool { return r.kind == rowThread && r.thread.Comments[0].Body == "these three" })
	if got, want := focused(), []bool{false, true, true, true, false}; !reflect.DeepEqual(got, want) {
		t.Errorf("lines 2 to 6 tinted = %v, want %v", got, want)
	}
}

// The overview opens at its newest end when there is nowhere saved to open, and its change details
// stay pinned under the title bar however far it scrolls.
func TestOverviewOpensAtItsNewestEnd(t *testing.T) {
	e := goldenEnv(t)
	m, err := newModel(t.Context(), e.svc, e.chg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.close)
	m.syncLoads, m.glyphsSet = true, true
	again := &tuiEnv{t: t, repo: e.repo, svc: e.svc, m: m, chg: e.chg, store: e.store}
	again.m.Update(tea.WindowSizeMsg{Width: 120, Height: 20})
	again.drain(m.loadCmd())
	if v := m.views[m.current]; v.kind != viewOverview || m.main.item != len(m.main.items)-1 {
		t.Errorf("opened on view %d at item %d of %d, want the overview's last", v.kind, m.main.item, len(m.main.items))
	}
	for _, keys := range [][]string{nil, {"g"}, {"G"}} {
		again.press(keys...)
		lines := strings.Split(again.screen(), "\n")
		if !strings.Contains(lines[1], "#1 feature") || !strings.Contains(lines[3], "Threads: ") {
			t.Errorf("after %q the details are not pinned:\n%s", keys, again.screen())
		}
	}
}

// Under the files list's header, a summary of the view's files: how many, and their size, with
// the entries after it, which clicks still reach; a click on the summary picks no file.
func TestFilesSummary(t *testing.T) {
	e := goldenEnv(t)
	e.openNav("All changes")
	lines := strings.Split(e.screen(), "\n")
	summary := -1
	for y, l := range lines {
		if strings.HasPrefix(l, " 2 files") {
			summary = y
		}
	}
	if summary < 0 {
		t.Fatalf("no summary under the files header:\n%s", e.screen())
	}
	got := []string{strings.TrimSpace(strings.SplitN(lines[summary], "|", 2)[0])}
	e.m.setFocus(focusViews)
	e.m.Update(tea.MouseClickMsg{X: 2, Y: summary, Button: tea.MouseLeft})
	got = append(got, fmt.Sprintf("summary click: pos %d", e.m.filesNav.pos))
	e.m.Update(tea.MouseClickMsg{X: 2, Y: summary + 2, Button: tea.MouseLeft})
	got = append(got, fmt.Sprintf("second file click: focus files %v, pos %d", e.m.focus == focusFiles, e.m.filesNav.pos))
	want := []string{"2 files Y Filter", "summary click: pos 0", "second file click: focus files true, pos 1"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("summary and clicks (-want +got):\n%s", diff)
	}
}

// Hovering a file whose name is cut shows it whole on its line, drawn over the diff beside it, so
// nothing else on the screen moves. Off the sidebar, the line is cut again.
func TestSidebarPeek(t *testing.T) {
	e, long, y := longNameEnv(t)
	nw, _, _ := e.m.layoutSizes()
	before := strings.Split(e.screen(), "\n")
	e.m.Update(tea.MouseMotionMsg{X: 1, Y: y})
	after := strings.Split(e.screen(), "\n")
	for i := range before {
		if i != y && after[i] != before[i] {
			t.Errorf("line %d changed: %q, was %q", i, after[i], before[i])
		}
	}
	// The entry covers the start of the line beside it, closed by a space, and leaves the rest.
	peek := "A " + long + " +1 -0 "
	if want := peek + before[y][len(peek):]; after[y] != want {
		t.Errorf("hovered line = %q, want %q", after[y], want)
	}
	e.m.Update(tea.MouseMotionMsg{X: nw + 10, Y: y})
	if got := strings.Split(e.screen(), "\n")[y]; got != before[y] {
		t.Errorf("line off the sidebar = %q, want %q", got, before[y])
	}
	// A peek is on a surface of its own, and what it covers fades: here a hunk header beside a view.
	vy := slices.IndexFunc(before, func(l string) bool { return strings.HasPrefix(l, "All changes (2 fi...") })
	e.m.Update(tea.MouseMotionMsg{X: 1, Y: vy})
	got := strings.Split(e.m.render(), "\n")[vy]
	label := "All changes (2 files) "
	want := e.m.r.th.Draw(look.Peek, len(label), look.Text(label)) + e.m.r.th.Render(look.Plain, look.Muted(before[vy][len(label):]))
	if !reflect.DeepEqual(cells.Parse(got), cells.Parse(want)) {
		t.Errorf("view peek = %q, want %q", got, want)
	}
}

// longNameEnv is a change with a file whose name the sidebar cuts, showing the whole diff, and the
// screen line of the file's entry.
func longNameEnv(t *testing.T) (*tuiEnv, string, int) {
	t.Helper()
	e := newTUIEnv(t)
	long := "internal/some/deeply/nested/package/with_a_long_name.go"
	e.repo.Write(long, gittest.Lines("package nested"))
	e.repo.Commit("add nested")
	if _, _, err := e.svc.Sync(t.Context(), e.chg); err != nil {
		t.Fatal(err)
	}
	e.pressRun("R")
	e.openNav("All changes")
	nw, _, _ := e.m.layoutSizes()
	y := slices.IndexFunc(strings.Split(e.screen(), "\n"), func(l string) bool { return strings.Contains(l[:nw], "g_name.go") })
	if y < 0 {
		t.Fatalf("no entry for %s:\n%s", long, e.screen())
	}
	return e, long, y
}

// The file list's names scroll sideways, by shift and the arrows or by the wheel, from the end of a
// name cut at the front back to its start, and no further.
func TestSidebarScrollNames(t *testing.T) {
	e, _, y := longNameEnv(t)
	nw, _, _ := e.m.layoutSizes()
	e.press("h")
	shiftKey := func(code rune, n int) {
		for range n {
			e.m.Update(tea.KeyPressMsg{Code: code, Mod: tea.ModShift})
		}
	}
	wheel := func(b tea.MouseButton, mod tea.KeyMod) {
		e.m.Update(tea.MouseWheelMsg{X: 1, Y: y, Button: b, Mod: mod})
	}
	entry := func() string { return strings.Split(e.screen(), "\n")[y][:nw] }
	var got []string
	got = append(got, entry())
	shiftKey(tea.KeyLeft, 1)
	got = append(got, entry())
	shiftKey(tea.KeyLeft, 20)
	got = append(got, entry())
	shiftKey(tea.KeyRight, 1)
	got = append(got, entry())
	wheel(tea.MouseWheelRight, 0)
	wheel(tea.MouseWheelDown, tea.ModShift)
	got = append(got, entry())
	wheel(tea.MouseWheelLeft, 0)
	got = append(got, entry())
	want := []string{
		"A ...g_name.go +1 -0",
		"A ..._long_... +1 -0",
		"A internal/... +1 -0",
		"A ...l/some... +1 -0",
		"A ...eeply/... +1 -0",
		"A ...me/dee... +1 -0",
	}
	if !slices.Equal(got, want) {
		t.Errorf("entries = %q, want %q", got, want)
	}
}

// After z, a box lists what each next key does, a line each, so none is cut short; it goes with
// the next key.
func TestPrefixHintsFit(t *testing.T) {
	e := newTUIEnv(t)
	e.openNav("say hello")
	e.press("z")
	var got []string
	for _, l := range e.m.prefixHints() {
		l = strings.TrimSpace(strings.Trim(strings.TrimSpace(ansi.Strip(l)), "|"))
		if l != "" && !strings.HasPrefix(l, "+-") {
			got = append(got, l)
		}
	}
	want := []string{"z ...", "zo open the fold", "zc close the fold", "za toggle the fold", "zO open all under it",
		"zC close all under it", "zR open every fold", "zM close every fold"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("hints after z (-want +got):\n%s", diff)
	}
	if !strings.Contains(e.screen(), "zC close all under it") {
		t.Errorf("the hints are not on screen whole:\n%s", e.screen())
	}
	e.press("o")
	if hints := e.m.prefixHints(); hints != nil || strings.Contains(e.screen(), "zo open the fold") {
		t.Errorf("after the next key the hints stay: %q", hints)
	}
}

// W hides whitespace changes in every file of the change: a file with only those says so in place
// of its lines, and W again shows them.
func TestHideWhitespace(t *testing.T) {
	e := newTUIEnv(t)
	e.repo.Write("main.go", gittest.Lines("package main", "", "func main() {", "    println(\"hello\")", "}"),
		"new.go", gittest.Lines("package main"))
	e.repo.Commit("reindent")
	e.drain(e.m.loadCmd())
	e.openNav("reindent")
	if screen := e.screen(); !strings.Contains(screen, `    println("hello")`) || strings.Contains(screen, "whitespace only") {
		t.Fatalf("before W, the reindented line should show:\n%s", screen)
	}
	e.press("W")
	screen := e.screen()
	if strings.Contains(screen, `println("hello")`) || !strings.Contains(screen, "whitespace only") ||
		!strings.Contains(screen, "new.go") || !strings.Contains(screen, "whitespace hidden") {
		t.Fatalf("W should hide the reindented line and say main.go is whitespace only:\n%s", screen)
	}
	e.press("W")
	if screen := e.screen(); !strings.Contains(screen, `    println("hello")`) || strings.Contains(screen, "whitespace only") ||
		strings.Contains(screen, "whitespace hidden") {
		t.Fatalf("W again should show the reindented line:\n%s", screen)
	}
}

// A view loaded with options since changed is not shown: W pressed twice while the first load is
// out leaves the whitespace changes showing.
func TestStaleWhitespaceLoadIsDropped(t *testing.T) {
	e := newTUIEnv(t)
	e.repo.Write("main.go", gittest.Lines("package main", "", "func main() {", "    println(\"hello\")", "}"))
	e.repo.Commit("reindent")
	e.drain(e.m.loadCmd())
	e.m.syncLoads = false
	e.openNav("reindent")
	runViewLoads(e, e.m.loadViewCmd(e.m.pendingLoads[0]))
	e.m.pendingLoads = nil

	e.press("W")
	hiding := e.m.loadViewCmd(e.m.current)
	e.m.pendingLoads = nil
	e.press("W")
	showing := e.m.loadViewCmd(e.m.current)
	e.m.pendingLoads = nil
	runViewLoads(e, showing)
	runViewLoads(e, hiding)
	if screen := e.screen(); !strings.Contains(screen, `    println("hello")`) || strings.Contains(screen, "whitespace only") {
		t.Fatalf("the load from before the second W replaced the one after it:\n%s", screen)
	}
}

// A file's menu hides its whitespace changes alone; its header then has a box to turn it back, and
// hiding them in every file starts every file over.
func TestHideWhitespaceInAFile(t *testing.T) {
	e := newTUIEnv(t)
	e.repo.Write("other.go", gittest.Lines("package main", "var x = 1"))
	e.repo.Commit("add other")
	e.repo.Write("main.go", gittest.Lines("package main", "", "func main() {", "    println(\"hello\")", "}"),
		"other.go", gittest.Lines("package main", "  var x = 1"))
	e.repo.Commit("reindent")
	e.drain(e.m.loadCmd())
	e.openNav("reindent")
	run := func(full string) {
		t.Helper()
		e.cursorTo(func(r row) bool { return r.kind == rowFile && e.m.views[e.m.current].files[r.file].Path() == "main.go" })
		e.pressRun("ctrl+p")
		for _, it := range e.m.picker.items {
			if it.full == full {
				e.m.closePicker()
				e.drain(it.run(e.m))
				return
			}
		}
		t.Fatalf("no %q among %+v", full, shownItems(e.m.picker.items))
	}
	run("File main.go: hide whitespace")
	screen := e.screen()
	if !strings.Contains(screen, "M main.go  whitespace only  [x] Hide whitespace   [ ] Viewed") ||
		!strings.Contains(screen, "  var x = 1") || strings.Contains(screen, "whitespace hidden") {
		t.Fatalf("main.go alone should hide its whitespace changes:\n%s", screen)
	}
	e.click("row", "show whitespace")
	if screen := e.screen(); !strings.Contains(screen, `    println("hello")`) || strings.Contains(screen, "Hide whitespace") {
		t.Fatalf("its box should show main.go's whitespace changes again:\n%s", screen)
	}
	run("File main.go: hide whitespace")
	run("File main.go: hide whitespace in all files")
	if screen := e.screen(); strings.Contains(screen, "Hide whitespace") || strings.Contains(screen, "  var x = 1") ||
		!strings.Contains(screen, "whitespace hidden") {
		t.Fatalf("every file should hide whitespace changes, none set apart:\n%s", screen)
	}
}

// A commit's subject heads its box as a bar with the commit's size, SHA, and Viewed box, and stays
// pinned at the top as it scrolls, drawn the same. The message line under it starts with "..." for
// the lines it hides, and a click on it is on the subject.
func TestStickyCommitHeader(t *testing.T) {
	local := time.Local
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = local })
	e := newTUIEnv(t)
	e.repo.Write("long.txt", gittest.Lines(gittest.Numbered(40)...))
	e.repo.Commit("Add a long file with a subject that is quite long indeed, long enough to cut\n\nFirst body line.\nSecond body line.")
	sha := strings.TrimSpace(e.repo.Git("rev-parse", "--short", "HEAD"))
	e.drain(e.m.loadCmd())
	e.m.Update(tea.WindowSizeMsg{Width: 120, Height: 20})
	e.openNav("Add a long file")
	e.press("l")
	e.press("j")
	nw, mw, _ := e.m.layoutSizes()
	lines := func(n int) []string {
		var out []string
		for _, l := range strings.Split(e.screen(), "\n")[1 : 1+n] {
			out = append(out, strings.TrimRight(l[nw+1:], " "))
		}
		return out
	}
	box := func(s string) string { return "| " + look.Fit(s, mw-4) + " |" }
	edge := "+" + strings.Repeat("-", mw-2) + "+"
	subject := "  Add a long file with a subject that is quite long ind...  +40 -0  commit " + sha + "  [ ] Viewed"
	for _, tc := range []struct {
		offset int
		want   []string
	}{
		{0, []string{subject, box(""), box("First body line."), box("Second body line."), box(""), box("Test committed 2026-01-01 00:00"), edge}},
		{2, []string{subject, box("... Second body line."), box(""), box("Test committed 2026-01-01 00:00"), edge}},
		// The author is not a message line, and is not marked.
		{4, []string{subject, box("Test committed 2026-01-01 00:00"), edge}},
	} {
		e.m.main.offset = tc.offset
		if got := lines(len(tc.want)); !slices.Equal(got, tc.want) {
			t.Errorf("offset %d:\n%q\nwant\n%q", tc.offset, got, tc.want)
		}
	}
	e.cursorTo(func(r row) bool { return r.kind == rowLine && r.line != nil && r.line.Text == "line 30" })
	if got, want := lines(2), []string{subject, "v A long.txt  +40 -0  [ ] Viewed"}; !slices.Equal(got, want) {
		t.Fatalf("scrolled into long.txt:\n%q\nwant\n%q", got, want)
	}
	e.m.Update(tea.MouseClickMsg{X: nw + 10, Y: 1, Button: tea.MouseLeft})
	if r := e.m.main.rows[e.m.main.cursor]; !e.m.isSubject(r) {
		t.Errorf("click on the pinned subject put the cursor on %+v", r)
	}
}

// The cursor never sits under the headers pinned over the top of the diff: moving up keeps the
// scrolloff margin under them, and the wheel drags the cursor to the first row under them.
func TestCursorNotUnderPinned(t *testing.T) {
	e := newTUIEnv(t)
	e.repo.Write("long.txt", gittest.Lines(gittest.Numbered(40)...))
	e.repo.Commit("Add a long file\n\nFirst body line.\nSecond body line.\nThird body line.")
	e.drain(e.m.loadCmd())
	e.m.Update(tea.WindowSizeMsg{Width: 120, Height: 16})
	e.openNav("Add a long file")
	e.press("l")
	p := &e.m.main
	// hidden is how the cursor sits under the pinned rows, if it does.
	hidden := func() string {
		pinned := p.pinnedRows()
		if slices.Contains(pinned, p.cursor) || p.cursorY() >= len(pinned) {
			return ""
		}
		return fmt.Sprintf("cursor on %+v at screen line %d, under %d pinned:\n%s", p.rows[p.cursor], p.cursorY(), len(pinned), e.screen())
	}
	e.cursorTo(func(r row) bool { return r.kind == rowLine && r.line != nil && r.line.Text == "line 30" })
	for p.cursor > 0 {
		e.press("k")
		// The scrolloff margin is kept under the pinned rows, not under the pane's top.
		pinned := p.pinnedRows()
		if !slices.Contains(pinned, p.cursor) && p.offset > 0 && p.cursorY() < len(pinned)+p.margin() {
			t.Fatalf("up: cursor on %+v at screen line %d, under %d pinned and a margin of %d:\n%s",
				p.rows[p.cursor], p.cursorY(), len(pinned), p.margin(), e.screen())
		}
	}
	nw, _, _ := e.m.layoutSizes()
	for range 20 {
		e.m.Update(tea.MouseWheelMsg{X: nw + 10, Y: 5, Button: tea.MouseWheelDown})
		if h := hidden(); h != "" {
			t.Fatalf("wheel down: %s", h)
		}
	}
}

// With the mouse over a commit's cut subject on its bar, the subject shows in full over what is
// beside and under it, wrapping at the screen's edge. Off it, it is cut again.
func TestSubjectPeek(t *testing.T) {
	words := "one two three four five six seven eight nine ten eleven twelve thirteen fourteen fifteen sixteen"
	for name, tc := range map[string]struct {
		subject string
		want    []string
	}{
		"fits the screen": {
			subject: "Add a long file with a subject that is quite long indeed, long enough to cut",
			want:    []string{"Add a long file with a subject that is quite long indeed, long enough to cut bde  [ ] Viewed m"},
		},
		"wraps": {
			subject: words + " " + words,
			want: []string{
				words,
				words,
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newTUIEnv(t)
			e.repo.Write("long.txt", gittest.Lines(gittest.Numbered(40)...))
			e.repo.Commit(tc.subject + "\n\nIts body.")
			e.drain(e.m.loadCmd())
			e.m.Update(tea.WindowSizeMsg{Width: 120, Height: 20})
			e.openNav(tc.subject[:10])
			e.press("l")
			e.m.render()
			zs := e.m.zones[subjectZone]
			if len(zs) != 1 {
				t.Fatalf("subject zones: %+v", zs)
			}
			z := zs[0]
			at := func() []string {
				var out []string
				for _, l := range strings.Split(e.screen(), "\n")[z.Y : z.Y+len(tc.want)] {
					out = append(out, strings.TrimRight(ansi.Cut(l, z.X, e.m.width), " "))
				}
				return out
			}
			e.m.Update(tea.MouseMotionMsg{X: z.X + 2, Y: z.Y})
			if got := at(); !slices.Equal(got, tc.want) {
				t.Fatalf("over the subject:\n%q\nwant\n%q", got, tc.want)
			}
			e.m.Update(tea.MouseMotionMsg{X: z.X + 2, Y: z.Y + 5})
			if got := at(); strings.Contains(got[0], tc.subject) {
				t.Errorf("off the subject, it still shows in full: %q", got)
			}
		})
	}
}

// The wheel scrolls a long sidebar list to its end and back, leaving the selection behind.
func TestSidebarWheelScrollsPastTheSelection(t *testing.T) {
	e := newTUIEnv(t)
	for i := range 60 {
		e.repo.Write("main.go", gittest.Lines("package main", fmt.Sprint(i)))
		e.repo.Commit(fmt.Sprintf("commit %d", i))
	}
	if _, _, err := e.svc.Sync(t.Context(), e.chg); err != nil {
		t.Fatal(err)
	}
	e.pressRun("R")
	_, _, _, rows := e.m.sidebarLine(2)
	type scrolled struct {
		Top int
		Pos int
	}
	pos := e.m.viewsNav.pos
	wheel := func(b tea.MouseButton) scrolled {
		for range 40 {
			e.m.Update(tea.MouseWheelMsg{X: 1, Y: 2, Button: b})
			e.screen()
		}
		return scrolled{e.m.viewsNav.top, e.m.viewsNav.pos}
	}
	got := []scrolled{wheel(tea.MouseWheelDown), wheel(tea.MouseWheelUp)}
	want := []scrolled{{len(e.m.viewsNav.items) - rows, pos}, {0, pos}}
	if !slices.Equal(got, want) {
		t.Errorf("scrolled = %+v, want %+v", got, want)
	}
}

// The mouse does nothing to a change still loading, whose views are not there yet.
func TestMouseBeforeLoad(t *testing.T) {
	e := newTUIEnv(t)
	m, err := newModel(t.Context(), e.svc, e.chg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.close)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	at := tea.Mouse{X: 80, Y: 5}
	for _, msg := range []tea.Msg{
		tea.MouseClickMsg{X: at.X, Y: at.Y, Button: tea.MouseLeft},
		tea.MouseReleaseMsg{X: at.X, Y: at.Y, Button: tea.MouseLeft},
		tea.MouseClickMsg{X: at.X, Y: at.Y, Button: tea.MouseRight},
		tea.MouseWheelMsg{X: at.X, Y: at.Y, Button: tea.MouseWheelDown},
		tea.MouseMotionMsg{X: at.X, Y: at.Y},
	} {
		m.Update(msg)
	}
	m.render()
}
