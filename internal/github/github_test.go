package github_test

import (
	"os"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/chancez/gr/internal/github"
)

func at(hour, min int) time.Time { return time.Date(2026, 1, 2, hour, min, 0, 0, time.UTC) }

func TestParse(t *testing.T) {
	data, err := os.ReadFile("testdata/pr.json")
	if err != nil {
		t.Fatal(err)
	}
	got, err := github.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	head := "2222222222222222222222222222222222222222"
	old := "3333333333333333333333333333333333333333"
	hunk := "@@ -2,7 +2,7 @@\n line 2\n line 3\n line 4\n-line 5\n+changed 5"
	want := github.PullRequest{
		PR: github.PR{
			Owner:  "acme",
			Name:   "widgets",
			Number: 7,
		},
		URL:     "https://github.com/acme/widgets/pull/7",
		Title:   "Change line 5",
		State:   "OPEN",
		BaseRef: "main",
		HeadRef: "feature",
		BaseOID: "1111111111111111111111111111111111111111",
		HeadOID: head,
		Viewer:  "carol",
		Reviews: []github.Review{
			{ID: "PRR_alice", Author: "alice", State: github.ChangesRequested, Body: "Needs work.", Commit: head, SubmittedAt: at(10, 0)},
			{ID: "PRR_carol", Author: "carol", State: github.Commented, Commit: head, SubmittedAt: at(11, 0)},
			{ID: "PRR_bob", Author: "bob", State: github.Approved, Commit: head, SubmittedAt: at(12, 0)},
			{ID: "PRR_pending", Author: "carol", State: github.Pending, Commit: head},
		},
		Threads: []github.Thread{
			{
				ID: "PRRT_line", Resolved: true, ResolvedBy: "alice", Path: "a.go", Side: github.Right, Line: 5, CurrentLine: 5,
				Comments: []github.Comment{
					{ID: "PRRC_why", Author: "alice", Body: "Why change this?", CreatedAt: at(9, 58), DiffHunk: hunk, OriginalCommit: head, Review: "PRR_alice"},
					{ID: "PRRC_because", Author: "carol", Body: "To fix the bug.", CreatedAt: at(11, 0), DiffHunk: hunk, OriginalCommit: head, Review: "PRR_carol"},
					{ID: "PRRC_draft", Author: "carol", Body: "Not sent yet.", CreatedAt: at(13, 0), DiffHunk: hunk, OriginalCommit: head, Review: "PRR_pending"},
				},
			},
			{
				ID: "PRRT_file", Path: "b.go", Side: github.Right,
				Comments: []github.Comment{
					{ID: "PRRC_file", Author: "alice", Body: "Is this file needed?", CreatedAt: at(9, 59), DiffHunk: "@@ -0,0 +1,3 @@\n+b 1\n+b 2\n+b 3", OriginalCommit: head, Review: "PRR_alice"},
				},
			},
			{
				ID: "PRRT_gone", Path: "a.go", Side: github.Right, Line: 5,
				Comments: []github.Comment{
					{ID: "PRRC_typo", Author: "alice", Body: "Typo.", CreatedAt: at(9, 57), DiffHunk: "@@ -2,7 +2,7 @@\n line 2\n line 3\n line 4\n-line 5\n+chnaged 5", OriginalCommit: old, Review: "PRR_alice"},
				},
			},
			{
				ID: "PRRT_mapped", Path: "b.go", Side: github.Right, StartLine: 1, Line: 3, CurrentStartLine: 1, CurrentLine: 2,
				Comments: []github.Comment{
					{ID: "PRRC_split", Author: "alice", Body: "Split this up.", CreatedAt: time.Date(2026, 1, 2, 9, 59, 30, 0, time.UTC), DiffHunk: "@@ -0,0 +1,3 @@\n+x 1\n+x 2\n+x 3", OriginalCommit: old, Review: "PRR_alice"},
				},
			},
			{
				ID: "PRRT_left", Path: "a.go", Side: github.Left, Line: 5, CurrentLine: 5,
				Comments: []github.Comment{
					{ID: "PRRC_old", Author: "bob", Body: "The old line was fine too.", CreatedAt: at(12, 0), DiffHunk: "@@ -2,7 +2,7 @@\n line 2\n line 3\n line 4\n-line 5", OriginalCommit: head, Review: "PRR_bob"},
				},
			},
		},
		Comments: []github.IssueComment{
			{ID: "IC_ready", Author: "carol", Body: "Ready for another look.", CreatedAt: at(11, 30)},
			{ID: "IC_ghost", Author: "ghost", Body: "From a deleted account.", CreatedAt: at(11, 45)},
		},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("Parse mismatch (-want +got):\n%s", diff)
	}
}

func TestParseFailures(t *testing.T) {
	for _, tc := range []struct {
		name string
		data string
		want string
	}{
		{"errors", `{"errors": [{"message": "Bad credentials"}]}`, "github: Bad credentials"},
		{"no pull request", `{"data": {"repository": {"pullRequest": null}}}`, "github: no such pull request"},
		{"truncated", `{"data": {"repository": {"pullRequest": {"reviews": {"pageInfo": {"hasNextPage": true}}}}}}`, github.ErrTruncated.Error()},
		{"thread comments truncated", `{"data": {"repository": {"pullRequest": {"reviewThreads": {"nodes": [{"comments": {"pageInfo": {"hasNextPage": true}}}]}}}}}`, github.ErrTruncated.Error()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := github.Parse([]byte(tc.data))
			if err == nil || err.Error() != tc.want {
				t.Errorf("Parse error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestParseURL(t *testing.T) {
	got, err := github.ParseURL("https://github.com/acme/widgets/pull/7")
	if err != nil {
		t.Fatal(err)
	}
	if want := (github.PR{Owner: "acme", Name: "widgets", Number: 7}); got != want {
		t.Errorf("ParseURL = %v, want %v", got, want)
	}
	for _, bad := range []string{"https://github.com/acme/widgets", "https://github.com/acme/widgets/issues/7", "https://github.com/acme/widgets/pull/x"} {
		if _, err := github.ParseURL(bad); err == nil {
			t.Errorf("ParseURL(%q) succeeded", bad)
		}
	}
}

func TestThreadLines(t *testing.T) {
	hunk := "@@ -1,6 +1,6 @@\n a\n b\n-c\n+C\n d\n+e"
	for _, tc := range []struct {
		name   string
		thread github.Thread
		lines  []string
		before []string
		ok     bool
	}{
		{"right", github.Thread{Side: github.Right, Line: 5}, []string{"e"}, []string{"b", "C", "d"}, true},
		{"range", github.Thread{Side: github.Right, StartLine: 3, Line: 5}, []string{"C", "d", "e"}, []string{"a", "b"}, true},
		{"left", github.Thread{Side: github.Left, Line: 4}, []string{"d"}, []string{"a", "b", "c"}, true},
		{"file", github.Thread{Side: github.Right}, nil, nil, false},
		{"past the hunk", github.Thread{Side: github.Right, StartLine: 1, Line: 9}, nil, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.thread.Comments = []github.Comment{{DiffHunk: hunk}}
			lines, before, ok := tc.thread.Lines(3)
			if diff := cmp.Diff([]any{tc.lines, tc.before, tc.ok}, []any{lines, before, ok}); diff != "" {
				t.Errorf("Lines mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// GraphQL gives a bot's login without the "[bot]" GitHub shows it with.
func TestParseBot(t *testing.T) {
	got, err := github.Parse([]byte(`{"data": {"repository": {"pullRequest": {"comments": {"nodes": [
		{"id": "IC_1", "author": {"login": "github-actions", "__typename": "Bot"}, "body": "CI passed."}]}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	want := []github.IssueComment{{ID: "IC_1", Author: "github-actions[bot]", Body: "CI passed."}}
	if diff := cmp.Diff(want, got.Comments); diff != "" {
		t.Errorf("comments mismatch (-want +got):\n%s", diff)
	}
}
