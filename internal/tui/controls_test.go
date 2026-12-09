package tui

import (
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/google/go-cmp/cmp"

	"github.com/chancez/gr/internal/gittest"
	"github.com/chancez/gr/internal/review"
	"github.com/chancez/gr/internal/store"
	"github.com/chancez/gr/internal/tui/look"
)

// onScreen is a control on the screen: its zone id, where it is, what it runs, and whether it runs
// in the mode open now.
type onScreen struct {
	id    string
	zone  look.Zone
	title string
	live  bool
}

// onScreen are the controls on the screen drawn at where, in reading order: "box", "row" for every
// row's, or "row12:" for one row's.
func (e *tuiEnv) onScreen(where string) []onScreen {
	e.m.render()
	var out []onScreen
	for id, zones := range e.m.zones {
		c, ok := e.m.drawnControls[id]
		if !ok || !strings.HasPrefix(id, controlZone+where) {
			continue
		}
		out = append(out, onScreen{id: id, zone: zones[0], title: c.run.Title, live: c.mode == e.m.mode})
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i].zone, out[j].zone
		return a.Y < b.Y || a.Y == b.Y && a.X < b.X
	})
	return out
}

// shownControls are the titles of the controls on the screen drawn at where that a click runs now,
// in reading order.
func (e *tuiEnv) shownControls(where string) []string {
	var out []string
	for _, c := range e.onScreen(where) {
		if c.live {
			out = append(out, c.title)
		}
	}
	return out
}

// click clicks, pressing and letting go, the first control on the screen drawn at where whose action is titled title, whether
// or not it runs now.
func (e *tuiEnv) click(where, title string) {
	e.t.Helper()
	for _, c := range e.onScreen(where) {
		if c.title == title {
			_, cmd := e.m.Update(tea.MouseClickMsg{X: c.zone.X, Y: c.zone.Y, Button: tea.MouseLeft})
			e.drain(cmd)
			_, cmd = e.m.Update(tea.MouseReleaseMsg{X: c.zone.X, Y: c.zone.Y, Button: tea.MouseLeft})
			e.drain(cmd)
			return
		}
	}
	e.t.Fatalf("no control %q at %q among %q:\n%s", title, where, e.shownControls(where), e.screen())
}

// hoverRow moves the mouse over row i of the main pane.
func (e *tuiEnv) hoverRow(i int) {
	e.t.Helper()
	nw, _, _ := e.m.layoutSizes()
	_, cmd := e.m.Update(tea.MouseMotionMsg{X: nw + 10, Y: e.m.main.starts[i] - e.m.main.offset + e.m.mainTop()})
	e.drain(cmd)
}

// The comment box and the prompts show their actions as controls, which a click runs as their keys
// do.
func TestControls(t *testing.T) {
	e := newTUIEnv(t)
	e.openNav("say hello")
	e.cursorTo(func(r row) bool { return addedLine(r) && r.file == 1 })
	bodies := func() []string {
		t.Helper()
		threads, err := e.svc.Threads(t.Context(), e.chg, review.ThreadFilter{})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, th := range threads {
			out = append(out, th.Comments[0].Body)
		}
		return out
	}

	e.press("c")
	if got, want := e.shownControls(""), []string{"save", "comment now", "close, asking if unsaved", "open $EDITOR"}; !reflect.DeepEqual(got, want) {
		t.Errorf("comment box controls = %q, want %q", got, want)
	}
	e.typeText("first")
	// The rows behind the box keep their controls' look, and do nothing.
	e.click("row", "mark reviewed")
	if e.m.mode != modeCompose || e.m.compose.area.Value() != "first" || e.m.fileReviewed(e.m.views[e.m.current], 1) {
		t.Fatalf("a row's control behind the box left mode %d, text %q, reviewed %v", e.m.mode, e.m.compose.area.Value(),
			e.m.fileReviewed(e.m.views[e.m.current], 1))
	}
	e.click("box", "close, asking if unsaved")
	if got, want := e.shownControls(""), []string{"save", "comment now", "close, asking if unsaved", "discard it", "keep editing"}; !reflect.DeepEqual(got, want) {
		t.Errorf("unsaved comment controls = %q, want %q", got, want)
	}
	e.click("closing", "keep editing")
	if e.m.mode != modeCompose || e.m.compose.closing {
		t.Fatalf("keep editing left mode %d, closing %v", e.m.mode, e.m.compose.closing)
	}
	e.press("esc")
	e.click("closing", "discard it")
	if e.m.mode != modeNormal || len(bodies()) != 0 {
		t.Fatalf("discarding left mode %d, threads %q", e.m.mode, bodies())
	}

	e.press("c")
	e.typeText("second")
	e.click("box", "save")
	if got, want := bodies(), []string{"second"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("saving gave threads %q, want %q", got, want)
	}

	e.press("S")
	if got, want := e.shownControls(""), []string{"approve", "request changes", "comment", "cancel"}; !reflect.DeepEqual(got, want) {
		t.Errorf("verdict controls = %q, want %q", got, want)
	}
	e.click("verdict", "cancel")
	if e.m.mode != modeNormal {
		t.Fatalf("cancel left mode %d", e.m.mode)
	}

	e.press("D")
	if got, want := e.shownControls(""), []string{"yes", "no"}; !reflect.DeepEqual(got, want) {
		t.Errorf("confirm controls = %q, want %q", got, want)
	}
	e.click("confirm", "no")
	if e.m.mode != modeNormal || len(bodies()) != 1 {
		t.Fatalf("no left mode %d, threads %q", e.m.mode, bodies())
	}
	e.press("D")
	e.click("confirm", "yes")
	if e.m.mode != modeNormal || len(bodies()) != 0 {
		t.Fatalf("yes left mode %d, threads %q", e.m.mode, bodies())
	}
	if !strings.Contains(e.m.status, "discarded") {
		t.Errorf("status %q, want the draft discarded", e.m.status)
	}
}

// A file header's Viewed box, a fold's Expand all, the + on the cursor's line, and the hints run
// what their keys do.
func TestRowControls(t *testing.T) {
	e := newTUIEnv(t)
	lines := gittest.Numbered(30)
	e.repo.Write("long.txt", gittest.Lines(lines...))
	e.repo.Commit("add long file")
	lines[1], lines[27] = "changed 2", "changed 28"
	e.repo.Write("long.txt", gittest.Lines(lines...))
	e.repo.Commit("edit both ends")
	e.drain(e.m.loadCmd())
	e.openNav("edit both ends")
	e.pressRun("l")
	gaps := func() int {
		n := 0
		for _, r := range e.m.main.rows {
			if r.kind == rowGap {
				n++
			}
		}
		return n
	}

	// The fold between the hunks hides 19 lines, a step or less, so it opens all at once.
	before := gaps()
	e.click("row", "expand all")
	if got := gaps(); got != before-1 {
		t.Errorf("expanding a fold left %d of %d", got, before)
	}

	e.cursorTo(func(r row) bool { return addedLine(r) && r.file == 1 })
	if got, want := e.shownControls("row"), []string{"mark reviewed", "fold", "mark reviewed"}; !reflect.DeepEqual(got, want) {
		t.Errorf("row controls with the cursor on a line = %q, want %q: the + shows on hover", got, want)
	}
	e.hoverRow(e.m.main.cursor - 1)
	e.hoverRow(e.m.main.cursor)
	if got, want := e.shownControls("row"), []string{"mark reviewed", "fold", "mark reviewed", "comment"}; !reflect.DeepEqual(got, want) {
		t.Errorf("row controls with the mouse over a line = %q, want %q", got, want)
	}
	e.click("row", "comment")
	if e.m.mode != modeCompose || e.m.compose.title != "Comment on long.txt:2 in commit "+shortSHA(e.m.views[e.m.current].commit.SHA) {
		t.Fatalf("the + opened mode %d, %q", e.m.mode, e.m.compose.title)
	}
	e.press("esc")

	e.click("row", "mark reviewed")
	if r := e.m.main.rows[e.m.main.cursor]; r.kind != rowFile || !r.reviewed {
		t.Errorf("after the Viewed box, the cursor is on %+v, want the reviewed file", r)
	}

	e.click("hints", "help")
	if e.m.mode != modeHelp {
		t.Errorf("the help hint left mode %d", e.m.mode)
	}
}

// The + takes the margin of the message's line under the mouse too.
func TestCommentOnTheMessageFromItsMargin(t *testing.T) {
	e := newTUIEnv(t)
	e.openNav("say hello")
	e.pressRun("l")
	e.cursorTo(func(r row) bool { return r.kind == rowLine && isMessage(e.m.views[e.m.current].files[r.file]) })
	e.hoverRow(e.m.main.cursor)
	e.click("row", "comment")
	if want := "Comment on " + review.CommitMsgPath + ":1 in commit " + shortSHA(e.m.views[e.m.current].commit.SHA); e.m.mode != modeCompose || e.m.compose.title != want {
		t.Errorf("the + opened mode %d, %q, want %q", e.m.mode, e.m.compose.title, want)
	}
}

// An open thread folds from the chevron heading its box, and unfolds from the one heading its line.
func TestOpenThreadFoldsFromItsChevron(t *testing.T) {
	e := goldenEnv(t)
	e.openNav("Overview")
	e.pressRun("l")
	onThread := func(r row) bool { return r.kind == rowThread && r.thread.Seq == 1 }
	e.cursorTo(onThread)
	at := "row" + strconv.Itoa(e.m.main.cursor) + ":"
	e.click(at, "expand")
	e.cursorTo(onThread)
	if r := e.m.main.rows[e.m.main.cursor]; !r.collapsed {
		t.Fatalf("after its chevron, thread #1 is open:\n%s", e.screen())
	}
	e.click("row"+strconv.Itoa(e.m.main.cursor)+":", "expand")
	e.cursorTo(onThread)
	if r := e.m.main.rows[e.m.main.cursor]; r.collapsed {
		t.Errorf("after its chevron again, thread #1 is folded:\n%s", e.screen())
	}
}

// A thread's buttons, a review's Delete, a commit's Viewed box, Prev and Next, and the overview's
// filter run what their keys do.
func TestThreadAndTitleControls(t *testing.T) {
	e := goldenEnv(t)
	e.openNav("Overview")
	e.pressRun("l")
	e.cursorTo(func(r row) bool { return r.kind == rowThread && r.thread.Seq == 2 })
	at := "row" + strconv.Itoa(e.m.main.cursor) + ":"
	if got, want := e.shownControls(at), []string{"expand", "open in diff", "reply", "resolve", "addressed", "edit", "delete"}; !reflect.DeepEqual(got, want) {
		t.Errorf("an addressed thread's controls = %q, want %q", got, want)
	}
	e.click(at, "resolve")
	if r := e.m.main.rows[e.m.main.cursor]; r.kind != rowThread || r.thread.Seq != 2 || r.thread.State != store.ThreadResolved {
		t.Errorf("after Resolve, the cursor is on %+v, want thread #2 resolved", r)
	}

	e.cursorTo(func(r row) bool { return r.kind == rowReview })
	e.click("row"+strconv.Itoa(e.m.main.cursor)+":", "delete")
	if e.m.mode != modeConfirm {
		t.Errorf("a review's Delete left mode %d, want it to ask", e.m.mode)
	}
	e.press("n")

	e.click("title", "filter")
	if e.m.filter != filterUnresolved {
		t.Errorf("the filter shows %s, want unresolved", e.m.filter)
	}

	e.press("h")
	e.openNav("say hello")
	e.pressRun("l")
	if got, want := e.shownControls("title"), []string{"next commit", "next file"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the first commit's title controls = %q, want %q: Prev and Prev file greyed", got, want)
	}
	e.click("row", "mark reviewed")
	if !e.m.viewReviewed(e.m.views[e.m.current]) {
		t.Error("the commit's Viewed box did not mark it reviewed")
	}
	e.click("title", "next commit")
	if got, want := e.shownControls("title"), []string{"previous commit", "next file"}; !reflect.DeepEqual(got, want) || e.m.views[e.m.current].commit.Subject() != "Add a greeting helper" {
		t.Errorf("after Next, commit %q has title controls %q, want the last with %q", e.m.views[e.m.current].commit.Subject(), got, want)
	}
}

// Dragging from the + selects the lines it passes, and letting go comments on them, as on GitHub.
// Moving off the lines leaves the selection where it was.
func TestDragTheCommentPlus(t *testing.T) {
	e := goldenEnv(t)
	e.openNav("Add a greeting helper")
	e.pressRun("l")
	e.cursorTo(func(r row) bool { return addedLine(r) && r.line.NewLine == 2 })
	start := e.m.main.cursor
	e.hoverRow(start)
	var plus look.Zone
	for _, c := range e.onScreen("row" + strconv.Itoa(start) + ":") {
		if c.title == "comment" {
			plus = c.zone
		}
	}
	if plus.W == 0 {
		t.Fatalf("no + on the line under the mouse:\n%s", e.screen())
	}
	y := func(i int) int { return e.m.main.starts[i] - e.m.main.offset + e.m.mainTop() }
	e.m.Update(tea.MouseClickMsg{X: plus.X, Y: plus.Y, Button: tea.MouseLeft})
	e.m.Update(tea.MouseMotionMsg{X: plus.X, Y: y(start + 2), Button: tea.MouseLeft})
	// Below the last line, the selection stays where it was.
	e.m.Update(tea.MouseMotionMsg{X: plus.X, Y: e.m.main.height, Button: tea.MouseLeft})
	_, cmd := e.m.Update(tea.MouseReleaseMsg{X: plus.X, Y: e.m.main.height, Button: tea.MouseLeft})
	e.drain(cmd)
	want := "Comment on util.go:2-4 in commit " + shortSHA(e.m.views[e.m.current].commit.SHA)
	if e.m.mode != modeCompose || e.m.compose.title != want {
		t.Errorf("dragging the + opened mode %d, %q, want %q", e.m.mode, e.m.compose.title, want)
	}
}

// Closing the comment box a + drag opened lets its lines go, so a click after selects nothing.
func TestClosingTheCommentPlusBoxDropsItsLines(t *testing.T) {
	e := goldenEnv(t)
	e.openNav("Add a greeting helper")
	e.pressRun("l")
	e.cursorTo(func(r row) bool { return addedLine(r) && r.line.NewLine == 2 })
	start := e.m.main.cursor
	e.hoverRow(start)
	var plus look.Zone
	for _, c := range e.onScreen("row" + strconv.Itoa(start) + ":") {
		if c.title == "comment" {
			plus = c.zone
		}
	}
	if plus.W == 0 {
		t.Fatalf("no + on the line under the mouse:\n%s", e.screen())
	}
	y := func(i int) int { return e.m.main.starts[i] - e.m.main.offset + e.m.mainTop() }
	e.m.Update(tea.MouseClickMsg{X: plus.X, Y: plus.Y, Button: tea.MouseLeft})
	e.m.Update(tea.MouseMotionMsg{X: plus.X, Y: y(start + 2), Button: tea.MouseLeft})
	_, cmd := e.m.Update(tea.MouseReleaseMsg{X: plus.X, Y: y(start + 2), Button: tea.MouseLeft})
	e.drain(cmd)
	e.press("esc")
	e.m.Update(tea.MouseClickMsg{X: plus.X + 20, Y: y(start + 4), Button: tea.MouseLeft})
	e.m.Update(tea.MouseReleaseMsg{X: plus.X + 20, Y: y(start + 4), Button: tea.MouseLeft})
	type state struct {
		Mode   mode
		Anchor int
		Cursor int
	}
	got := state{Mode: e.m.mode, Anchor: e.m.main.anchor, Cursor: e.m.main.cursor}
	want := state{Mode: modeNormal, Anchor: -1, Cursor: start + 4}
	if got != want {
		t.Errorf("after closing the box and clicking a line, state = %+v, want %+v", got, want)
	}
}

// Lighting quiet controls, as the mouse reaches them, shows their keys in room kept for them, so
// nothing moves under the mouse.
func TestLitControlsStayPut(t *testing.T) {
	e := goldenEnv(t)
	e.openNav("Overview")
	at := ""
	for i, r := range e.m.main.rows {
		if r.kind == rowThread && r.thread.Seq == 1 {
			at = "row" + strconv.Itoa(i) + ":"
		}
	}
	zones := func() map[string]look.Zone {
		out := map[string]look.Zone{}
		for _, c := range e.onScreen(at) {
			out[c.title] = c.zone
		}
		return out
	}
	quiet := zones()
	for i, r := range e.m.main.rows {
		if r.kind == rowThread && r.thread.Seq == 1 {
			e.hoverRow(i)
		}
	}
	lit := zones()
	if len(quiet) == 0 || !reflect.DeepEqual(lit, quiet) {
		t.Errorf("thread #1's controls lit at %+v, quiet at %+v; want them in the same place", lit, quiet)
	}
}

// The title bar's Next file and Prev file go where ] and [ do, and are greyed where there is no
// file that way.
func TestFileSteps(t *testing.T) {
	e := goldenEnv(t)
	e.openNav("All changes")
	e.pressRun("l")
	if got, want := e.shownControls("title"), []string{"next file"}; !reflect.DeepEqual(got, want) {
		t.Errorf("on the first file, title controls = %q, want %q", got, want)
	}
	e.click("title", "next file")
	if r := e.m.main.rows[e.m.main.cursor]; r.kind != rowFile || r.file != 1 {
		t.Errorf("Next file went to %+v, want the second file's header", r)
	}
	if got, want := e.shownControls("title"), []string{"previous file"}; !reflect.DeepEqual(got, want) {
		t.Errorf("on the last file, title controls = %q, want %q", got, want)
	}
}

// A folded thread, as a resolved one in the overview, opens from its chevron.
func TestThreadChevronOpensIt(t *testing.T) {
	e := goldenEnv(t)
	e.openNav("Overview")
	at := -1
	for i, r := range e.m.main.rows {
		if r.kind == rowThread && r.thread.State == store.ThreadResolved && r.collapsed {
			at = i
		}
	}
	if at < 0 {
		t.Fatal("no folded resolved thread in the overview")
	}
	id := e.m.main.rows[at].thread.ID
	e.click("row"+strconv.Itoa(at)+":", actToggleThread.Title)
	for _, r := range e.m.main.rows {
		if r.kind == rowThread && r.thread.ID == id && r.collapsed {
			t.Errorf("clicking the chevron left thread %s folded", r.thread.Label())
		}
	}
}

// A click on another thread's chevron leaves the cursor where it is, on the same screen line, as
// enter on the thread itself does.
func TestChevronKeepsTheScreenStill(t *testing.T) {
	e := goldenEnv(t)
	e.openNav("Overview")
	e.pressRun("l")
	e.cursorTo(func(r row) bool { return r.kind == rowThread && r.thread.Seq == 1 })
	at, y := e.m.main.cursor, e.m.main.cursorY()
	folded := -1
	for i, r := range e.m.main.rows {
		if r.kind == rowThread && r.thread.Seq == 3 {
			folded = i
		}
	}
	e.click("row"+strconv.Itoa(folded)+":", actToggleThread.Title)
	if e.m.main.cursor != at || e.m.main.cursorY() != y {
		t.Errorf("after another thread's chevron, the cursor is on row %d at line %d; want row %d at line %d",
			e.m.main.cursor, e.m.main.cursorY(), at, y)
	}
	if r := e.m.main.rows[folded]; r.collapsed {
		t.Error("the clicked thread is still folded")
	}
}

// A chevron folds from what it heads too, a file's name or a thread's number, not only from its one
// cell.
func TestChevronsHeadTheirLabels(t *testing.T) {
	e := goldenEnv(t)
	e.openNav("All changes")
	e.pressRun("l")
	header := -1
	for i, r := range e.m.main.rows {
		if r.kind == rowFile && r.file == 1 {
			header = i
		}
	}
	end := func(where, title string) look.Zone {
		t.Helper()
		for _, c := range e.onScreen(where) {
			if c.title == title {
				// A control's spans are marked one by one: it covers them all.
				z := c.zone
				for _, p := range e.m.zones[c.id] {
					if p.Y == z.Y {
						z.W = max(z.W, p.X+p.W-z.X)
					}
				}
				return z
			}
		}
		t.Fatalf("no %q control at %s:\n%s", title, where, e.screen())
		return look.Zone{}
	}
	z := end("row"+strconv.Itoa(header)+":", actFoldFile.Title)
	if z.W < len(" A util.go") {
		t.Errorf("the file's chevron covers %d cells, want its name too", z.W)
	}
	before := e.m.main.rows[header].collapsed
	e.m.Update(tea.MouseClickMsg{X: z.X + z.W - 1, Y: z.Y, Button: tea.MouseLeft})
	e.m.Update(tea.MouseReleaseMsg{X: z.X + z.W - 1, Y: z.Y, Button: tea.MouseLeft})
	for _, r := range e.m.main.rows {
		if r.kind == rowFile && r.file == 1 && r.collapsed == before {
			t.Error("a click on the file's name did not fold it")
		}
	}

	e.press("h")
	e.openNav("Overview")
	thread := -1
	for i, r := range e.m.main.rows {
		if r.kind == rowThread && r.thread.Seq == 3 {
			thread = i
		}
	}
	z = end("row"+strconv.Itoa(thread)+":", actToggleThread.Title)
	e.m.Update(tea.MouseClickMsg{X: z.X + z.W - 1, Y: z.Y, Button: tea.MouseLeft})
	e.m.Update(tea.MouseReleaseMsg{X: z.X + z.W - 1, Y: z.Y, Button: tea.MouseLeft})
	for _, r := range e.m.main.rows {
		if r.kind == rowThread && r.thread.Seq == 3 && r.collapsed {
			t.Error("a click on the thread's number did not open it")
		}
	}
}

// A review's summary folds from the chevron heading the review's name, or the name itself.
func TestReviewChevron(t *testing.T) {
	e := goldenEnv(t)
	e.openNav("Overview")
	at := -1
	for i, r := range e.m.main.rows {
		if r.kind == rowReview && r.thread != nil {
			at = i
		}
	}
	if at < 0 {
		t.Fatal("no review with a summary in the overview")
	}
	before := e.m.main.rows[at].collapsed
	var name look.Zone
	for _, c := range e.onScreen("row" + strconv.Itoa(at) + ":") {
		if c.title == actToggleReview.Title {
			for _, p := range e.m.zones[c.id] {
				name = p
			}
		}
	}
	if name.W == 0 {
		t.Fatalf("no chevron on the review:\n%s", e.screen())
	}
	e.m.Update(tea.MouseClickMsg{X: name.X + name.W - 1, Y: name.Y, Button: tea.MouseLeft})
	e.m.Update(tea.MouseReleaseMsg{X: name.X + name.W - 1, Y: name.Y, Button: tea.MouseLeft})
	for _, r := range e.m.main.rows {
		if r.kind == rowReview && r.thread != nil && r.collapsed == before {
			t.Errorf("a click on the review's name left its summary folded %v", before)
		}
	}
}

func TestSummaryButtons(t *testing.T) {
	e := goldenEnv(t)
	e.openNav("Overview")
	summary := func() (int, review.ThreadView) {
		for i, r := range e.m.main.rows {
			if r.kind == rowReview && r.thread != nil {
				return i, *r.thread
			}
		}
		t.Fatal("no review with a summary in the overview")
		return 0, review.ThreadView{}
	}
	at, th := summary()
	where := "row" + strconv.Itoa(at) + ":"
	// The bar's chevron and Delete, then the summary's buttons on the line under it.
	want := []string{actToggleReview.Title, actDeleteReview.Title, actReplyToThread.Title, actResolveThread.Title,
		actAddressThread.Title}
	if diff := cmp.Diff(want, e.shownControls(where)); diff != "" {
		t.Errorf("an open summary's controls (-want +got):\n%s", diff)
	}

	// Resolving it from its button resolves the summary's thread, which then reopens.
	e.click(where, actResolveThread.Title)
	at, got := summary()
	if got.ID != th.ID || got.State != store.ThreadResolved {
		t.Fatalf("summary after resolve = %s %s, want %s resolved", got.ID, got.State, th.ID)
	}
	// Resolving folds it, which hides its buttons, as a thread's.
	if !e.m.main.rows[at].collapsed {
		t.Fatal("a resolved summary is open")
	}
	e.press("enter")
	want = []string{actToggleReview.Title, actDeleteReview.Title, actReplyToThread.Title, actResolveThread.Title}
	if diff := cmp.Diff(want, e.shownControls("row"+strconv.Itoa(at)+":")); diff != "" {
		t.Errorf("a resolved summary's controls (-want +got):\n%s", diff)
	}
}

func TestOverviewThreadOpenButtons(t *testing.T) {
	e := goldenEnv(t)
	threadRow := func(scope store.Scope) (int, review.ThreadView) {
		e.openNav("Overview")
		for i, r := range e.m.main.rows {
			if r.kind == rowThread && !r.collapsed && r.thread.Location.Scope == scope {
				return i, *r.thread
			}
		}
		t.Fatalf("no open %s thread in the overview", scope)
		return 0, review.ThreadView{}
	}
	// opened is what the view and the cursor are on after a click on title.
	type opened struct {
		Kind   viewKind
		Thread string
	}
	click := func(i int, title string) opened {
		e.click("row"+strconv.Itoa(i)+":", title)
		cur := e.m.main.rows[e.m.main.cursor]
		got := opened{Kind: e.m.views[e.m.current].kind}
		if cur.kind == rowThread {
			got.Thread = cur.thread.ID
		}
		return got
	}

	i, th := threadRow(store.ScopeCommit)
	// The header's chevron and its open buttons, then the box's.
	want := []string{actToggleThread.Title, actOpenThreadInDiff.Title, actOpenThreadInCommit.Title,
		actReplyToThread.Title, actResolveThread.Title, actAddressThread.Title, actEditComment.Title,
		actDeleteComment.Title}
	if diff := cmp.Diff(want, e.shownControls("row"+strconv.Itoa(i)+":")); diff != "" {
		t.Errorf("a commit's thread's header (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(opened{Kind: viewDiff, Thread: th.ID}, click(i, actOpenThreadInDiff.Title)); diff != "" {
		t.Errorf("open in diff (-want +got):\n%s", diff)
	}
	i, th = threadRow(store.ScopeCommit)
	if diff := cmp.Diff(opened{Kind: viewCommit, Thread: th.ID}, click(i, actOpenThreadInCommit.Title)); diff != "" {
		t.Errorf("open in commit (-want +got):\n%s", diff)
	}

	// A thread on the whole diff has no commit to open.
	// It is addressed, so its addressed button reopens it.
	i, _ = threadRow(store.ScopeDiff)
	want = []string{actToggleThread.Title, actOpenThreadInDiff.Title, actReplyToThread.Title, actResolveThread.Title,
		actAddressThread.Title, actEditComment.Title, actDeleteComment.Title}
	if diff := cmp.Diff(want, e.shownControls("row"+strconv.Itoa(i)+":")); diff != "" {
		t.Errorf("a whole diff's thread's header (-want +got):\n%s", diff)
	}
}

// An agent's addressed thread is not done until the reviewer says so: a reply reopens it, and a
// opens it again too.
func TestReopenAddressed(t *testing.T) {
	e := newTUIEnv(t)
	ctx := t.Context()
	th, err := e.svc.StartThread(ctx, e.chg, review.NewThread{Scope: store.ScopeChange, Body: "fix it"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Submit(ctx, e.chg, store.VerdictRequestChanges, ""); err != nil {
		t.Fatal(err)
	}
	agent, err := review.Open(ctx, e.store, e.svc.Git(), store.Author{Name: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	address := func() {
		t.Helper()
		if err := agent.SetThreadState(ctx, th.ID, store.ThreadAddressed); err != nil {
			t.Fatal(err)
		}
		e.drain(e.m.loadCmd())
		e.openNav("Overview")
		e.cursorTo(func(r row) bool { return r.kind == rowThread && r.thread.ID == th.ID })
	}
	state := func() store.ThreadState {
		got, err := e.svc.Store().GetThread(ctx, th.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got.State
	}
	type after struct {
		State  store.ThreadState
		Status string
	}
	var got []after

	address()
	e.press("r")
	e.typeText("not fixed")
	e.pressRun("ctrl+s")
	got = append(got, after{State: state(), Status: e.m.status})

	address()
	e.pressRun("a")
	got = append(got, after{State: state(), Status: e.m.status})

	want := []after{
		{State: store.ThreadOpen, Status: "replied; thread #1 is open again"},
		{State: store.ThreadOpen, Status: "thread #1 open"},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("reply, then a (-want +got):\n%s", diff)
	}
}

// Dragging over a diff's code selects its text, the code alone, across lines: letting go copies it
// and selects its lines, for c to comment on them. A click without a drag selects nothing.
func TestSelectTextInADiff(t *testing.T) {
	e := newTUIEnv(t)
	e.openNav("say hello")
	e.pressRun("l")
	// at is where on screen s starts.
	at := func(s string) (int, int) {
		t.Helper()
		for y, l := range strings.Split(e.m.render(), "\n") {
			if i := strings.Index(ansi.Strip(l), s); i >= 0 {
				return ansi.StringWidth(ansi.Strip(l)[:i]), y
			}
		}
		t.Fatalf("%q not on screen:\n%s", s, e.screen())
		return 0, 0
	}
	type copied struct {
		Clipboard string
		Status    string
		Lines     [2]int
	}
	drag := func(fromX, fromY, toX, toY int) copied {
		t.Helper()
		e.m.Update(tea.MouseClickMsg{X: fromX, Y: fromY, Button: tea.MouseLeft})
		e.m.Update(tea.MouseMotionMsg{X: toX, Y: toY, Button: tea.MouseLeft})
		_, cmd := e.m.Update(tea.MouseReleaseMsg{X: toX, Y: toY, Button: tea.MouseLeft})
		got := copied{Status: e.m.status, Lines: [2]int{e.m.main.anchor, e.m.main.cursor}}
		if cmd != nil {
			got.Clipboard = fmt.Sprint(cmd())
		}
		return got
	}
	row := func(text string) int {
		for i, r := range e.m.main.rows {
			if r.kind == rowLine && r.line != nil && r.line.Text == text {
				return i
			}
		}
		t.Fatalf("no row %q", text)
		return 0
	}

	// Within a line: from println's p to the end of the line, past its text.
	px, py := at(`println("hello")`)
	hello := row("\tprintln(\"hello\")")
	got := []copied{drag(px, py, px+40, py)}
	// Across lines, from main's m on the line above, to println's n on the added line.
	mx, my := at("main() {")
	got = append(got, drag(mx, my, px+6, py))
	// A click, no drag.
	got = append(got, drag(px, py, px, py))
	want := []copied{
		{Clipboard: `println("hello")`, Status: "copied 1 line; c comments on them", Lines: [2]int{hello, hello}},
		{Clipboard: "main() {\n\tprintln(\"hi\")\n\tprintl", Status: "copied 3 lines; c comments on them",
			Lines: [2]int{row("func main() {"), hello}},
		{Status: "copied 3 lines; c comments on them", Lines: [2]int{-1, hello}},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("drags (-want +got):\n%s", diff)
	}
}

// What a drag selects is drawn selected, c comments on its lines, and in a split diff it stays on
// the side it began on.
func TestSelectedTextIsShownAndCommentedOn(t *testing.T) {
	e := newTUIEnv(t)
	e.openNav("say hello")
	e.pressRun("l")
	line := func(y int) string { return strings.Split(e.m.render(), "\n")[y] }
	at := func(s string) (int, int) {
		t.Helper()
		for y, l := range strings.Split(e.m.render(), "\n") {
			if i := strings.LastIndex(ansi.Strip(l), s); i >= 0 {
				return ansi.StringWidth(ansi.Strip(l)[:i]), y
			}
		}
		t.Fatalf("%q not on screen:\n%s", s, e.screen())
		return 0, 0
	}
	drag := func(fromX, fromY, toX, toY int) string {
		e.m.Update(tea.MouseClickMsg{X: fromX, Y: fromY, Button: tea.MouseLeft})
		e.m.Update(tea.MouseMotionMsg{X: toX, Y: toY, Button: tea.MouseLeft})
		_, cmd := e.m.Update(tea.MouseReleaseMsg{X: toX, Y: toY, Button: tea.MouseLeft})
		if cmd == nil {
			return ""
		}
		return fmt.Sprint(cmd())
	}

	x, y := at(`println("hello")`)
	before := line(y)
	drag(x, y, x+7, y)
	if line(y) == before {
		t.Error("the selection is not drawn")
	}
	if ansi.Strip(line(y)) != ansi.Strip(before) {
		t.Errorf("the selection changed the text drawn: %q, was %q", ansi.Strip(line(y)), ansi.Strip(before))
	}
	e.press("c")
	if want := "Comment on main.go:4 in commit"; !strings.Contains(e.screen(), want) {
		t.Errorf("c after a drag does not comment on its line:\n%s", e.screen())
	}
	e.press("esc")

	// Split: a drag from the new side onto the old side's stops at the start of the new side's
	// code, its indent.
	e.press("s")
	nx, ny := at(`println("hello")`)
	if got := drag(nx, ny, nx-40, ny); got != "\t" {
		t.Errorf("a drag onto the old side copied %q, want the new side's indent, a tab", got)
	}
	if got, want := drag(nx, ny, nx+7, ny), "println"; got != want {
		t.Errorf("a drag on the new side copied %q, want %q", got, want)
	}
}

// Text selected with the mouse stays as the view scrolls, out of view and back, and goes, with
// its lines, once the cursor moves by key.
func TestSelectedTextScrollsAndGoes(t *testing.T) {
	e := goldenEnv(t)
	e.m.Update(tea.WindowSizeMsg{Width: 120, Height: 11})
	e.openNav("say hello")
	e.pressRun("l")
	// Down to the first code drawn with a few cells to it, not the message's, whose subject is
	// pinned.
	x, y := -1, -1
	code := func(pos textPos) bool {
		r := e.m.main.rows[pos.row]
		return !pos.inComment() && r.file >= 0 && !isMessage(e.m.views[e.m.current].files[r.file])
	}
	for scrolled := 0; y < 0 && scrolled < 30; scrolled++ {
		e.m.render()
		for id, zs := range e.m.zones {
			if pos, ok := parseTextZone(id); ok && code(pos) && zs[0].W > 4 && (y < 0 || zs[0].Y < y) {
				x, y = zs[0].X, zs[0].Y
			}
		}
		if y < 0 {
			e.m.Update(tea.MouseWheelMsg{X: 40, Y: 5, Button: tea.MouseWheelDown})
		}
	}
	e.m.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	e.m.Update(tea.MouseMotionMsg{X: x + 4, Y: y, Button: tea.MouseLeft})
	e.m.Update(tea.MouseReleaseMsg{X: x + 4, Y: y, Button: tea.MouseLeft})
	if e.m.text == nil {
		t.Fatalf("the drag at %d, %d selected nothing:\n%s", x, y, e.screen())
	}
	row := e.m.text.anchor.row
	// painted reports whether the selected row is on screen and drawn selected: other than it is
	// drawn with nothing selected.
	painted := func() bool {
		selected := e.m.render()
		zs, ok := e.m.zones[codeZone(textRow(row), e.m.text.anchor.side)]
		if !ok {
			return false
		}
		selected = strings.Split(selected, "\n")[zs[0].Y]
		text := e.m.text
		e.m.text = nil
		plain := strings.Split(e.m.render(), "\n")[zs[0].Y]
		e.m.text = text
		return selected != plain
	}
	type seen struct {
		Selected bool
		Lines    bool
	}
	see := func() seen { return seen{Selected: e.m.textActive() && painted(), Lines: e.m.main.anchor >= 0} }
	got := []seen{see()}
	// Up, so the selected line goes out of view below, then back down to it.
	for range 10 {
		e.m.Update(tea.MouseWheelMsg{X: x, Y: y, Button: tea.MouseWheelUp})
	}
	got = append(got, seen{Selected: e.m.textActive(), Lines: e.m.main.anchor >= 0})
	if painted() {
		t.Error("scrolled up, the selected line is still on screen; the test does not scroll it away")
	}
	// Down until it is back in view: the scroll up stopped at the top.
	for range 30 {
		e.m.render()
		if _, ok := e.m.zones[codeZone(textRow(row), e.m.text.anchor.side)]; ok {
			break
		}
		e.m.Update(tea.MouseWheelMsg{X: x, Y: y, Button: tea.MouseWheelDown})
	}
	got = append(got, see())
	e.press("j")
	got = append(got, seen{Selected: e.m.textActive(), Lines: e.m.main.anchor >= 0})
	want := []seen{{true, true}, {true, true}, {true, true}, {false, false}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("selected, scrolled away, back, then j (-want +got):\n%s", diff)
	}
}

// The + on a line of text selected with the mouse comments on all the lines the text is on, not
// only the + line's; off the selection, it comments on its own line.
func TestCommentOnSelectedText(t *testing.T) {
	titles := func(onSelection bool) string {
		e := newTUIEnv(t)
		e.openNav("say hello")
		e.pressRun("l")
		var x, y int
		for i, l := range strings.Split(e.m.render(), "\n") {
			if j := strings.Index(ansi.Strip(l), "main() {"); j >= 0 {
				x, y = ansi.StringWidth(ansi.Strip(l)[:j]), i
			}
		}
		// From main on func's line to the end of the added line, two lines down.
		e.m.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
		e.m.Update(tea.MouseMotionMsg{X: x + 30, Y: y + 2, Button: tea.MouseLeft})
		e.m.Update(tea.MouseReleaseMsg{X: x + 30, Y: y + 2, Button: tea.MouseLeft})
		i := e.m.text.head.row
		if !onSelection {
			i = e.m.text.anchor.row - 1
		}
		e.hoverRow(i)
		e.click("row"+strconv.Itoa(i)+":", actCommentOnLine.Title)
		if e.m.mode != modeCompose {
			t.Fatalf("the + opened no comment box:\n%s", e.screen())
		}
		return e.m.compose.title
	}
	got := []string{titles(true), titles(false)}
	for i := range got {
		got[i], _, _ = strings.Cut(got[i], " in commit")
	}
	want := []string{"Comment on main.go:3-4", "Comment on main.go:2"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("+ on a selected line, then off the selection (-want +got):\n%s", diff)
	}
}

// A right click on text selected within a line offers to search for it, and one selected across
// lines does not.
func TestSearchForSelectedText(t *testing.T) {
	e := newTUIEnv(t)
	e.openNav("say hello")
	e.pressRun("l")
	var x, y int
	for i, l := range strings.Split(e.m.render(), "\n") {
		if j := strings.Index(ansi.Strip(l), `println("hello")`); j >= 0 {
			x, y = ansi.StringWidth(ansi.Strip(l)[:j]), i
		}
	}
	drag := func(toX, toY int) {
		e.m.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
		e.m.Update(tea.MouseMotionMsg{X: toX, Y: toY, Button: tea.MouseLeft})
		e.m.Update(tea.MouseReleaseMsg{X: toX, Y: toY, Button: tea.MouseLeft})
	}
	offered := func() bool {
		e.m.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseRight})
		for _, it := range e.m.picker.items {
			if it.value == actSearchText.Title {
				return true
			}
		}
		return false
	}
	// From println back up a line.
	drag(x+3, y-1)
	acrossLines := offered()
	e.press("esc")
	drag(x+7, y)
	withinLine := offered()
	e.typeText("search for")
	e.press("enter")
	type result struct {
		AcrossLines bool
		WithinLine  bool
		Search      string
		Cursor      string
		Status      string
		Selected    bool
	}
	got := result{
		AcrossLines: acrossLines,
		WithinLine:  withinLine,
		Search:      e.m.search,
		Cursor:      e.m.main.rows[e.m.main.cursor].line.Text,
		Status:      e.m.status,
		Selected:    e.m.text != nil || e.m.main.anchor >= 0,
	}
	want := result{
		WithinLine: true,
		Search:     "println",
		Cursor:     "\tprintln(\"hi\")",
		Status:     "search wrapped",
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("search for the selection (-want +got):\n%s", diff)
	}
}

// A fold opens a step at a time from either side, the hunk headers widening over what it shows,
// all at once from its menu, which joins the hunks under one header, and folds back again, from its
// Collapse, or zc on a line it showed.
func TestFoldsOpenByParts(t *testing.T) {
	e := newTUIEnv(t)
	lines := gittest.Numbered(100)
	e.repo.Write("long.txt", gittest.Lines(lines...))
	e.repo.Commit("add long file")
	lines[4], lines[89] = "changed 5", "changed 90"
	e.repo.Write("long.txt", gittest.Lines(lines...))
	e.repo.Commit("edit far apart")
	e.drain(e.m.loadCmd())
	e.openNav("edit far apart")
	e.pressRun("l")

	// seen is the file's folds and hunk headers in order, and how many lines show.
	seen := func() []string {
		var out []string
		shown := 0
		for _, r := range e.m.main.rows {
			if r.file < 0 || e.m.views[e.m.current].files[r.file].Path() != "long.txt" {
				continue
			}
			switch r.kind {
			case rowGap:
				out = append(out, gapLabel(*r.gap))
			case rowHunk:
				h := r.hunk
				if r.header != nil {
					h = r.header
				}
				out = append(out, strings.TrimSpace(e.m.r.th.TextOf(look.Hunk(*h))))
			case rowLine:
				shown++
			}
		}
		return append(out, fmt.Sprintf("%d lines", shown))
	}
	middle := func() int {
		for i, r := range e.m.main.rows {
			if r.kind == rowGap && r.gap.index == 1 {
				return i
			}
		}
		t.Fatalf("no fold between the hunks:\n%s", e.screen())
		return 0
	}
	var got [][]string
	got = append(got, seen())
	e.cursorTo(func(r row) bool { return r.kind == rowGap && r.gap.index == 1 })
	e.pressRun("enter")
	got = append(got, seen())
	// The lines it showed are the hunk below's, under its header: just after the fold.
	if i := middle(); e.m.main.rows[i+1].kind != rowHunk || e.m.main.rows[i+2].line == nil || e.m.main.rows[i+2].line.NewLine != 67 {
		t.Errorf("after the fold: %v then line %v, want the header, then line 67", e.m.main.rows[i+1].kind, e.m.main.rows[i+2].line)
	}
	e.click("row"+strconv.Itoa(middle())+":", actExpandDown.Title)
	got = append(got, seen())
	e.click("row"+strconv.Itoa(middle())+":", actCollapseGap.Title)
	got = append(got, seen())
	e.cursorTo(func(r row) bool { return r.kind == rowGap && r.gap.index == 1 })
	e.pressRun("enter")
	actExpandAll.Run(e.m, rowSubject{index: middle()})
	got = append(got, seen())
	e.cursorTo(func(r row) bool { return r.kind == rowLine && r.line != nil && r.line.NewLine == 50 })
	e.press("z", "c")
	got = append(got, seen())

	// A line before the first hunk is a fold too; each hunk has its seven lines and the deleted one.
	closed := []string{"... 1 unchanged line", "@@ -2,7 +2,7 @@ line 1", "... 78 unchanged lines",
		"@@ -87,7 +87,7 @@ line 86", "... rest of file", "16 lines"}
	want := [][]string{
		closed,
		// enter: 20 above the hunk below, which its header takes in.
		{"... 1 unchanged line", "@@ -2,7 +2,7 @@ line 1", "... 58 unchanged lines",
			"@@ -67,27 +67,27 @@ line 86", "... rest of file", "36 lines"},
		// Down 20: below the hunk above.
		{"... 1 unchanged line", "@@ -2,27 +2,27 @@ line 1", "... 38 unchanged lines",
			"@@ -67,27 +67,27 @@ line 86", "... rest of file", "56 lines"},
		closed,
		// All of it: one hunk, under one header.
		{"... 1 unchanged line", "@@ -2,92 +2,92 @@ line 1", "... rest of file", "94 lines"},
		closed,
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("closed, enter, down, collapse, all, zc (-want +got):\n%s", diff)
	}
}

// A place saved when folds only opened whole still opens them, and a line a fold showed offers to
// fold it back from its menu.
func TestOpenFoldsFromBefore(t *testing.T) {
	e := newTUIEnv(t)
	lines := gittest.Numbered(100)
	e.repo.Write("long.txt", gittest.Lines(lines...))
	e.repo.Commit("add long file")
	lines[4], lines[89] = "changed 5", "changed 90"
	e.repo.Write("long.txt", gittest.Lines(lines...))
	e.repo.Commit("edit far apart")
	e.drain(e.m.loadCmd())
	e.openNav("edit far apart")
	v := e.m.views[e.m.current]
	key := gapKey(v, "long.txt", 1)
	e.m.goTo(place{View: v.key(), OpenGaps: map[string]bool{key: true}})
	if got := e.m.openGaps[key]; got != (gapShown{All: true}) {
		t.Fatalf("a fold open in an old place = %+v, want all of it", got)
	}
	if got := e.m.placeHere(); !reflect.DeepEqual(got.Gaps, map[string]gapShown{key: {All: true}}) || got.OpenGaps != nil {
		t.Errorf("saved again: gaps %v, open gaps %v; want it in gaps only", got.Gaps, got.OpenGaps)
	}
	e.cursorTo(func(r row) bool { return r.kind == rowLine && r.line != nil && r.line.NewLine == 50 })
	tgt, _ := e.m.cursorTarget()
	if got := menuTitles(e.m, tgt); !slices.Contains(got, actCollapseGap.Title) {
		t.Errorf("menu on a line a fold showed = %q, want it to offer %q", got, actCollapseGap.Title)
	}
}

// Dragging over a comment selects its text as drawn, across its lines and no further than its
// body: letting go copies it and selects no lines. A key lets it go.
func TestSelectTextInAComment(t *testing.T) {
	e := newTUIEnv(t)
	if _, err := e.svc.StartThread(t.Context(), e.chg, review.NewThread{Scope: store.ScopeCommit,
		Commit: strings.TrimSpace(e.repo.Git("rev-parse", "HEAD")), Path: "main.go", StartLine: 4, Body: "Print a **greeting** here.\n\nThen the name."}); err != nil {
		t.Fatal(err)
	}
	e.drain(e.m.loadCmd())
	e.openNav("say hello")
	e.pressRun("l")
	at := func(s string) (int, int) {
		t.Helper()
		for y, l := range strings.Split(e.m.render(), "\n") {
			if i := strings.Index(ansi.Strip(l), s); i >= 0 {
				return ansi.StringWidth(ansi.Strip(l)[:i]), y
			}
		}
		t.Fatalf("%q not on screen:\n%s", s, e.screen())
		return 0, 0
	}
	type copied struct {
		Clipboard string
		Status    string
		Anchor    int
		Painted   bool
	}
	// drag presses at from, moves through to, and lets go at the last.
	drag := func(from [2]int, to ...[2]int) copied {
		t.Helper()
		e.m.Update(tea.MouseClickMsg{X: from[0], Y: from[1], Button: tea.MouseLeft})
		for _, p := range to {
			e.m.Update(tea.MouseMotionMsg{X: p[0], Y: p[1], Button: tea.MouseLeft})
		}
		end := to[len(to)-1]
		_, cmd := e.m.Update(tea.MouseReleaseMsg{X: end[0], Y: end[1], Button: tea.MouseLeft})
		selected := e.m.render()
		text := e.m.text
		e.m.text = nil
		plain := e.m.render()
		e.m.text = text
		got := copied{Status: e.m.status, Anchor: e.m.main.anchor, Painted: selected != plain}
		if cmd != nil {
			got.Clipboard = fmt.Sprint(cmd())
		}
		return got
	}

	gx, gy := at("greeting")
	tx, ty := at("Then")
	// Within a line; from its last line up to the first's, past its start; then down past the
	// body's end and on, onto the box's border.
	got := []copied{
		drag([2]int{gx, gy}, [2]int{gx + 8, gy}),
		drag([2]int{tx + 4, ty}, [2]int{0, gy}),
		drag([2]int{gx, gy}, [2]int{tx + 40, ty}, [2]int{tx + 40, ty + 3}),
	}
	e.press("j")
	got = append(got, copied{Painted: e.m.textActive()})
	want := []copied{
		{Clipboard: "greeting", Status: "copied 1 line", Anchor: -1, Painted: true},
		{Clipboard: "Print a greeting here.\n\nThen", Status: "copied 3 lines", Anchor: -1, Painted: true},
		{Clipboard: "greeting here.\n\nThen the name.", Status: "copied 3 lines", Anchor: -1, Painted: true},
		{},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("drags, then j (-want +got):\n%s\n%s", diff, e.screen())
	}
}

// Comments are selected wherever they are drawn: a review's summary in the overview, and a thread
// in the commit message's box.
func TestSelectTextInCommentsElsewhere(t *testing.T) {
	e := goldenEnv(t)
	copyFrom := func(s string, n int) string {
		t.Helper()
		x, y := -1, -1
		for i, l := range strings.Split(e.m.render(), "\n") {
			if j := strings.Index(ansi.Strip(l), s); j >= 0 {
				x, y = ansi.StringWidth(ansi.Strip(l)[:j]), i
				break
			}
		}
		if y < 0 {
			t.Fatalf("%q not on screen:\n%s", s, e.screen())
		}
		e.m.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
		e.m.Update(tea.MouseMotionMsg{X: x + n, Y: y, Button: tea.MouseLeft})
		_, cmd := e.m.Update(tea.MouseReleaseMsg{X: x + n, Y: y, Button: tea.MouseLeft})
		if cmd == nil {
			return ""
		}
		return fmt.Sprint(cmd())
	}
	got := []string{copyFrom("A few things", 5)}
	e.openNav("say hello")
	e.pressRun("l")
	e.m.foldRow(slices.IndexFunc(e.m.main.rows, func(r row) bool { return r.kind == rowThread && r.thread.Location.Path == review.CommitMsgPath }), foldToggle)
	got = append(got, copyFrom("Capitalize", 10))
	want := []string{"A few", "Capitalize"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("copied (-want +got):\n%s\n%s", diff, e.screen())
	}
}

// Dragging over a commit's message selects its text as code's is, across its subject and lines,
// unified or split: letting go copies it and selects its lines, for c to comment on them.
func TestSelectTextInACommitMessage(t *testing.T) {
	type copied struct {
		Clipboard string
		Status    string
		Title     string
	}
	drag := func(split bool) copied {
		e := newTUIEnv(t)
		e.openNav("say hello")
		e.pressRun("l")
		if split {
			e.press("s")
		}
		at := func(s string) (int, int) {
			t.Helper()
			for y, l := range strings.Split(e.m.render(), "\n") {
				if i := strings.Index(ansi.Strip(l), s); i >= 0 {
					return ansi.StringWidth(ansi.Strip(l)[:i]), y
				}
			}
			t.Fatalf("%q not on screen:\n%s", s, e.screen())
			return 0, 0
		}
		hx, hy := at("hello")
		lx, ly := at("Longer")
		e.m.Update(tea.MouseClickMsg{X: hx, Y: hy, Button: tea.MouseLeft})
		e.m.Update(tea.MouseMotionMsg{X: lx, Y: hy + 1, Button: tea.MouseLeft})
		e.m.Update(tea.MouseMotionMsg{X: lx + 6, Y: ly, Button: tea.MouseLeft})
		_, cmd := e.m.Update(tea.MouseReleaseMsg{X: lx + 6, Y: ly, Button: tea.MouseLeft})
		got := copied{Status: e.m.status}
		if cmd != nil {
			got.Clipboard = fmt.Sprint(cmd())
		}
		e.press("c")
		got.Title, _, _ = strings.Cut(e.m.compose.title, " in commit")
		return got
	}
	got := []copied{drag(false), drag(true)}
	selected := copied{Clipboard: "hello\n\nLonger", Status: "copied 3 lines; c comments on them", Title: "Comment on /COMMIT_MSG:1-3"}
	want := []copied{selected, selected}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("unified, then split (-want +got):\n%s", diff)
	}
}
