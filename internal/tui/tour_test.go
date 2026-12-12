package tui

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/chancez/gr/internal/anchor"
	"github.com/chancez/gr/internal/git"
	"github.com/chancez/gr/internal/review"
	"github.com/chancez/gr/internal/store"
)

func TestTour(t *testing.T) {
	e := newTUIEnv(t)
	ctx := t.Context()
	e.press(".")
	if e.m.tour != nil || !strings.Contains(e.m.status, "no walkthrough") {
		t.Fatalf(". with no walkthrough: tour %v, status %q", e.m.tour, e.m.status)
	}

	g, err := git.Open(ctx, e.repo.Dir)
	if err != nil {
		t.Fatal(err)
	}
	agent, err := review.Open(ctx, e.store, g, store.Author{Name: "Agent"})
	if err != nil {
		t.Fatal(err)
	}
	head := strings.TrimSpace(e.repo.Git("rev-parse", "HEAD"))
	if _, err := agent.SetWalkthrough(ctx, e.chg, review.NewWalkthrough{
		Title:      "Say hello",
		Summary:    "Hi was too curt.",
		Conclusion: "Check the greeting reads well.",
		Chapters: []review.NewChapter{{
			Title:   "Greeting",
			Summary: "What it prints.",
			Stops: []review.NewStop{
				{Title: "Background", Body: "Nothing to see.", Importance: store.ImportanceContext},
				{Title: "The new word", Body: "Here it is.", Importance: store.ImportanceCritical, Locations: []review.NewLocation{
					{Commit: head, Path: "main.go", StartLine: 3, EndLine: 4},
				}},
			},
		}},
	}); err != nil {
		t.Fatal(err)
	}
	e.drain(e.m.loadCmd())
	if s := e.screen(); !strings.Contains(s, "Walkthrough .   Say hello by Agent, 2 stops") {
		t.Errorf("the overview does not offer the walkthrough:\n%s", s)
	}

	// Its button starts the tour, at its introduction.
	e.click("pinned", "tour the walkthrough: next stop")
	if s := e.screen(); !strings.Contains(s, "Say hello  by Agent, 2 stops") || !strings.Contains(s, "Hi was too curt.") ||
		!strings.Contains(s, "Start     Greeting   End") || !strings.Contains(s, "Prev ,   Next .   x End ;   Introduction") ||
		!strings.Contains(s, " 2 The new word    !") {
		t.Errorf("the tour does not open on its introduction:\n%s", s)
	}
	// In the sidebar, the cursor goes through the stops, a chapter's title to its first.
	e.m.setFocus(focusViews)
	e.press("j")
	if e.m.tour.stop != 0 || e.m.focus != focusViews {
		t.Errorf("j in the sidebar went to stop %d, focus %d; want stop 1 in the sidebar", e.m.tour.stop+1, e.m.focus)
	}
	e.press("k", "enter")
	if e.m.tour.stop != -1 || e.m.focus != focusMain {
		t.Errorf("k and enter went to stop %d, focus %d; want the introduction in the main pane", e.m.tour.stop+1, e.m.focus)
	}
	at := e.m.current
	e.press(".")
	if s := e.screen(); !strings.Contains(s, "Background  context") || !strings.Contains(s, "Stop 1 of 2, Greeting") ||
		!strings.Contains(s, "What it prints.") || !strings.Contains(s, "Nothing to see.") {
		t.Errorf("the first stop does not show with its chapter's summary:\n%s", s)
	}
	if e.m.current != at {
		t.Errorf("a stop without locations moved the view from %d to %d", at, e.m.current)
	}

	// A stop's button goes to it.
	e.click("tour-stop-1", "go to the stop")
	if s := e.screen(); !strings.Contains(s, "The new word  CRITICAL") ||
		!strings.Contains(s, "Stop 2 of 2, Greeting") || !strings.Contains(s, "at commit "+head[:7]+" main.go:3-4") {
		t.Errorf("the second stop does not show where it is:\n%s", s)
	}
	v := e.m.views[e.m.current]
	if v.kind != viewCommit || v.commit.SHA != head {
		t.Fatalf("the stop opened view %v, want its commit", v.key())
	}
	lo, hi := e.m.main.selection()
	if got := [2]int{lineOn(e.m.main.rows[lo], anchor.SideNew), lineOn(e.m.main.rows[hi], anchor.SideNew)}; got != [2]int{3, 4} {
		t.Fatalf("the stop selected lines %v, want 3-4", got)
	}

	// A question about the stop is a comment on its lines.
	e.press("c")
	e.typeText("why hello?")
	e.pressRun("ctrl+s")
	threads, err := e.svc.Threads(ctx, e.chg, review.ThreadFilter{})
	if err != nil {
		t.Fatal(err)
	}
	want := []review.ThreadView{{
		Thread: store.Thread{
			Seq:   1,
			State: store.ThreadOpen,
			Location: store.Location{
				Scope:  store.ScopeCommit,
				Commit: head,
				Anchor: anchor.Anchor{
					Path: "main.go", Side: anchor.SideNew, StartLine: 3, EndLine: 4, Lines: []string{"func main() {", "\tprintln(\"hello\")"},
					Before: []string{"package main", ""}, After: []string{"}"},
				},
			},
		},
		Comments: []store.Comment{{Author: store.Author{Name: "Human", Email: "h@example.com"}, Body: "why hello?"}},
	}}
	ignore := cmp.Options{
		cmpopts.IgnoreFields(store.Thread{}, "ID", "ChangeID", "RevisionID", "ReviewID", "CreatedAt", "UpdatedAt"),
		cmpopts.IgnoreFields(store.Location{}, "RevisionID", "BlobSHA"),
		cmpopts.IgnoreFields(store.Comment{}, "ID", "ThreadID", "ReviewID", "CreatedAt", "UpdatedAt"),
	}
	if diff := cmp.Diff(want, threads, ignore); diff != "" {
		t.Errorf("threads (-want +got):\n%s", diff)
	}
	if e.m.tour == nil || e.m.tour.stop != 1 {
		t.Errorf("commenting left the tour at %+v, want stop 2", e.m.tour)
	}

	// After the last stop, the conclusion.
	e.press(".")
	if s := e.screen(); !strings.Contains(s, "Wrapping up  after 2 stops") || !strings.Contains(s, "Check the greeting reads well.") {
		t.Errorf("the tour does not end on its conclusion:\n%s", s)
	}
	e.press(".")
	if !strings.Contains(e.m.status, "last stop") {
		t.Errorf("past the conclusion, status %q", e.m.status)
	}
	e.press(",", ",")
	if e.m.tour.stop != 0 {
		t.Errorf("back went to stop %d, want 1", e.m.tour.stop+1)
	}
	e.click("tour", "previous walkthrough stop")
	if e.m.tour.stop != -1 {
		t.Errorf("Prev went to stop %d, want the introduction", e.m.tour.stop+1)
	}
	e.click("tour", "end the tour")
	if s := e.screen(); e.m.tour != nil || strings.Contains(s, "Hi was too curt.") {
		t.Errorf("End left the tour on:\n%s", s)
	}
	// Off the overview, the title bar offers it.
	if got := e.shownControls("title"); !slices.Contains(got, "tour the walkthrough: next stop") {
		t.Errorf("the title bar offers %q, want the walkthrough", got)
	}
	e.press(".", ";")
	if e.m.tour != nil {
		t.Errorf("; left the tour at %+v", e.m.tour)
	}
}
