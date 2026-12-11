package review_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/chancez/gr/internal/anchor"
	"github.com/chancez/gr/internal/github"
	"github.com/chancez/gr/internal/gittest"
	"github.com/chancez/gr/internal/review"
	"github.com/chancez/gr/internal/store"
)

// asOf is the pull request as it was at t: what was submitted or written by then, with resolved
// the threads resolved by then.
func asOf(pr github.PullRequest, t time.Time, resolved ...string) github.PullRequest {
	pr.Reviews = slices.DeleteFunc(slices.Clone(pr.Reviews), func(r github.Review) bool {
		return r.SubmittedAt.After(t)
	})
	var threads []github.Thread
	for _, th := range pr.Threads {
		th.Comments = slices.DeleteFunc(slices.Clone(th.Comments), func(c github.Comment) bool {
			return c.CreatedAt.After(t)
		})
		th.Resolved = slices.Contains(resolved, th.ID)
		if !th.Resolved {
			th.ResolvedBy = ""
		}
		if len(th.Comments) > 0 {
			threads = append(threads, th)
		}
	}
	pr.Threads = threads
	pr.Comments = slices.DeleteFunc(slices.Clone(pr.Comments), func(c github.IssueComment) bool {
		return c.CreatedAt.After(t)
	})
	return pr
}

func TestPullGitHub(t *testing.T) {
	e := newEnv(t)
	e.repo.Write("a.go", gittest.Lines(gittest.Numbered(10)...))
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	lines := gittest.Numbered(10)
	lines[4] = "changed 5"
	e.repo.Write("a.go", gittest.Lines(lines...), "b.go", gittest.Lines("b 1", "b 2", "b 3"))
	head := e.repo.Commit("change line 5")
	h := e.service(human)
	ctx := t.Context()
	change, _ := e.ensure(h, "")

	data, err := os.ReadFile("../github/testdata/pr.json")
	if err != nil {
		t.Fatal(err)
	}
	full, err := github.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	full.HeadOID = head
	day := func(hour, min int) time.Time { return time.Date(2026, 1, 2, hour, min, 0, 0, time.UTC) }
	alice, bob, carol := review.GitHubAuthor("alice"), review.GitHubAuthor("bob"), review.GitHubAuthor("carol")

	pull := func(pr github.PullRequest, want review.Pulled) {
		t.Helper()
		got, err := h.PullGitHub(ctx, change, pr)
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("PullGitHub mismatch (-want +got):\n%s", diff)
		}
	}
	ignore := cmp.Options{
		cmpopts.IgnoreFields(store.Thread{}, "ID", "ChangeID", "RevisionID", "ReviewID", "UpdatedAt", "StateAt"),
		cmpopts.IgnoreFields(store.Location{}, "RevisionID", "BlobSHA"),
		cmpopts.IgnoreFields(store.Comment{}, "ID", "ThreadID", "ReviewID", "UpdatedAt"),
	}
	threads := func(want []review.ThreadView) {
		t.Helper()
		got, err := h.Threads(ctx, change, review.ThreadFilter{})
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(want, got, ignore); diff != "" {
			t.Errorf("Threads mismatch (-want +got):\n%s", diff)
		}
	}
	ignoreReview := cmpopts.IgnoreFields(store.Review{}, "ID", "ChangeID", "RevisionID", "UpdatedAt")
	reviews := func(want []store.Review) {
		t.Helper()
		got, err := h.Reviews(ctx, change)
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(want, got, ignoreReview); diff != "" {
			t.Errorf("Reviews mismatch (-want +got):\n%s", diff)
		}
	}

	// Before anyone has reviewed, there is nothing to pull.
	pull(asOf(full, day(9, 0)), review.Pulled{})
	threads([]review.ThreadView{})

	// The first review: lines since changed, a line, a whole file, and lines GitHub mapped onto
	// the head through a change to them, numbered in the order they were written.
	pull(asOf(full, day(10, 0)), review.Pulled{Reviews: 1, Threads: 4, Comments: 4, Outdated: 1})
	line := review.ThreadView{
		Thread: store.Thread{
			Seq: 2, State: store.ThreadOpen, CreatedAt: day(9, 58),
			Location: store.Location{
				Scope: store.ScopeDiff,
				Anchor: anchor.Anchor{
					Path: "a.go", Side: anchor.SideNew, StartLine: 5, EndLine: 5, Lines: []string{"changed 5"},
					Before: []string{"line 2", "line 3", "line 4"}, After: []string{"line 6", "line 7", "line 8"},
				},
			},
		},
		Comments: []store.Comment{{Author: alice, Body: "Why change this?", CreatedAt: day(9, 58)}},
	}
	file := review.ThreadView{
		Thread: store.Thread{
			Seq: 3, State: store.ThreadOpen, CreatedAt: day(9, 59),
			Location: store.Location{
				Scope:  store.ScopeDiff,
				Anchor: anchor.Anchor{Path: "b.go", Side: anchor.SideNew},
			},
		},
		Comments: []store.Comment{{Author: alice, Body: "Is this file needed?", CreatedAt: day(9, 59)}},
	}
	gone := review.ThreadView{
		Thread: store.Thread{
			Seq: 1, State: store.ThreadOpen, Outdated: true, CreatedAt: day(9, 57),
			Location: store.Location{
				Scope: store.ScopeDiff,
				Anchor: anchor.Anchor{
					Path: "a.go", Side: anchor.SideNew, StartLine: 5, EndLine: 5, Lines: []string{"chnaged 5"},
					Before: []string{"line 2", "line 3", "line 4"},
				},
			},
		},
		Comments: []store.Comment{{Author: alice, Body: "Typo.", CreatedAt: day(9, 57)}},
	}
	split := time.Date(2026, 1, 2, 9, 59, 30, 0, time.UTC)
	mapped := review.ThreadView{
		Thread: store.Thread{
			Seq: 4, State: store.ThreadOpen, CreatedAt: split,
			Location: store.Location{
				Scope: store.ScopeDiff,
				Anchor: anchor.Anchor{
					Path: "b.go", Side: anchor.SideNew, StartLine: 1, EndLine: 2, Lines: []string{"b 1", "b 2"},
					After: []string{"b 3"},
				},
			},
		},
		Comments: []store.Comment{{Author: alice, Body: "Split this up.", CreatedAt: split}},
	}
	summary := review.ThreadView{
		Thread: store.Thread{
			Seq: -1, State: store.ThreadOpen, Summary: true, CreatedAt: day(10, 0),
			Location: store.Location{Scope: store.ScopeChange},
		},
		Comments: []store.Comment{{Author: alice, Body: "Needs work.", CreatedAt: day(10, 0)}},
	}
	threads([]review.ThreadView{summary, gone, line, file, mapped})
	aliceReview := store.Review{Seq: 1, Author: alice, State: store.ReviewSubmitted, Verdict: store.VerdictRequestChanges,
		Body: "Needs work.", CreatedAt: day(10, 0), SubmittedAt: day(10, 0)}
	reviews([]store.Review{aliceReview})

	// Pulling the same again changes nothing.
	pull(asOf(full, day(10, 0)), review.Pulled{})

	// A reply in a review of its own, a comment on the pull request, an approval with a comment on
	// the old side, and the first thread resolved. The viewer's pending review is not pulled.
	pull(asOf(full, day(14, 0), "PRRT_line"), review.Pulled{Reviews: 2, Threads: 3, Comments: 4, Resolved: 1})
	line.State, line.StateBy = store.ThreadResolved, alice
	line.Comments = append(line.Comments, store.Comment{Author: carol, Body: "To fix the bug.", CreatedAt: day(11, 0)})
	left := review.ThreadView{
		Thread: store.Thread{
			Seq: 7, State: store.ThreadOpen, CreatedAt: day(12, 0),
			Location: store.Location{
				Scope: store.ScopeDiff,
				Anchor: anchor.Anchor{
					Path: "a.go", Side: anchor.SideOld, StartLine: 5, EndLine: 5, Lines: []string{"line 5"},
					Before: []string{"line 2", "line 3", "line 4"}, After: []string{"line 6", "line 7", "line 8"},
				},
			},
		},
		Comments: []store.Comment{{Author: bob, Body: "The old line was fine too.", CreatedAt: day(12, 0)}},
	}
	ready := review.ThreadView{
		Thread: store.Thread{
			Seq: 5, State: store.ThreadOpen, CreatedAt: day(11, 30),
			Location: store.Location{Scope: store.ScopeChange},
		},
		Comments: []store.Comment{{Author: carol, Body: "Ready for another look.", CreatedAt: day(11, 30)}},
	}
	ghost := review.ThreadView{
		Thread: store.Thread{
			Seq: 6, State: store.ThreadOpen, CreatedAt: day(11, 45),
			Location: store.Location{Scope: store.ScopeChange},
		},
		Comments: []store.Comment{{Author: review.GitHubAuthor("ghost"), Body: "From a deleted account.", CreatedAt: day(11, 45)}},
	}
	threads([]review.ThreadView{summary, gone, line, file, mapped, ready, ghost, left})
	reviews([]store.Review{
		aliceReview,
		{Seq: 2, Author: carol, State: store.ReviewSubmitted, Verdict: store.VerdictComment, CreatedAt: day(11, 0), SubmittedAt: day(11, 0)},
		{Seq: 3, Author: bob, State: store.ReviewSubmitted, Verdict: store.VerdictApprove, CreatedAt: day(12, 0), SubmittedAt: day(12, 0)},
		{Seq: 4, Author: carol, State: store.ReviewSubmitted, Verdict: store.VerdictComment, CreatedAt: day(11, 30), SubmittedAt: day(11, 30)},
		{Seq: 5, Author: review.GitHubAuthor("ghost"), State: store.ReviewSubmitted, Verdict: store.VerdictComment, CreatedAt: day(11, 45), SubmittedAt: day(11, 45)},
	})

	// A state set here stays until the thread's state moves on GitHub.
	if err := h.SetThreadState(ctx, threadID(t, h, change, "3"), store.ThreadAddressed); err != nil {
		t.Fatal(err)
	}
	pull(asOf(full, day(14, 0), "PRRT_line"), review.Pulled{})
	file.State, file.StateBy = store.ThreadAddressed, human

	// The first thread reopened on GitHub, and a comment and the summary edited there.
	edited := asOf(full, day(14, 0))
	edited.Reviews[0].Body = "Needs more work."
	edited.Threads[0].Comments[0].Body = "Why change this line?"
	pull(edited, review.Pulled{Edited: 2, Reopened: 1})
	line.State, line.StateBy = store.ThreadOpen, store.Author{}
	line.Comments[0].Body = "Why change this line?"
	summary.Comments[0].Body = "Needs more work."
	threads([]review.ThreadView{summary, gone, line, file, mapped, ready, ghost, left})
}

func threadID(t *testing.T, s *review.Service, change store.Change, ref string) string {
	t.Helper()
	v, err := s.ThreadByRef(t.Context(), change, ref)
	if err != nil {
		t.Fatal(err)
	}
	return v.ID
}

func TestMatchLogin(t *testing.T) {
	for _, tc := range []struct {
		pattern, login string
		want           bool
	}{
		{"*[bot]", "github-actions[bot]", true},
		{"*[bot]", "robot", false},
		{"Dependabot*", "dependabot[bot]", true},
		{"*bot*", "my-bot-1", true},
		{"alice", "ALICE", true},
		{"alice", "alice2", false},
		{"a*a", "a", false},
		{"a*b*c", "aXbYc", true},
		{"a*b*c", "aXcYb", false},
	} {
		if got := review.MatchLogin(tc.pattern, tc.login); got != tc.want {
			t.Errorf("MatchLogin(%q, %q) = %v, want %v", tc.pattern, tc.login, got, tc.want)
		}
	}
}

// An author the config skips is not pulled, and what was pulled of theirs is removed, to come back
// once they are not skipped.
func TestPullGitHubSkipsAuthors(t *testing.T) {
	e := newEnv(t)
	e.repo.Write("a.go", gittest.Lines(gittest.Numbered(10)...))
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Write("a.go", gittest.Lines(append(gittest.Numbered(4), "changed 5")...))
	e.repo.Commit("change line 5")
	h := e.service(human)
	ctx := t.Context()
	change, _ := e.ensure(h, "")
	data, err := os.ReadFile("../github/testdata/pr.json")
	if err != nil {
		t.Fatal(err)
	}
	pr, err := github.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(e.repo.Dir, ".git", "info", "gr.toml")
	skip := func(config string) {
		t.Helper()
		if err := os.WriteFile(own, []byte(config), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	pull := func(want review.Pulled) {
		t.Helper()
		got, err := h.PullGitHub(ctx, change, pr)
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("PullGitHub mismatch (-want +got):\n%s", diff)
		}
	}
	authors := func(want []string) {
		t.Helper()
		threads, err := h.Threads(ctx, change, review.ThreadFilter{})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, th := range threads {
			for _, c := range th.Comments {
				got = append(got, c.Author.Name)
			}
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("comment authors mismatch (-want +got):\n%s", diff)
		}
	}

	skip("[github]\nskip_authors = [\"BOB\", \"carol\"]\n")
	pull(review.Pulled{Reviews: 1, Threads: 5, Comments: 5, Outdated: 3})
	authors([]string{"alice", "alice", "alice", "alice", "alice", "ghost"})

	// Skipping carol no more brings hers in; skipping ghost removes theirs.
	skip("[github]\nskip_authors = [\"bob\", \"gh*\"]\n")
	pull(review.Pulled{Reviews: 1, Threads: 1, Comments: 2, Removed: 1})
	authors([]string{"alice", "alice", "alice", "carol", "alice", "alice", "carol"})

	// Skipping alice removes her review, with its summary and the threads she started, replies
	// and all.
	skip("[github]\nskip_authors = [\"bob\", \"gh*\", \"alice\"]\n")
	pull(review.Pulled{Removed: 5})
	authors([]string{"carol"})

	// An author skipped since the last pull is removed without pulling, as a change is opened.
	skip("[github]\nskip_authors = [\"bob\", \"gh*\", \"alice\", \"carol\"]\n")
	removed, err := h.PruneGitHub(ctx, change)
	if err != nil {
		t.Fatal(err)
	}
	if removed != 1 {
		t.Errorf("PruneGitHub removed %d comments, want 1", removed)
	}
	authors(nil)
}
