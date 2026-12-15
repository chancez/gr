package review_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/chancez/gr/internal/anchor"
	"github.com/chancez/gr/internal/git"
	"github.com/chancez/gr/internal/gittest"
	"github.com/chancez/gr/internal/review"
	"github.com/chancez/gr/internal/store"
)

var (
	human = store.Author{Name: "Human", Email: "human@example.com"}
	agent = store.Author{Name: "agent"}
)

type env struct {
	t     *testing.T
	repo  *gittest.Repo
	store *store.Store
}

func newEnv(t *testing.T) *env {
	t.Helper()
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "gr.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return &env{t: t, repo: gittest.New(t), store: st}
}

func (e *env) service(author store.Author) *review.Service {
	e.t.Helper()
	g, err := git.Open(e.t.Context(), e.repo.Dir)
	if err != nil {
		e.t.Fatal(err)
	}
	s, err := review.Open(e.t.Context(), e.store, g, author)
	if err != nil {
		e.t.Fatal(err)
	}
	return s
}

func (e *env) ensure(s *review.Service, spec string) (store.Change, store.Revision) {
	e.t.Helper()
	target, err := s.ParseTarget(e.t.Context(), spec, "")
	if err != nil {
		e.t.Fatal(err)
	}
	c, rev, err := s.EnsureChange(e.t.Context(), target)
	if err != nil {
		e.t.Fatal(err)
	}
	return c, rev
}

// ignoreGenerated drops fields that are generated or time-dependent, so tests can compare the rest.
var ignoreGenerated = cmp.Options{
	cmpopts.IgnoreFields(store.Thread{}, "ID", "ChangeID", "RevisionID", "ReviewID", "CreatedAt", "UpdatedAt", "StateAt"),
	cmpopts.IgnoreFields(store.Location{}, "RevisionID", "BlobSHA"),
	cmpopts.IgnoreFields(store.Comment{}, "ID", "ThreadID", "ReviewID", "CreatedAt", "UpdatedAt"),
}

func TestParseTarget(t *testing.T) {
	e := newEnv(t)
	root := e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	head := e.repo.Commit("feature")
	s := e.service(human)
	ctx := t.Context()

	tests := []struct {
		spec string
		want review.Target
	}{
		{"", review.Target{Kind: store.KindBranch, Branch: "feature", BaseBranch: "main"}},
		{"feature", review.Target{Kind: store.KindBranch, Branch: "feature", BaseBranch: "main"}},
		{"main..feature", review.Target{Kind: store.KindRange, Base: root, Head: head}},
		{head, review.Target{Kind: store.KindCommit, Base: root, Head: head}},
		{root, review.Target{Kind: store.KindCommit, Head: root}},
	}
	for _, tt := range tests {
		got, err := s.ParseTarget(ctx, tt.spec, "")
		if err != nil {
			t.Fatalf("ParseTarget(%q): %v", tt.spec, err)
		}
		if diff := cmp.Diff(tt.want, got); diff != "" {
			t.Errorf("ParseTarget(%q) mismatch (-want +got):\n%s", tt.spec, diff)
		}
	}
	for _, spec := range []string{"main", "main...feature", "nope"} {
		if _, err := s.ParseTarget(ctx, spec, ""); err == nil {
			t.Errorf("ParseTarget(%q) succeeded, want error", spec)
		}
	}
}

func TestRevisions(t *testing.T) {
	e := newEnv(t)
	base := e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	one := e.repo.Commit("one")
	s := e.service(human)
	ctx := t.Context()

	change, rev := e.ensure(s, "")
	if rev.Seq != 1 || rev.BaseSHA != base || rev.HeadSHA != one {
		t.Fatalf("first revision = %+v", rev)
	}
	again, rev2 := e.ensure(s, "")
	if again.ID != change.ID || rev2.ID != rev.ID {
		t.Errorf("ensuring again made a new change or revision: %+v %+v", again, rev2)
	}

	two := e.repo.Commit("two")
	_, rev3, err := s.Sync(ctx, change)
	if err != nil {
		t.Fatal(err)
	}
	if rev3.Seq != 2 || rev3.BaseSHA != base || rev3.HeadSHA != two {
		t.Errorf("revision after a new commit = %+v", rev3)
	}

	// Fast-forwarding main onto the branch merges the change.
	e.repo.Git("checkout", "-q", "main")
	e.repo.Git("merge", "-q", "--ff-only", "feature")
	merged, latest, err := s.Sync(ctx, change)
	if err != nil {
		t.Fatal(err)
	}
	if merged.State != store.ChangeMerged || latest.ID != rev3.ID {
		t.Errorf("after merging: state %s, revision %d; want merged, 2", merged.State, latest.Seq)
	}
	want := []store.Event{{Kind: store.EventState, From: "open", To: "merged", How: store.Detected, Author: human}}
	if diff := cmp.Diff(want, events(t, s, merged), ignoreEventIDs); diff != "" {
		t.Errorf("events after merging (-want +got):\n%s", diff)
	}
	// The branch can be reviewed again as a new change.
	e.repo.Git("checkout", "-q", "feature")
	e.repo.Commit("three")
	next, _ := e.ensure(s, "")
	if next.ID == change.ID || next.Seq != 2 {
		t.Errorf("new work on a merged branch reused change %d", next.Seq)
	}
}

func TestThreadsAndDrafts(t *testing.T) {
	e := newEnv(t)
	e.repo.Write("a.go", gittest.Lines(gittest.Numbered(10)...))
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	lines := gittest.Numbered(10)
	lines[4] = "changed 5"
	e.repo.Write("a.go", gittest.Lines(lines...))
	commit := e.repo.Commit("change line 5\n\nWith a body.")
	h := e.service(human)
	a := e.service(agent)
	ctx := t.Context()
	change, _ := e.ensure(h, "")

	lineThread, err := h.StartThread(ctx, change, review.NewThread{
		Scope: store.ScopeCommit, Commit: commit, Path: "a.go", StartLine: 5, Body: "why?",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.StartThread(ctx, change, review.NewThread{
		Scope: store.ScopeCommit, Commit: commit, Path: review.CommitMsgPath, StartLine: 3, Body: "typo",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.StartThread(ctx, change, review.NewThread{Scope: store.ScopeChange, Body: "overall"}); err != nil {
		t.Fatal(err)
	}
	// Line 1 is unchanged and outside the hunk's context.
	if _, err := h.StartThread(ctx, change, review.NewThread{
		Scope: store.ScopeDiff, Path: "a.go", StartLine: 1, Body: "no",
	}); err == nil {
		t.Error("thread on a line outside the diff was created")
	}

	// The agent sees nothing until the review is submitted.
	if got, err := a.Threads(ctx, change, review.ThreadFilter{}); err != nil || len(got) != 0 {
		t.Fatalf("agent sees %d threads before submit, err %v", len(got), err)
	}
	if _, err := h.Submit(ctx, change, store.VerdictRequestChanges, "please fix"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Reply(ctx, change, lineThread.ID, "done", false); err != nil {
		t.Fatal(err)
	}
	if err := a.SetThreadState(ctx, lineThread.ID, store.ThreadAddressed); err != nil {
		t.Fatal(err)
	}

	got, err := a.Threads(ctx, change, review.ThreadFilter{})
	if err != nil {
		t.Fatal(err)
	}
	want := []review.ThreadView{
		{
			Thread: store.Thread{
				Seq: 1, State: store.ThreadAddressed, StateBy: agent,
				Location: store.Location{
					Scope: store.ScopeCommit, Commit: commit,
					Anchor: anchor.Anchor{
						Path: "a.go", Side: anchor.SideNew, StartLine: 5, EndLine: 5, Lines: []string{"changed 5"},
						Before: []string{"line 2", "line 3", "line 4"}, After: []string{"line 6", "line 7", "line 8"},
					},
				},
			},
			Comments: []store.Comment{{Author: human, Body: "why?"}, {Author: agent, Body: "done"}},
		},
		{
			Thread: store.Thread{
				Seq: 2, State: store.ThreadOpen,
				Location: store.Location{
					Scope: store.ScopeCommit, Commit: commit,
					Anchor: anchor.Anchor{
						Path: review.CommitMsgPath, Side: anchor.SideNew, StartLine: 3, EndLine: 3, Lines: []string{"With a body."},
						Before: []string{"change line 5", ""},
					},
				},
			},
			Comments: []store.Comment{{Author: human, Body: "typo"}},
		},
		{
			Thread:   store.Thread{Seq: 3, State: store.ThreadOpen, Location: store.Location{Scope: store.ScopeChange}},
			Comments: []store.Comment{{Author: human, Body: "overall"}},
		},
	}
	// The summary is numbered by its review, outside the thread numbers, and lists first.
	want = append([]review.ThreadView{{
		Thread:   store.Thread{Seq: store.SummarySeq(1), State: store.ThreadOpen, Summary: true, Location: store.Location{Scope: store.ScopeChange}},
		Comments: []store.Comment{{Author: human, Body: "please fix"}},
	}}, want...)
	if diff := cmp.Diff(want, got, ignoreGenerated); diff != "" {
		t.Errorf("Threads mismatch (-want +got):\n%s", diff)
	}

	byCommit, err := a.CommitThreads(ctx, commit, review.ThreadFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(want[1:3], byCommit, ignoreGenerated); diff != "" {
		t.Errorf("CommitThreads mismatch (-want +got):\n%s", diff)
	}

	reviews, err := a.Reviews(ctx, change)
	if err != nil {
		t.Fatal(err)
	}
	wantReviews := []store.Review{{Seq: 1, Author: human, State: store.ReviewSubmitted, Verdict: store.VerdictRequestChanges, Body: "please fix"}}
	if diff := cmp.Diff(wantReviews, reviews, cmpopts.IgnoreFields(store.Review{}, "ID", "ChangeID", "RevisionID", "CreatedAt", "UpdatedAt", "SubmittedAt")); diff != "" {
		t.Errorf("Reviews mismatch (-want +got):\n%s", diff)
	}
}

func TestReanchorAfterRebase(t *testing.T) {
	e := newEnv(t)
	e.repo.Write("a.go", gittest.Lines(gittest.Numbered(20)...), "b.go", gittest.Lines("b1", "b2", "b3"))
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")

	lines := gittest.Numbered(20)
	lines[9] = "feature 10"
	e.repo.Write("a.go", gittest.Lines(lines...))
	first := e.repo.Commit("first")
	e.repo.Write("b.go", gittest.Lines("b1", "feature b2", "b3"))
	second := e.repo.Commit("second")

	h := e.service(human)
	ctx := t.Context()
	change, _ := e.ensure(h, "")
	start := func(nt review.NewThread) {
		t.Helper()
		if _, err := h.StartThread(ctx, change, nt); err != nil {
			t.Fatal(err)
		}
	}
	start(review.NewThread{Scope: store.ScopeCommit, Commit: first, Path: "a.go", StartLine: 10, Body: "moves"})
	start(review.NewThread{Scope: store.ScopeCommit, Commit: second, Path: "b.go", StartLine: 2, Body: "rewritten away"})
	start(review.NewThread{Scope: store.ScopeCommit, Commit: second, Path: review.CommitMsgPath, StartLine: 1, Body: "subject"})
	start(review.NewThread{Scope: store.ScopeCommit, Commit: second, Body: "whole commit"})
	start(review.NewThread{Scope: store.ScopeDiff, Path: "a.go", StartLine: 10, Body: "diff"})
	if _, err := h.Submit(ctx, change, store.VerdictComment, ""); err != nil {
		t.Fatal(err)
	}

	// main gains lines at the top of a.go, then the branch is rebased onto it and its second commit
	// is amended so b2 reads differently.
	e.repo.Git("checkout", "-q", "main")
	e.repo.Write("a.go", gittest.Lines(append([]string{"top 1", "top 2"}, gittest.Numbered(20)...)...))
	e.repo.Commit("main moves")
	e.repo.Git("checkout", "-q", "feature")
	e.repo.Git("rebase", "-q", "main")
	e.repo.Write("b.go", gittest.Lines("b1", "other b2", "b3"))
	e.repo.Git("add", "-A")
	e.repo.Git("commit", "-q", "--amend", "--no-edit")
	newFirst := e.repo.Git("rev-parse", "HEAD~1")
	newSecond := e.repo.Git("rev-parse", "HEAD")

	_, rev, err := h.Sync(ctx, change)
	if err != nil {
		t.Fatal(err)
	}
	if rev.Seq != 2 {
		t.Fatalf("revision after rebase = %d, want 2", rev.Seq)
	}
	got, err := h.Threads(ctx, change, review.ThreadFilter{})
	if err != nil {
		t.Fatal(err)
	}
	type summary struct {
		Body      string
		Scope     store.Scope
		Commit    string
		Path      string
		StartLine int
		Outdated  bool
		Was       []string
	}
	var summaries []summary
	for _, v := range got {
		summaries = append(summaries, summary{v.Comments[0].Body, v.Location.Scope, v.Location.Commit, v.Location.Path, v.Location.StartLine,
			v.Outdated, v.Was})
	}
	// The amend rewrote the line the second commit's thread is on: it follows its commit to the
	// line that replaced it, keeping the one it was made on.
	want := []summary{
		{"moves", store.ScopeCommit, newFirst, "a.go", 12, false, nil},
		{"rewritten away", store.ScopeCommit, newSecond, "b.go", 2, false, []string{"feature b2"}},
		{"subject", store.ScopeCommit, newSecond, review.CommitMsgPath, 1, false, nil},
		{"whole commit", store.ScopeCommit, newSecond, "", 0, false, nil},
		{"diff", store.ScopeDiff, "", "a.go", 12, false, nil},
	}
	if diff := cmp.Diff(want, summaries); diff != "" {
		t.Errorf("threads after rebase mismatch (-want +got):\n%s", diff)
	}
}

func TestReanchorToLaterCommit(t *testing.T) {
	e := newEnv(t)
	e.repo.Write("a.go", gittest.Lines(gittest.Numbered(5)...))
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	lines := gittest.Numbered(5)
	lines[2] = "feature 3"
	e.repo.Write("a.go", gittest.Lines(lines...))
	first := e.repo.Commit("first")
	e.repo.Write("c.go", "c\n")
	e.repo.Commit("second")
	h := e.service(human)
	ctx := t.Context()
	change, _ := e.ensure(h, "")
	if _, err := h.StartThread(ctx, change, review.NewThread{Scope: store.ScopeCommit, Commit: first, Path: "a.go", StartLine: 3, Body: "x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.StartThread(ctx, change, review.NewThread{Scope: store.ScopeDiff, Path: "a.go", StartLine: 3, Body: "y"}); err != nil {
		t.Fatal(err)
	}

	// Drop the first commit and fold its change into an unrelated one.
	e.repo.Git("reset", "-q", "--hard", "main")
	e.repo.Write("c.go", "c\n")
	e.repo.Commit("unrelated")
	e.repo.Write("a.go", gittest.Lines(lines...))
	combined := e.repo.Commit("combined")
	if _, _, err := h.Sync(ctx, change); err != nil {
		t.Fatal(err)
	}
	got, err := h.Threads(ctx, change, review.ThreadFilter{})
	if err != nil {
		t.Fatal(err)
	}
	want := []store.Location{
		{Scope: store.ScopeCommit, Commit: combined, Anchor: anchor.Anchor{
			Path: "a.go", Side: anchor.SideNew, StartLine: 3, EndLine: 3, Lines: []string{"feature 3"},
			Before: []string{"line 1", "line 2"}, After: []string{"line 4", "line 5"},
		}},
		{Scope: store.ScopeDiff, Anchor: anchor.Anchor{
			Path: "a.go", Side: anchor.SideNew, StartLine: 3, EndLine: 3, Lines: []string{"feature 3"},
			Before: []string{"line 1", "line 2"}, After: []string{"line 4", "line 5"},
		}},
	}
	var locs []store.Location
	for _, v := range got {
		if v.Outdated {
			t.Errorf("thread %d is outdated", v.Seq)
		}
		locs = append(locs, v.Location)
	}
	if diff := cmp.Diff(want, locs, ignoreGenerated); diff != "" {
		t.Errorf("locations after rewrite mismatch (-want +got):\n%s", diff)
	}
}

func TestInterdiffExcludesBase(t *testing.T) {
	e := newEnv(t)
	e.repo.Write("a.go", gittest.Lines("a1", "a2"), "m.go", "m1\n")
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Write("a.go", gittest.Lines("a1", "feature a2"))
	e.repo.Commit("feature")
	h := e.service(human)
	ctx := t.Context()
	change, rev1 := e.ensure(h, "")

	e.repo.Git("checkout", "-q", "main")
	e.repo.Write("m.go", "main m1\n")
	e.repo.Commit("main moves")
	e.repo.Git("checkout", "-q", "feature")
	e.repo.Git("rebase", "-q", "main")
	e.repo.Write("a.go", gittest.Lines("a1", "feature a2", "a3"))
	e.repo.Commit("more")
	_, rev2, err := h.Sync(ctx, change)
	if err != nil {
		t.Fatal(err)
	}

	files, exact, err := h.Interdiff(ctx, rev1, rev2, git.DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !exact {
		t.Error("interdiff was not exact")
	}
	want := []git.FileDiff{{
		OldPath: "a.go", NewPath: "a.go", Status: git.StatusModified, OldMode: "100644", NewMode: "100644",
		OldBlob: e.repo.Git("rev-parse", rev1.HeadSHA+":a.go"), NewBlob: e.repo.Git("rev-parse", rev2.HeadSHA+":a.go"),
		Added: 1,
		Hunks: []git.Hunk{{
			OldStart: 1, OldLines: 2, NewStart: 1, NewLines: 3,
			Lines: []git.Line{
				{Kind: git.LineContext, Text: "a1", OldLine: 1, NewLine: 1},
				{Kind: git.LineContext, Text: "feature a2", OldLine: 2, NewLine: 2},
				{Kind: git.LineAdded, Text: "a3", NewLine: 3},
			},
		}},
	}}
	if diff := cmp.Diff(want, files); diff != "" {
		t.Errorf("Interdiff mismatch (-want +got):\n%s", diff)
	}
}

func TestPublishThread(t *testing.T) {
	e := newEnv(t)
	e.repo.Write("a.go", gittest.Lines(gittest.Numbered(10)...))
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	lines := gittest.Numbered(10)
	lines[4] = "changed 5"
	e.repo.Write("a.go", gittest.Lines(lines...))
	e.repo.Commit("change line 5")
	h := e.service(human)
	a := e.service(agent)
	ctx := t.Context()
	change, _ := e.ensure(h, "")

	if _, err := h.StartThread(ctx, change, review.NewThread{Scope: store.ScopeChange, Body: "later"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.StartThread(ctx, change, review.NewThread{
		Scope: store.ScopeDiff, Path: "a.go", StartLine: 5, Body: "now", Publish: true,
	}); err != nil {
		t.Fatal(err)
	}

	// The agent sees the published thread at once, and not the draft.
	got, err := a.Threads(ctx, change, review.ThreadFilter{})
	if err != nil {
		t.Fatal(err)
	}
	want := []review.ThreadView{{
		Thread: store.Thread{
			Seq: 2, State: store.ThreadOpen,
			Location: store.Location{
				Scope: store.ScopeDiff,
				Anchor: anchor.Anchor{
					Path: "a.go", Side: anchor.SideNew, StartLine: 5, EndLine: 5, Lines: []string{"changed 5"},
					Before: []string{"line 2", "line 3", "line 4"}, After: []string{"line 6", "line 7", "line 8"},
				},
			},
		},
		Comments: []store.Comment{{Author: human, Body: "now"}},
	}}
	if diff := cmp.Diff(want, got, ignoreGenerated); diff != "" {
		t.Errorf("Threads mismatch (-want +got):\n%s", diff)
	}

	// It is a review of its own, submitted with the comment verdict, beside the draft.
	reviews, err := h.Reviews(ctx, change)
	if err != nil {
		t.Fatal(err)
	}
	wantReviews := []store.Review{
		{Seq: 1, Author: human, State: store.ReviewDraft},
		{Seq: 2, Author: human, State: store.ReviewSubmitted, Verdict: store.VerdictComment},
	}
	ignoreReview := cmpopts.IgnoreFields(store.Review{}, "ID", "ChangeID", "RevisionID", "CreatedAt", "UpdatedAt", "SubmittedAt")
	if diff := cmp.Diff(wantReviews, reviews, ignoreReview); diff != "" {
		t.Errorf("Reviews mismatch (-want +got):\n%s", diff)
	}
	if reviews[1].SubmittedAt.IsZero() {
		t.Error("published review has no submitted time")
	}
}

func TestDeleteDraftThread(t *testing.T) {
	e := newEnv(t)
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Commit("one")
	h := e.service(human)
	ctx := t.Context()
	change, _ := e.ensure(h, "")
	v, err := h.StartThread(ctx, change, review.NewThread{Scope: store.ScopeChange, Body: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.DeleteComment(ctx, v.Comments[0].ID); err != nil {
		t.Fatal(err)
	}
	got, err := h.Threads(ctx, change, review.ThreadFilter{})
	if err != nil || len(got) != 0 {
		t.Errorf("threads after deleting the only comment = %d, %v", len(got), err)
	}
}

func TestParseAuthor(t *testing.T) {
	for in, want := range map[string]store.Author{
		"claude":                  {Name: "claude"},
		"Jo Doe <jo@example.com>": {Name: "Jo Doe", Email: "jo@example.com"},
		" spaced ":                {Name: "spaced"},
	} {
		if got := review.ParseAuthor(in); got != want {
			t.Errorf("ParseAuthor(%q) = %+v, want %+v", in, got, want)
		}
	}
}

func TestParseTargetUsesOpenChangeBase(t *testing.T) {
	e := newEnv(t)
	e.repo.Commit("root")
	// No main or master, so there is no default branch to fall back on.
	e.repo.Git("branch", "-m", "main", "trunk")
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Commit("one")
	s := e.service(human)
	ctx := t.Context()

	if _, err := s.ParseTarget(ctx, "", ""); err == nil {
		t.Fatal("ParseTarget with no default branch and no change succeeded")
	}
	target, err := s.ParseTarget(ctx, "", "trunk")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.EnsureChange(ctx, target); err != nil {
		t.Fatal(err)
	}
	got, err := s.ParseTarget(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	want := review.Target{Kind: store.KindBranch, Branch: "feature", BaseBranch: "trunk"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("ParseTarget mismatch (-want +got):\n%s", diff)
	}
}

func TestMarks(t *testing.T) {
	e := newEnv(t)
	e.repo.Write("a.go", "a\n", "b.go", "b\n")
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Write("a.go", "A\n", "b.go", "B\n")
	commit := e.repo.Commit("change both")
	h := e.service(human)
	ctx := t.Context()
	change, rev := e.ensure(h, "")
	c, err := h.Git().ReadCommit(ctx, commit)
	if err != nil {
		t.Fatal(err)
	}
	files, err := h.CommitFiles(ctx, c, git.DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}

	for _, f := range files[:2] {
		if err := h.SetReviewed(ctx, change, review.CommitFileMark(commit, f), true); err != nil {
			t.Fatal(err)
		}
	}
	marks, err := h.Marks(ctx, change)
	if err != nil {
		t.Fatal(err)
	}
	if marks.CommitReviewed(commit, files) {
		t.Error("commit reviewed with one file left")
	}
	if err := h.SetReviewed(ctx, change, review.CommitFileMark(commit, files[2]), true); err != nil {
		t.Fatal(err)
	}
	if marks, _ = h.Marks(ctx, change); !marks.CommitReviewed(commit, files) {
		t.Error("commit not reviewed with every file marked")
	}

	// Unmarking the commit clears its files too.
	if err := h.SetCommitReviewed(ctx, change, commit, files, false); err != nil {
		t.Fatal(err)
	}
	if marks, _ = h.Marks(ctx, change); len(marks) != 0 {
		t.Errorf("marks after unmarking the commit = %v", marks)
	}

	// A whole-diff mark lapses when the file changes.
	diffFiles, err := h.RevisionFiles(ctx, rev, git.DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.SetReviewed(ctx, change, review.DiffFileMark(diffFiles[0]), true); err != nil {
		t.Fatal(err)
	}
	e.repo.Write("a.go", "AA\n")
	e.repo.Commit("again")
	_, rev2, err := h.Sync(ctx, change)
	if err != nil {
		t.Fatal(err)
	}
	newFiles, err := h.RevisionFiles(ctx, rev2, git.DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if marks, _ = h.Marks(ctx, change); marks[review.DiffFileMark(newFiles[0])] {
		t.Error("whole-diff mark survived a content change")
	}
}

// Unmarking one file of a reviewed commit leaves its other files reviewed.
func TestSetFileReviewedSplitsACommitMark(t *testing.T) {
	e := newEnv(t)
	e.repo.Write("a.go", "a\n", "b.go", "b\n")
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Write("a.go", "A\n", "b.go", "B\n")
	commit := e.repo.Commit("change both")
	h := e.service(human)
	ctx := t.Context()
	change, _ := e.ensure(h, "")
	c, err := h.Git().ReadCommit(ctx, commit)
	if err != nil {
		t.Fatal(err)
	}
	files, err := h.CommitFiles(ctx, c, git.DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.SetCommitReviewed(ctx, change, commit, files, true); err != nil {
		t.Fatal(err)
	}
	if err := h.SetFileReviewed(ctx, change, commit, files, files[1], false); err != nil {
		t.Fatal(err)
	}
	got, err := h.Marks(ctx, change)
	if err != nil {
		t.Fatal(err)
	}
	want := review.Marks{
		review.CommitFileMark(commit, files[0]): true,
		review.CommitFileMark(commit, files[2]): true,
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("marks mismatch (-want +got):\n%s", diff)
	}
}

func TestSummaryRef(t *testing.T) {
	e := newEnv(t)
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Commit("one")
	h := e.service(human)
	ctx := t.Context()
	change, _ := e.ensure(h, "")
	line, err := h.StartThread(ctx, change, review.NewThread{Scope: store.ScopeChange, Body: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Submit(ctx, change, store.VerdictComment, "summary"); err != nil {
		t.Fatal(err)
	}
	next, err := h.StartThread(ctx, change, review.NewThread{Scope: store.ScopeChange, Body: "y"})
	if err != nil {
		t.Fatal(err)
	}
	// The summary took no thread number.
	if line.Seq != 1 || next.Seq != 2 {
		t.Errorf("thread numbers = %d, %d; want 1, 2", line.Seq, next.Seq)
	}
	got, err := h.ThreadByRef(ctx, change, "r1")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Summary || got.Ref() != "r1" || got.Label() != "r1" || got.Comments[0].Body != "summary" {
		t.Errorf("r1 = %+v", got)
	}
	if _, err := h.ThreadByRef(ctx, change, "-1"); err == nil {
		t.Error("a negative number found a thread")
	}
}

func TestThreadAfterOnlyASummary(t *testing.T) {
	e := newEnv(t)
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Commit("one")
	h := e.service(human)
	ctx := t.Context()
	change, _ := e.ensure(h, "")
	if _, err := h.Submit(ctx, change, store.VerdictComment, "summary"); err != nil {
		t.Fatal(err)
	}
	got, err := h.StartThread(ctx, change, review.NewThread{Scope: store.ScopeChange, Body: "x"})
	if err != nil {
		t.Fatal(err)
	}
	// The summary's negative number is not the one threads count up from.
	if got.Seq != 1 {
		t.Errorf("thread number = %d, want 1", got.Seq)
	}
}

func TestSubmitRefusesEmptyReviews(t *testing.T) {
	e := newEnv(t)
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Commit("one")
	h := e.service(human)
	ctx := t.Context()
	change, _ := e.ensure(h, "")

	for _, v := range []store.Verdict{store.VerdictComment, store.VerdictRequestChanges} {
		if _, err := h.Submit(ctx, change, v, ""); !errors.Is(err, review.ErrEmptyReview) {
			t.Errorf("empty %s review: err = %v, want ErrEmptyReview", v, err)
		}
	}
	// The refused submit leaves no review behind.
	if reviews, _ := h.Reviews(ctx, change); len(reviews) > 1 || (len(reviews) == 1 && reviews[0].State != store.ReviewDraft) {
		t.Errorf("reviews after refused submits = %+v", reviews)
	}
	if _, err := h.Submit(ctx, change, store.VerdictComment, "a summary"); err != nil {
		t.Errorf("review with a summary: %v", err)
	}
	if _, err := h.Submit(ctx, change, store.VerdictApprove, ""); err != nil {
		t.Errorf("bare approval: %v", err)
	}
	// A reply in the draft counts as content.
	other := e.service(agent)
	v, err := other.StartThread(ctx, change, review.NewThread{Scope: store.ScopeChange, Body: "q"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Submit(ctx, change, store.VerdictComment, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Reply(ctx, change, v.ID, "answer", true); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Submit(ctx, change, store.VerdictRequestChanges, ""); err != nil {
		t.Errorf("review with only a draft reply: %v", err)
	}
}

func TestDeletes(t *testing.T) {
	e := newEnv(t)
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Commit("one")
	h, a := e.service(human), e.service(agent)
	ctx := t.Context()
	change, _ := e.ensure(h, "")

	mine, err := h.StartThread(ctx, change, review.NewThread{Scope: store.ScopeChange, Body: "mine"})
	if err != nil {
		t.Fatal(err)
	}
	replied, err := h.StartThread(ctx, change, review.NewThread{Scope: store.ScopeChange, Body: "will get a reply"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Submit(ctx, change, store.VerdictComment, "summary"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Reply(ctx, change, replied.ID, "a reply", false); err != nil {
		t.Fatal(err)
	}

	// Others' threads, and threads others replied to, are refused.
	if err := a.DeleteThread(ctx, mine.ID); err == nil {
		t.Error("deleted someone else's thread")
	}
	if err := h.DeleteThread(ctx, replied.ID); err == nil {
		t.Error("deleted a thread with someone else's reply")
	}
	if err := h.DeleteReview(ctx, change, 1); err == nil {
		t.Error("deleted a review whose thread has someone else's reply")
	}
	// A thread only you wrote in goes, through its first comment.
	if err := h.DeleteComment(ctx, mine.Comments[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ThreadByRef(ctx, change, strconv.Itoa(mine.Seq)); err == nil {
		t.Error("thread survived deleting its first comment")
	}
	// Deleting the summary thread clears the review's summary.
	if err := h.DeleteThread(ctx, mustRef(t, h, change, "r1").ID); err != nil {
		t.Fatal(err)
	}
	reviews, err := h.Reviews(ctx, change)
	if err != nil {
		t.Fatal(err)
	}
	if reviews[0].Body != "" {
		t.Errorf("review summary after deleting its thread = %q", reviews[0].Body)
	}

	// A second review only you wrote in can be deleted, threads and all.
	gone, err := h.StartThread(ctx, change, review.NewThread{Scope: store.ScopeChange, Body: "second round"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Submit(ctx, change, store.VerdictRequestChanges, ""); err != nil {
		t.Fatal(err)
	}
	if err := a.DeleteReview(ctx, change, 2); err == nil {
		t.Error("deleted someone else's review")
	}
	if err := h.DeleteReview(ctx, change, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ThreadByRef(ctx, change, strconv.Itoa(gone.Seq)); err == nil {
		t.Error("the deleted review's thread survived")
	}
}

func mustRef(t *testing.T, s *review.Service, change store.Change, ref string) review.ThreadView {
	t.Helper()
	v, err := s.ThreadByRef(t.Context(), change, ref)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// A change merged since gr last looked is marked merged when the branch is next opened, and the
// branch's change from then on is a new one, rather than the merged change.
func TestEnsureMovesPastAMergedChange(t *testing.T) {
	e := newEnv(t)
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Commit("one")
	s := e.service(human)
	ctx := t.Context()
	first, _ := e.ensure(s, "")

	e.repo.Git("checkout", "-q", "main")
	e.repo.Git("merge", "-q", "--ff-only", "feature")
	e.repo.Git("checkout", "-q", "feature")
	next, _ := e.ensure(s, "")
	merged, err := e.store.ChangeBySeq(ctx, first.RepoID, first.Seq)
	if err != nil {
		t.Fatal(err)
	}
	if merged.State != store.ChangeMerged || next.Seq != 2 || next.State != store.ChangeOpen {
		t.Errorf("after merging: change 1 %s, opened change %d %s; want change 1 merged and change 2 open",
			merged.State, next.Seq, next.State)
	}
}

// A stacked branch's change moves onto its parent, then back onto main once the parent lands, and
// its threads follow.
func TestSetBase(t *testing.T) {
	e := newEnv(t)
	e.repo.Write("a.txt", "a\n")
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "parent")
	e.repo.Write("p.txt", "p\n")
	parent := e.repo.Commit("parent")
	e.repo.Git("checkout", "-q", "-b", "child")
	e.repo.Write("c.txt", "c\n")
	child := e.repo.Commit("child")
	s := e.service(human)
	ctx := t.Context()
	target, err := s.ParseTarget(ctx, "", "main")
	if err != nil {
		t.Fatal(err)
	}
	change, _, err := s.EnsureChange(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	tv, err := s.StartThread(ctx, change, review.NewThread{Scope: store.ScopeCommit, Commit: child, Path: "c.txt", StartLine: 1, Body: "c?"})
	if err != nil {
		t.Fatal(err)
	}

	moved, rev, err := s.SetBase(ctx, change, "parent")
	if err != nil {
		t.Fatal(err)
	}
	if moved.BaseBranch != "parent" || rev.BaseSHA != parent || rev.HeadSHA != child || rev.Seq != 2 {
		t.Errorf("onto parent: base %s, revision %d %s..%s; want parent, revision 2 %s..%s",
			moved.BaseBranch, rev.Seq, rev.BaseSHA, rev.HeadSHA, parent, child)
	}
	threads, err := s.Threads(ctx, moved, review.ThreadFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(threads) != 1 || threads[0].ID != tv.ID || threads[0].Outdated {
		t.Errorf("threads after moving the base = %+v, want the thread, current", threads)
	}
	for _, base := range []string{"child", "nope"} {
		if _, _, err := s.SetBase(ctx, moved, base); err == nil {
			t.Errorf("SetBase(%q) succeeded, want an error", base)
		}
	}
	// Moving onto the base it has is no move.
	if _, _, err := s.SetBase(ctx, moved, "parent"); err != nil {
		t.Fatal(err)
	}
	want := []store.Event{{Kind: store.EventBase, From: "main", To: "parent", How: store.ByHand, Author: human}}
	if diff := cmp.Diff(want, events(t, s, moved), ignoreEventIDs); diff != "" {
		t.Errorf("moves (-want +got):\n%s", diff)
	}
}

// Deleting a change takes everything on it, but a change with reviews needs force.
func TestDeleteChange(t *testing.T) {
	e := newEnv(t)
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Commit("one")
	s := e.service(human)
	ctx := t.Context()
	empty, _ := e.ensure(s, "")
	if err := s.DeleteChange(ctx, empty, false); err != nil {
		t.Fatalf("deleting a change with no reviews: %v", err)
	}
	reviewed, _ := e.ensure(s, "")
	if _, err := s.StartThread(ctx, reviewed, review.NewThread{Scope: store.ScopeChange, Body: "hm"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Submit(ctx, reviewed, store.VerdictComment, ""); err != nil {
		t.Fatal(err)
	}
	err := s.DeleteChange(ctx, reviewed, false)
	if want := "change #1 has 1 review and 1 thread; force deletes them with it"; err == nil || err.Error() != want {
		t.Errorf("deleting a reviewed change without force: %v, want %q", err, want)
	}
	if err := s.DeleteChange(ctx, reviewed, true); err != nil {
		t.Fatalf("deleting a reviewed change with force: %v", err)
	}
	changes, err := s.ListChanges(ctx)
	if err != nil || len(changes) != 0 {
		t.Errorf("changes after deleting both = %v, %v; want none", changes, err)
	}
}

// A new branch stacked on another is based on it, so only its own commits are reviewed.
func TestStackedBranchIsBasedOnItsParent(t *testing.T) {
	e := newEnv(t)
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "parent")
	e.repo.Commit("parent")
	e.repo.Git("checkout", "-q", "-b", "child")
	e.repo.Commit("child")
	s := e.service(human)
	got, err := s.ParseTarget(t.Context(), "", "")
	want := review.Target{Kind: store.KindBranch, Branch: "child", BaseBranch: "parent", Stacked: true}
	if err != nil || got != want {
		t.Errorf("ParseTarget = %+v, %v; want %+v", got, err, want)
	}
	// Given a base, gr uses it.
	got, err = s.ParseTarget(t.Context(), "", "main")
	want = review.Target{Kind: store.KindBranch, Branch: "child", BaseBranch: "main"}
	if err != nil || got != want {
		t.Errorf("ParseTarget with a base = %+v, %v; want %+v", got, err, want)
	}
}

// A branch cut from a stale local main, while the remote's main has moved on, is still reviewed
// from where it was cut: the merge base with the newer remote branch is the stale commit.
func TestBranchFromAStaleMain(t *testing.T) {
	e := newEnv(t)
	stale := e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "other")
	newer := e.repo.Commit("landed upstream")
	e.repo.Git("remote", "add", "work", "https://example.com/work.git")
	e.repo.Git("update-ref", "refs/remotes/work/main", newer)
	e.repo.Git("symbolic-ref", "refs/remotes/work/HEAD", "refs/remotes/work/main")
	e.repo.Git("checkout", "-q", "main")
	e.repo.Git("branch", "-q", "-D", "other")
	e.repo.Git("checkout", "-q", "-b", "feature")
	one := e.repo.Commit("one")
	change, rev := e.ensure(e.service(human), "")
	if change.BaseBranch != "work/main" || rev.BaseSHA != stale || rev.HeadSHA != one {
		t.Errorf("change on %s, revision %s..%s; want work/main, %s..%s", change.BaseBranch, rev.BaseSHA, rev.HeadSHA, stale, one)
	}
}

// staleMainEnv is a repository whose main tracks work/main, with a change on feature opened onto
// main while the two were at one commit. upstream moves work/main to a new commit and returns it,
// leaving main behind.
func staleMainEnv(t *testing.T) (e *env, s *review.Service, change store.Change, upstream func(string) string) {
	e = newEnv(t)
	e.repo.Commit("root")
	e.repo.Git("remote", "add", "work", "https://example.com/work.git")
	e.repo.Git("update-ref", "refs/remotes/work/main", "main")
	e.repo.Git("branch", "--set-upstream-to=work/main", "main")
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Commit("one")
	s = e.service(human)
	change, _ = e.ensure(s, "")
	if change.BaseBranch != "main" {
		t.Fatalf("change on %s; want main", change.BaseBranch)
	}
	upstream = func(message string) string {
		e.repo.Git("checkout", "-q", "--detach", "work/main")
		sha := e.repo.Commit(message)
		e.repo.Git("update-ref", "refs/remotes/work/main", sha)
		e.repo.Git("checkout", "-q", "feature")
		return sha
	}
	return e, s, change, upstream
}

// A branch rebased onto its base's upstream, while the local base is behind, is cut where it was
// rebased onto, not where the stale local base is.
func TestRebasedOntoTheBasesUpstream(t *testing.T) {
	e, s, change, upstream := staleMainEnv(t)
	newer := upstream("landed upstream")
	e.repo.Git("rebase", "-q", "work/main")
	head := strings.TrimSpace(e.repo.Git("rev-parse", "HEAD"))
	_, rev, err := s.Sync(t.Context(), change)
	if err != nil || rev.BaseSHA != newer || rev.HeadSHA != head {
		t.Errorf("Sync = %s..%s, %v; want %s..%s", rev.BaseSHA, rev.HeadSHA, err, newer, head)
	}
}

// A change merged upstream has landed though the local base has not been pulled.
func TestLandedOnTheBasesUpstream(t *testing.T) {
	e, s, change, _ := staleMainEnv(t)
	e.repo.Git("update-ref", "refs/remotes/work/main", "feature")
	got, _, err := s.Sync(t.Context(), change)
	if err != nil || got.State != store.ChangeMerged {
		t.Errorf("Sync = %s, %v; want merged", got.State, err)
	}
}

// A stacked branch whose parent landed upstream, rebased onto the default branch's upstream while
// the local parent is stale, is cut where it was rebased onto, not at the parent, and is on the
// default branch now.
func TestRebasedOffALandedParent(t *testing.T) {
	e, s, _, upstream := staleMainEnv(t)
	e.repo.Git("checkout", "-q", "-b", "child")
	e.repo.Commit("child")
	change, _ := e.ensure(s, "")
	if change.BaseBranch != "feature" {
		t.Fatalf("change on %s; want feature", change.BaseBranch)
	}
	newer := upstream("feature, landed")
	e.repo.Git("checkout", "-q", "child")
	e.repo.Git("rebase", "-q", "--onto", "work/main", "feature")
	head := strings.TrimSpace(e.repo.Git("rev-parse", "HEAD"))
	got, rev, err := s.Sync(t.Context(), change)
	if err != nil || got.BaseBranch != "work/main" || rev.BaseSHA != newer || rev.HeadSHA != head {
		t.Errorf("Sync = %s, %s..%s, %v; want work/main, %s..%s", got.BaseBranch, rev.BaseSHA, rev.HeadSHA, err, newer, head)
	}
	want := []store.Event{{Kind: store.EventBase, From: "feature", To: "work/main", How: store.Rebased, Author: human}}
	if diff := cmp.Diff(want, events(t, s, got), ignoreEventIDs); diff != "" {
		t.Errorf("events (-want +got):\n%s", diff)
	}
}

// A stacked branch whose parent landed and was deleted, rebased onto the default branch's
// upstream, is cut there and is on the default branch now, as its base is gone.
func TestRebasedOffADeletedParent(t *testing.T) {
	e, s, _, upstream := staleMainEnv(t)
	e.repo.Git("checkout", "-q", "-b", "child")
	e.repo.Commit("child")
	change, _ := e.ensure(s, "")
	if change.BaseBranch != "feature" {
		t.Fatalf("change on %s; want feature", change.BaseBranch)
	}
	newer := upstream("feature, landed")
	e.repo.Git("checkout", "-q", "child")
	e.repo.Git("rebase", "-q", "--onto", "work/main", "feature")
	e.repo.Git("branch", "-q", "-D", "feature")
	head := strings.TrimSpace(e.repo.Git("rev-parse", "HEAD"))
	got, rev, err := s.Sync(t.Context(), change)
	if err != nil || got.BaseBranch != "work/main" || rev.BaseSHA != newer || rev.HeadSHA != head {
		t.Errorf("Sync = %s, %s..%s, %v; want work/main, %s..%s", got.BaseBranch, rev.BaseSHA, rev.HeadSHA, err, newer, head)
	}
	want := []store.Event{{Kind: store.EventBase, From: "feature", To: "work/main", How: store.Rebased, Author: human}}
	if diff := cmp.Diff(want, events(t, s, got), ignoreEventIDs); diff != "" {
		t.Errorf("events (-want +got):\n%s", diff)
	}
}

// A stacked branch whose parent is rebased, while it is not, stays cut at the parent's old head,
// so the parent's old commits do not show up as its own, until it is rebased too.
func TestBaseRewritten(t *testing.T) {
	type cut struct {
		Seq       int
		Base      string
		Head      string
		Rewritten bool
	}
	setup := func(t *testing.T) (e *env, s *review.Service, change store.Change, parent, child string) {
		e = newEnv(t)
		e.repo.Write("a.txt", "a\n")
		e.repo.Commit("root")
		e.repo.Git("checkout", "-q", "-b", "parent")
		e.repo.Write("p.txt", "p\n")
		parent = e.repo.Commit("parent")
		e.repo.Git("checkout", "-q", "-b", "child")
		e.repo.Write("c.txt", "c\n")
		child = e.repo.Commit("child")
		s = e.service(human)
		change, _ = e.ensure(s, "")
		if change.BaseBranch != "parent" {
			t.Fatalf("change on %s; want parent", change.BaseBranch)
		}
		e.repo.Git("checkout", "-q", "main")
		e.repo.Write("m.txt", "m\n")
		e.repo.Commit("main moves")
		e.repo.Git("checkout", "-q", "parent")
		e.repo.Git("rebase", "-q", "main")
		e.repo.Git("checkout", "-q", "child")
		return e, s, change, parent, child
	}
	got := func(t *testing.T, s *review.Service, change store.Change, rev store.Revision) cut {
		t.Helper()
		rewritten, err := s.BaseRewritten(t.Context(), change, rev)
		if err != nil {
			t.Fatal(err)
		}
		return cut{
			Seq:       rev.Seq,
			Base:      rev.BaseSHA,
			Head:      rev.HeadSHA,
			Rewritten: rewritten,
		}
	}

	t.Run("held", func(t *testing.T) {
		e, s, change, parent, child := setup(t)
		_, rev, err := s.Sync(t.Context(), change)
		if err != nil {
			t.Fatal(err)
		}
		want := cut{
			Seq:       1,
			Base:      parent,
			Head:      child,
			Rewritten: true,
		}
		if diff := cmp.Diff(want, got(t, s, change, rev)); diff != "" {
			t.Errorf("after the parent's rebase (-want +got):\n%s", diff)
		}

		e.repo.Git("rebase", "-q", "--onto", "parent", parent, "child")
		_, rev, err = s.Sync(t.Context(), change)
		if err != nil {
			t.Fatal(err)
		}
		want = cut{
			Seq:  2,
			Base: strings.TrimSpace(e.repo.Git("rev-parse", "parent")),
			Head: strings.TrimSpace(e.repo.Git("rev-parse", "child")),
		}
		if diff := cmp.Diff(want, got(t, s, change, rev)); diff != "" {
			t.Errorf("after the child's rebase (-want +got):\n%s", diff)
		}
	})

	// Moving the base by hand is no rewrite: the change is cut at the new base.
	t.Run("moved", func(t *testing.T) {
		e, s, change, _, child := setup(t)
		moved, rev, err := s.SetBase(t.Context(), change, "main")
		if err != nil {
			t.Fatal(err)
		}
		want := cut{
			Seq:  2,
			Base: strings.TrimSpace(e.repo.Git("rev-parse", "main~1")),
			Head: child,
		}
		if diff := cmp.Diff(want, got(t, s, moved, rev)); diff != "" {
			t.Errorf("after moving onto main (-want +got):\n%s", diff)
		}
	})
}

// Moving a change onto its branch's new name drops a change opened there without reviews.
func TestSetBranch(t *testing.T) {
	e := newEnv(t)
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "poc")
	e.repo.Commit("one")
	s := e.service(human)
	ctx := t.Context()
	change, _ := e.ensure(s, "")
	if _, err := s.StartThread(ctx, change, review.NewThread{Scope: store.ScopeChange, Body: "hm"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Submit(ctx, change, store.VerdictComment, ""); err != nil {
		t.Fatal(err)
	}
	e.repo.Git("branch", "-m", "poc", "feature")
	if fresh, _ := e.ensure(s, ""); fresh.ID == change.ID {
		t.Fatal("the renamed branch found the old change before it was moved")
	}

	type listed struct {
		Seq    int
		Branch string
		Title  string
	}
	list := func() []listed {
		changes, err := s.ListChanges(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var out []listed
		for _, c := range changes {
			out = append(out, listed{Seq: c.Seq, Branch: c.Branch, Title: c.Title})
		}
		return out
	}
	moved, _, err := s.SetBranch(ctx, change, "feature", store.ByHand)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]listed{{Seq: 1, Branch: "feature", Title: "feature"}}, list()); diff != "" {
		t.Errorf("after moving #1 onto feature (-want +got):\n%s", diff)
	}

	// A change with reviews on the branch stays, and so does the one that would replace it.
	e.repo.Git("checkout", "-q", "-b", "other")
	other, _ := e.ensure(s, "")
	if _, err := s.Submit(ctx, other, store.VerdictComment, "fine"); err != nil {
		t.Fatal(err)
	}
	for _, branch := range []string{"other", "main", "nope"} {
		if _, _, err := s.SetBranch(ctx, moved, branch, store.ByHand); err == nil {
			t.Errorf("SetBranch(%q) succeeded, want an error", branch)
		}
	}
	want := []listed{{Seq: 2, Branch: "other", Title: "other"}, {Seq: 1, Branch: "feature", Title: "feature"}}
	if diff := cmp.Diff(want, list()); diff != "" {
		t.Errorf("after refused moves (-want +got):\n%s", diff)
	}
	// Only the move made is recorded.
	wantMoves := []store.Event{{Kind: store.EventBranch, From: "poc", To: "feature", How: store.ByHand, Author: human}}
	if diff := cmp.Diff(wantMoves, events(t, s, moved), ignoreEventIDs); diff != "" {
		t.Errorf("moves (-want +got):\n%s", diff)
	}
}

// ignoreEventIDs drops an event's generated fields.
var ignoreEventIDs = cmpopts.IgnoreFields(store.Event{}, "ID", "ChangeID", "CreatedAt")

func events(t *testing.T, s *review.Service, c store.Change) []store.Event {
	t.Helper()
	m, err := s.Events(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// A change follows its branch through git branch -m, and is only reported for git branch -c.
func TestFollowRename(t *testing.T) {
	e := newEnv(t)
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "poc")
	e.repo.Commit("one")
	s := e.service(human)
	ctx := t.Context()
	reviewed := func() store.Change {
		c, _ := e.ensure(s, "")
		if _, err := s.Submit(ctx, c, store.VerdictComment, "noted"); err != nil {
			t.Fatal(err)
		}
		return c
	}
	reviewed()

	type followed struct {
		OK     bool
		Seq    int
		Branch string
		From   string
		Kept   bool
	}
	follow := func(branch string) followed {
		t.Helper()
		r, ok, err := s.FollowRename(ctx, branch)
		if err != nil {
			t.Fatal(err)
		}
		return followed{OK: ok, Seq: r.Change.Seq, Branch: r.Change.Branch, From: r.From, Kept: r.Kept}
	}

	// Renamed twice, with a change opened on the new name meanwhile, which has no reviews.
	e.repo.Git("branch", "-m", "poc", "wip")
	e.repo.Git("branch", "-m", "wip", "feature")
	e.ensure(s, "")
	if diff := cmp.Diff(followed{OK: true, Seq: 1, Branch: "feature", From: "poc"}, follow("feature")); diff != "" {
		t.Errorf("after renames (-want +got):\n%s", diff)
	}
	c, _ := e.ensure(s, "")
	if c.Seq != 1 {
		t.Errorf("feature's change after following = #%d, want #1", c.Seq)
	}
	// Followed once, from the name it had to the one it has.
	want := []store.Event{{Kind: store.EventBranch, From: "poc", To: "feature", How: store.ByRename, Author: human}}
	if diff := cmp.Diff(want, events(t, s, c), ignoreEventIDs); diff != "" {
		t.Errorf("moves (-want +got):\n%s", diff)
	}
	// Its own change has reviews now, so there is nothing to follow.
	if diff := cmp.Diff(followed{}, follow("feature")); diff != "" {
		t.Errorf("a branch with its own reviewed change (-want +got):\n%s", diff)
	}

	// A copy is reported, and its change left on the branch it was copied from.
	e.repo.Git("branch", "-c", "feature", "copy")
	if diff := cmp.Diff(followed{OK: true, Seq: 1, Branch: "feature", From: "feature", Kept: true}, follow("copy")); diff != "" {
		t.Errorf("a copy (-want +got):\n%s", diff)
	}
	e.repo.Git("branch", "fresh")
	if diff := cmp.Diff(followed{}, follow("fresh")); diff != "" {
		t.Errorf("a branch never renamed (-want +got):\n%s", diff)
	}
}

// Abandoning and reopening a change are its events; setting the state it has is not.
func TestStateEvents(t *testing.T) {
	e := newEnv(t)
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Commit("one")
	s := e.service(human)
	ctx := t.Context()
	c, _ := e.ensure(s, "")
	for _, state := range []store.ChangeState{store.ChangeOpen, store.ChangeAbandoned, store.ChangeOpen} {
		if err := s.SetChangeState(ctx, c, state); err != nil {
			t.Fatal(err)
		}
		c.State = state
	}
	want := []store.Event{
		{Kind: store.EventState, From: "open", To: "abandoned", How: store.ByHand, Author: human},
		{Kind: store.EventState, From: "abandoned", To: "open", How: store.ByHand, Author: human},
	}
	if diff := cmp.Diff(want, events(t, s, c), ignoreEventIDs); diff != "" {
		t.Errorf("events (-want +got):\n%s", diff)
	}
}

// A branch reset onto its base after a squash merge of several commits has no commits, but gr
// cannot tell it landed: the change stays open, emptied, for the user to say.
func TestEmptiedBySquashMerge(t *testing.T) {
	e := newEnv(t)
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Write("a.txt", "a\n")
	e.repo.Commit("one")
	e.repo.Write("b.txt", "b\n")
	e.repo.Commit("two")
	s := e.service(human)
	ctx := t.Context()
	change, _ := e.ensure(s, "")
	e.repo.Git("checkout", "-q", "main")
	e.repo.Git("merge", "-q", "--squash", "feature")
	e.repo.Commit("one, squashed")
	e.repo.Git("checkout", "-q", "feature")
	e.repo.Git("reset", "-q", "--hard", "main")

	synced, latest, err := s.Sync(ctx, change)
	if err != nil {
		t.Fatal(err)
	}
	emptied, err := s.Emptied(ctx, synced, latest)
	if err != nil {
		t.Fatal(err)
	}
	type state struct {
		State    store.ChangeState
		Revision int
		Emptied  bool
	}
	if diff := cmp.Diff(state{State: store.ChangeOpen, Revision: 1, Emptied: true}, state{synced.State, latest.Seq, emptied}); diff != "" {
		t.Errorf("after the squash merge (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]store.Event(nil), events(t, s, synced), ignoreEventIDs); diff != "" {
		t.Errorf("events (-want +got):\n%s", diff)
	}
}

// A change whose commits landed is merged even when its branch moved on before gr looked: the new
// commits are a new change's, not a revision of the landed one.
func TestLandedThenMovedOn(t *testing.T) {
	e := newEnv(t)
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Commit("one")
	s := e.service(human)
	ctx := t.Context()
	change, _ := e.ensure(s, "")
	e.repo.Git("checkout", "-q", "main")
	e.repo.Git("merge", "-q", "--ff-only", "feature")
	e.repo.Git("checkout", "-q", "feature")
	two := e.repo.Commit("two")

	synced, latest, err := s.Sync(ctx, change)
	if err != nil {
		t.Fatal(err)
	}
	next, rev := e.ensure(s, "")
	type seen struct {
		State    store.ChangeState
		Revision int
		Next     int
		NextHead string
	}
	got := seen{State: synced.State, Revision: latest.Seq, Next: next.Seq, NextHead: rev.HeadSHA}
	if diff := cmp.Diff(seen{State: store.ChangeMerged, Revision: 1, Next: 2, NextHead: two}, got); diff != "" {
		t.Errorf("after landing and moving on (-want +got):\n%s", diff)
	}
}

// A change rebase merged onto its base, its commits copied there with new shas, has landed; one
// partly copied has not. A squash of one commit is a copy of it; a squash of several is not.
func TestRebaseMerged(t *testing.T) {
	run := func(t *testing.T, commits int, land func(e *env, shas []string)) store.ChangeState {
		e := newEnv(t)
		e.repo.Commit("root")
		e.repo.Git("checkout", "-q", "-b", "feature")
		var shas []string
		for i := range commits {
			e.repo.Write(fmt.Sprintf("f%d.txt", i), "content\n")
			shas = append(shas, e.repo.Commit(fmt.Sprintf("commit %d", i)))
		}
		s := e.service(human)
		change, _ := e.ensure(s, "")
		e.repo.Git("checkout", "-q", "main")
		land(e, shas)
		e.repo.Git("checkout", "-q", "feature")
		// gr change list's check, then a sync of the change itself, agree.
		listed, err := s.MarkLanded(t.Context(), []store.Change{change})
		if err != nil {
			t.Fatal(err)
		}
		synced, _, err := s.Sync(t.Context(), change)
		if err != nil {
			t.Fatal(err)
		}
		if listed[0].State != synced.State {
			t.Errorf("listed %s, synced %s", listed[0].State, synced.State)
		}
		return synced.State
	}
	cherryPick := func(e *env, shas []string) { e.repo.Git(append([]string{"cherry-pick"}, shas...)...) }
	squash := func(e *env, _ []string) {
		e.repo.Git("merge", "-q", "--squash", "feature")
		e.repo.Commit("squashed")
	}
	got := []store.ChangeState{
		run(t, 3, cherryPick),
		run(t, 3, func(e *env, shas []string) { cherryPick(e, shas[:2]) }),
		run(t, 1, squash),
		run(t, 3, squash),
	}
	want := []store.ChangeState{store.ChangeMerged, store.ChangeOpen, store.ChangeMerged, store.ChangeOpen}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("states: rebased, partly rebased, one squashed, several squashed (-want +got):\n%s", diff)
	}
}

// A reply on an addressed thread from someone other than who addressed it reopens it, published
// or, in a draft review, once that is submitted; whoever addressed it replying leaves it be.
func TestReplyReopensAddressed(t *testing.T) {
	e := newEnv(t)
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Commit("one")
	h, a := e.service(human), e.service(agent)
	ctx := t.Context()
	change, _ := e.ensure(h, "")
	var ids []string
	for _, body := range []string{"first", "second", "third"} {
		th, err := h.StartThread(ctx, change, review.NewThread{Scope: store.ScopeChange, Body: body})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, th.ID)
	}
	if _, err := h.Submit(ctx, change, store.VerdictRequestChanges, ""); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if err := a.SetThreadState(ctx, id, store.ThreadAddressed); err != nil {
			t.Fatal(err)
		}
	}
	reply := func(s *review.Service, id, body string, draft bool) {
		t.Helper()
		if _, err := s.Reply(ctx, change, id, body, draft); err != nil {
			t.Fatal(err)
		}
	}
	reply(h, ids[0], "not fixed", false)
	reply(a, ids[1], "see the commit", false)
	reply(h, ids[2], "still wrong", true)
	states := func() []store.ThreadState {
		var out []store.ThreadState
		for _, id := range ids {
			th, err := h.Store().GetThread(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, th.State)
		}
		return out
	}
	want := []store.ThreadState{store.ThreadOpen, store.ThreadAddressed, store.ThreadAddressed}
	if diff := cmp.Diff(want, states()); diff != "" {
		t.Errorf("after replies (-want +got):\n%s", diff)
	}
	if _, err := h.Submit(ctx, change, store.VerdictComment, ""); err != nil {
		t.Fatal(err)
	}
	want[2] = store.ThreadOpen
	if diff := cmp.Diff(want, states()); diff != "" {
		t.Errorf("after submitting the draft reply (-want +got):\n%s", diff)
	}
}

// Ignoring whitespace keeps a file whose changes are all whitespace, without hunks, where git's
// diff leaves it out, in a revision's diff, one file of it, and a commit's.
func TestDiffsIgnoringWhitespaceKeepEveryFile(t *testing.T) {
	e := newEnv(t)
	e.repo.Write("a.go", "a\n", "b.go", "b\n")
	base := e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Write("a.go", "  a\n", "b.go", "B\n")
	head := e.repo.Commit("indent a, change b")
	h := e.service(human)
	ctx := t.Context()
	_, rev := e.ensure(h, "")
	w := git.DiffOptions{IgnoreAllSpace: true}

	blob := func(rev, path string) string { return e.repo.Git("rev-parse", rev+":"+path) }
	a := git.FileDiff{
		OldPath: "a.go", NewPath: "a.go", Status: git.StatusModified, OldMode: "100644", NewMode: "100644",
		OldBlob: blob(base, "a.go"), NewBlob: blob(head, "a.go"), OnlyWhitespace: true,
	}
	b := git.FileDiff{
		OldPath: "b.go", NewPath: "b.go", Status: git.StatusModified, OldMode: "100644", NewMode: "100644",
		OldBlob: blob(base, "b.go"), NewBlob: blob(head, "b.go"), Added: 1, Deleted: 1,
		Hunks: []git.Hunk{{
			OldStart: 1, OldLines: 1, NewStart: 1, NewLines: 1,
			Lines: []git.Line{
				{Kind: git.LineDeleted, Text: "b", OldLine: 1},
				{Kind: git.LineAdded, Text: "B", NewLine: 1},
			},
		}},
	}

	files, err := h.RevisionFiles(ctx, rev, w)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]git.FileDiff{a, b}, files); diff != "" {
		t.Errorf("RevisionFiles -w mismatch (-want +got):\n%s", diff)
	}
	files, err = h.RevisionFile(ctx, rev, "a.go", w)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]git.FileDiff{a}, files); diff != "" {
		t.Errorf("RevisionFile -w mismatch (-want +got):\n%s", diff)
	}
	c, err := h.Git().ReadCommit(ctx, head)
	if err != nil {
		t.Fatal(err)
	}
	files, err = h.CommitFiles(ctx, c, w)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]git.FileDiff{review.CommitMessageFile(c), a, b}, files); diff != "" {
		t.Errorf("CommitFiles -w mismatch (-want +got):\n%s", diff)
	}
}

// A file with no extension carries its first line when its hunks do not show it, for its #! line.
func TestDiffFirstLine(t *testing.T) {
	e := newEnv(t)
	script := append([]string{"#!/bin/sh"}, gittest.Numbered(20)...)
	e.repo.Write("far", gittest.Lines(script...), "near", gittest.Lines(script...), "far.sh", gittest.Lines(script...))
	base := e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	changed := slices.Clone(script)
	changed[20] = "changed"
	near := slices.Clone(script)
	near[1] = "changed"
	e.repo.Write("far", gittest.Lines(changed...), "near", gittest.Lines(near...), "far.sh", gittest.Lines(changed...))
	head := e.repo.Commit("change")
	h := e.service(human)
	_, rev := e.ensure(h, "")

	g, err := git.Open(t.Context(), e.repo.Dir)
	if err != nil {
		t.Fatal(err)
	}
	want, err := g.Diff(t.Context(), base, head, git.DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want[0].FirstLine = "#!/bin/sh"
	files, err := h.RevisionFiles(t.Context(), rev, git.DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(want, files); diff != "" {
		t.Errorf("RevisionFiles mismatch (-want +got):\n%s", diff)
	}
}

// A change's tips are unchanged, by stat alone, until its branch or base moves.
func TestTipsUnchanged(t *testing.T) {
	e := newEnv(t)
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Commit("feature")
	s := e.service(human)
	change, _ := e.ensure(s, "feature")
	read := func() review.Tips {
		// Dated back, as refs written in the last moment cannot be told unchanged.
		old := time.Now().Add(-time.Hour)
		for _, path := range s.Tips(t.Context(), change).Files() {
			if err := os.Chtimes(path, old, old); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
		}
		return s.Tips(t.Context(), change)
	}
	var got []bool
	tips := read()
	got = append(got, tips.Unchanged())
	e.repo.Commit("more")
	got = append(got, tips.Unchanged())
	tips = read()
	e.repo.Git("update-ref", "refs/heads/main", "feature")
	got = append(got, tips.Unchanged())
	if diff := cmp.Diff([]bool{true, false, false}, got); diff != "" {
		t.Errorf("Unchanged after each step (-want +got):\n%s", diff)
	}
}
