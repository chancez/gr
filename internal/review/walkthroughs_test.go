package review_test

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/chancez/gr/internal/anchor"
	"github.com/chancez/gr/internal/gittest"
	"github.com/chancez/gr/internal/review"
	"github.com/chancez/gr/internal/store"
)

func TestWalkthrough(t *testing.T) {
	e := newEnv(t)
	e.repo.Write("a.go", gittest.Lines(gittest.Numbered(10)...))
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	lines := gittest.Numbered(10)
	lines[4] = "changed 5"
	e.repo.Write("a.go", gittest.Lines(lines...))
	commit := e.repo.Commit("change line 5")
	a := e.service(agent)
	ctx := t.Context()
	change, rev := e.ensure(a, "")

	if _, ok, err := a.Walkthrough(ctx, change); err != nil || ok {
		t.Fatalf("Walkthrough before one was set = %v, %v; want none", ok, err)
	}

	// Every problem is listed at once.
	_, err := a.SetWalkthrough(ctx, change, review.NewWalkthrough{
		Chapters: []review.NewChapter{{
			Title: "Bad",
			Stops: []review.NewStop{{
				Title:      "Lines outside the diff",
				Importance: "huge",
				Locations:  []review.NewLocation{{Path: "a.go", StartLine: 1}, {Path: "nope.go"}},
			}},
		}, {}},
	})
	var werr *review.WalkthroughError
	if !errors.As(err, &werr) {
		t.Fatalf("SetWalkthrough with problems = %v, want a WalkthroughError", err)
	}
	wantProblems := []string{
		"the walkthrough has no title",
		`chapter 1, stop 1: importance must be critical, normal, or context, not "huge"`,
		"chapter 1, stop 1, location 1: lines 1-1 of a.go are not in the diff",
		"chapter 1, stop 1, location 2: nope.go is not on the new side of the diff",
		"chapter 2 has no title",
		"chapter 2 has no stops",
	}
	if diff := cmp.Diff(wantProblems, werr.Problems); diff != "" {
		t.Errorf("problems (-want +got):\n%s", diff)
	}

	nw := review.NewWalkthrough{
		Title:   "Change line 5",
		Summary: "Line 5 was wrong.",
		Chapters: []review.NewChapter{{
			Title: "The fix",
			Stops: []review.NewStop{
				{Title: "Why", Body: "Context first.", Importance: store.ImportanceContext},
				{Title: "The line", Body: "Here.", Locations: []review.NewLocation{
					{Commit: commit, Path: "a.go", StartLine: 5},
					{Path: "a.go", StartLine: 5},
				}},
			},
		}},
	}
	if _, err := a.SetWalkthrough(ctx, change, nw); err != nil {
		t.Fatal(err)
	}
	onLine5 := anchor.Anchor{
		Path: "a.go", Side: anchor.SideNew, StartLine: 5, EndLine: 5, Lines: []string{"changed 5"},
		Before: []string{"line 2", "line 3", "line 4"}, After: []string{"line 6", "line 7", "line 8"},
	}
	stops := func(commit string, lineAnchor anchor.Anchor) []review.StopView {
		return []review.StopView{
			{Stop: store.Stop{Title: "Why", Body: "Context first.", Importance: store.ImportanceContext}},
			{
				Stop: store.Stop{Title: "The line", Body: "Here.", Importance: store.ImportanceNormal},
				Locations: []review.LocationView{
					{Location: store.Location{Scope: store.ScopeCommit, Commit: commit, Anchor: lineAnchor}},
					{Location: store.Location{Scope: store.ScopeDiff, Anchor: lineAnchor}},
				},
			},
		}
	}
	ignore := cmp.Options{
		cmpopts.IgnoreFields(store.Location{}, "RevisionID", "BlobSHA"),
		cmpopts.IgnoreFields(review.StopView{}, "Stop.Locations"),
	}
	got, ok, err := a.Walkthrough(ctx, change)
	if err != nil || !ok {
		t.Fatalf("Walkthrough = %v, %v", ok, err)
	}
	if got.RevisionID != rev.ID || got.Revision.ID != rev.ID || got.Title != "Change line 5" || got.Author != agent {
		t.Errorf("walkthrough on revision %s by %s titled %q, want revision %s by %s", got.RevisionID, got.Author, got.Title, rev.ID, agent)
	}
	if diff := cmp.Diff(stops(commit, onLine5), got.Stops, ignore); diff != "" {
		t.Errorf("stops (-want +got):\n%s", diff)
	}

	// A line added above moves the stops down with it, in the amended commit.
	lines = append([]string{"line 0"}, lines...)
	e.repo.Write("a.go", gittest.Lines(lines...))
	e.repo.Git("commit", "-q", "--amend", "-a", "--no-edit")
	amended := e.repo.Git("rev-parse", "HEAD")
	if _, _, err := a.Sync(ctx, change); err != nil {
		t.Fatal(err)
	}
	got, _, err = a.Walkthrough(ctx, change)
	if err != nil {
		t.Fatal(err)
	}
	onLine6 := onLine5
	onLine6.StartLine, onLine6.EndLine = 6, 6
	wantMoved := stops(amended, onLine6)
	if diff := cmp.Diff(wantMoved, got.Stops, ignore); diff != "" {
		t.Errorf("stops after amending (-want +got):\n%s", diff)
	}
	if got.RevisionID != rev.ID || got.Revision.Seq != 2 {
		t.Errorf("walkthrough written on %s shown on revision %d, want %s shown on 2", got.RevisionID, got.Revision.Seq, rev.ID)
	}

	// Lines that are gone leave the stop outdated, where it was written.
	lines[5] = "line 5"
	e.repo.Write("a.go", gittest.Lines(lines...), "b.go", "b\n")
	e.repo.Git("add", "b.go")
	e.repo.Git("commit", "-q", "--amend", "-a", "--no-edit")
	if _, _, err := a.Sync(ctx, change); err != nil {
		t.Fatal(err)
	}
	got, _, err = a.Walkthrough(ctx, change)
	if err != nil {
		t.Fatal(err)
	}
	wantOutdated := stops(commit, onLine5)
	for i := range wantOutdated[1].Locations {
		wantOutdated[1].Locations[i].Outdated = true
	}
	if diff := cmp.Diff(wantOutdated, got.Stops, ignore); diff != "" {
		t.Errorf("stops after the line went (-want +got):\n%s", diff)
	}

	if err := a.DeleteWalkthrough(ctx, change); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := a.Walkthrough(ctx, change); err != nil || ok {
		t.Errorf("Walkthrough after deleting = %v, %v; want none", ok, err)
	}
}
