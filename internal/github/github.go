// Package github reads a pull request's reviews and comments from GitHub, through the gh CLI.
package github

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// PR names a pull request.
type PR struct {
	Owner  string
	Name   string
	Number int
}

func (p PR) String() string { return fmt.Sprintf("%s/%s#%d", p.Owner, p.Name, p.Number) }

// ParseURL reads a pull request's URL, as https://github.com/owner/name/pull/123.
func ParseURL(s string) (PR, error) {
	u, err := url.Parse(s)
	if err != nil {
		return PR{}, err
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 4 || parts[2] != "pull" {
		return PR{}, fmt.Errorf("%s is not a pull request URL", s)
	}
	n, err := strconv.Atoi(parts[3])
	if err != nil {
		return PR{}, fmt.Errorf("%s is not a pull request URL", s)
	}
	return PR{Owner: parts[0], Name: parts[1], Number: n}, nil
}

// ReviewState is a review's state on GitHub.
type ReviewState string

const (
	Approved         ReviewState = "APPROVED"
	ChangesRequested ReviewState = "CHANGES_REQUESTED"
	Commented        ReviewState = "COMMENTED"
	Dismissed        ReviewState = "DISMISSED"
	// Pending is the viewer's own review, not yet submitted.
	Pending ReviewState = "PENDING"
)

// Side is a side of the pull request's diff.
type Side string

const (
	Left  Side = "LEFT"
	Right Side = "RIGHT"
)

// PullRequest is a pull request and its conversation.
type PullRequest struct {
	PR
	URL     string
	Title   string
	State   string
	BaseRef string
	HeadRef string
	BaseOID string
	HeadOID string
	// Viewer is who the pull request was read as.
	Viewer   string
	Reviews  []Review
	Threads  []Thread
	Comments []IssueComment
}

// Review is a submitted or pending review.
type Review struct {
	ID          string
	Author      string
	State       ReviewState
	Body        string
	Commit      string
	SubmittedAt time.Time
}

// Thread is a conversation on lines or a file of the pull request's diff.
type Thread struct {
	ID         string
	Resolved   bool
	ResolvedBy string
	Path       string
	Side       Side
	// StartLine and Line are the range on the side, in the file at the root comment's
	// OriginalCommit. StartLine is zero for one line, and both are zero for a whole file.
	StartLine int
	Line      int
	// CurrentStartLine and CurrentLine are where GitHub maps the range onto the pull request's
	// head, zero if it is outdated there.
	CurrentStartLine int
	CurrentLine      int
	Comments         []Comment
}

// Comment is a comment in a thread.
type Comment struct {
	ID        string
	Author    string
	Body      string
	CreatedAt time.Time
	// DiffHunk is the diff the comment was made on, ending at its last line.
	DiffHunk       string
	OriginalCommit string
	// Review is the review the comment was written in.
	Review string
}

// IssueComment is a comment on the pull request as a whole.
type IssueComment struct {
	ID        string
	Author    string
	Body      string
	CreatedAt time.Time
}

//go:embed pr.graphql
var query string

// Fetch reads a pull request through gh, returning GraphQL's response for Parse.
func Fetch(ctx context.Context, dir string, pr PR) ([]byte, error) {
	return gh(ctx, dir, "api", "graphql", "-F", "owner="+pr.Owner, "-F", "name="+pr.Name,
		"-F", "number="+strconv.Itoa(pr.Number), "-f", "query="+query)
}

// ErrNoPR is a branch with no pull request.
var ErrNoPR = errors.New("no pull request")

// Find looks up the pull request for a branch, a number, or a URL, as gh pr view does, in dir's
// repository.
func Find(ctx context.Context, dir, spec string) (PR, error) {
	out, err := gh(ctx, dir, "pr", "view", spec, "--json", "url", "--jq", ".url")
	if err != nil {
		if strings.Contains(err.Error(), "no pull requests found") {
			return PR{}, fmt.Errorf("%w for %s", ErrNoPR, spec)
		}
		return PR{}, err
	}
	return ParseURL(strings.TrimSpace(string(out)))
}

func gh(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, fmt.Errorf("gh %s: %s", args[0], msg)
		}
		return nil, fmt.Errorf("gh %s: %w", args[0], err)
	}
	return out, nil
}

type actor struct {
	Login    string `json:"login"`
	Typename string `json:"__typename"`
}

// login is who an actor is, as GitHub shows them: a bot with "[bot]" after its login, and a
// deleted account as ghost.
func login(a *actor) string {
	switch {
	case a == nil:
		return "ghost"
	case a.Typename == "Bot":
		return a.Login + "[bot]"
	}
	return a.Login
}

type oid struct {
	OID string `json:"oid"`
}

type pageInfo struct {
	HasNextPage bool `json:"hasNextPage"`
}

type response struct {
	Data struct {
		Viewer     actor `json:"viewer"`
		Repository struct {
			Owner       actor  `json:"owner"`
			Name        string `json:"name"`
			PullRequest *struct {
				Number      int    `json:"number"`
				URL         string `json:"url"`
				Title       string `json:"title"`
				State       string `json:"state"`
				BaseRefName string `json:"baseRefName"`
				HeadRefName string `json:"headRefName"`
				BaseRefOid  string `json:"baseRefOid"`
				HeadRefOid  string `json:"headRefOid"`
				Reviews     struct {
					PageInfo pageInfo `json:"pageInfo"`
					Nodes    []struct {
						ID          string    `json:"id"`
						Author      *actor    `json:"author"`
						State       string    `json:"state"`
						Body        string    `json:"body"`
						SubmittedAt time.Time `json:"submittedAt"`
						Commit      *oid      `json:"commit"`
					} `json:"nodes"`
				} `json:"reviews"`
				ReviewThreads struct {
					PageInfo pageInfo `json:"pageInfo"`
					Nodes    []struct {
						ID                string `json:"id"`
						IsResolved        bool   `json:"isResolved"`
						ResolvedBy        *actor `json:"resolvedBy"`
						Path              string `json:"path"`
						DiffSide          string `json:"diffSide"`
						Line              int    `json:"line"`
						StartLine         int    `json:"startLine"`
						OriginalLine      int    `json:"originalLine"`
						OriginalStartLine int    `json:"originalStartLine"`
						SubjectType       string `json:"subjectType"`
						Comments          struct {
							PageInfo pageInfo `json:"pageInfo"`
							Nodes    []struct {
								ID                string    `json:"id"`
								Author            *actor    `json:"author"`
								Body              string    `json:"body"`
								CreatedAt         time.Time `json:"createdAt"`
								DiffHunk          string    `json:"diffHunk"`
								OriginalCommit    *oid      `json:"originalCommit"`
								PullRequestReview *struct {
									ID string `json:"id"`
								} `json:"pullRequestReview"`
							} `json:"nodes"`
						} `json:"comments"`
					} `json:"nodes"`
				} `json:"reviewThreads"`
				Comments struct {
					PageInfo pageInfo `json:"pageInfo"`
					Nodes    []struct {
						ID        string    `json:"id"`
						Author    *actor    `json:"author"`
						Body      string    `json:"body"`
						CreatedAt time.Time `json:"createdAt"`
					} `json:"nodes"`
				} `json:"comments"`
			} `json:"pullRequest"`
		} `json:"repository"`
	} `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

// ErrTruncated is a pull request with more reviews, threads, or comments than one query reads.
var ErrTruncated = errors.New("more than 100 reviews, threads, or comments, which gr does not page through yet")

// Parse reads the response to Fetch's query.
func Parse(data []byte) (PullRequest, error) {
	var r response
	if err := json.Unmarshal(data, &r); err != nil {
		return PullRequest{}, fmt.Errorf("read pull request: %w", err)
	}
	if len(r.Errors) > 0 {
		return PullRequest{}, fmt.Errorf("github: %s", r.Errors[0].Message)
	}
	repo := r.Data.Repository
	p := repo.PullRequest
	if p == nil {
		return PullRequest{}, errors.New("github: no such pull request")
	}
	pr := PullRequest{
		PR: PR{
			Owner:  repo.Owner.Login,
			Name:   repo.Name,
			Number: p.Number,
		},
		URL:     p.URL,
		Title:   p.Title,
		State:   p.State,
		BaseRef: p.BaseRefName,
		HeadRef: p.HeadRefName,
		BaseOID: p.BaseRefOid,
		HeadOID: p.HeadRefOid,
		Viewer:  r.Data.Viewer.Login,
	}
	truncated := p.Reviews.PageInfo.HasNextPage || p.ReviewThreads.PageInfo.HasNextPage || p.Comments.PageInfo.HasNextPage
	for _, n := range p.Reviews.Nodes {
		rv := Review{
			ID:          n.ID,
			Author:      login(n.Author),
			State:       ReviewState(n.State),
			Body:        n.Body,
			SubmittedAt: n.SubmittedAt,
		}
		if n.Commit != nil {
			rv.Commit = n.Commit.OID
		}
		pr.Reviews = append(pr.Reviews, rv)
	}
	for _, n := range p.ReviewThreads.Nodes {
		truncated = truncated || n.Comments.PageInfo.HasNextPage
		t := Thread{
			ID:       n.ID,
			Resolved: n.IsResolved,
			Path:     n.Path,
			Side:     Side(n.DiffSide),
		}
		if n.ResolvedBy != nil {
			t.ResolvedBy = n.ResolvedBy.Login
		}
		if n.SubjectType != "FILE" {
			t.StartLine, t.Line = n.OriginalStartLine, n.OriginalLine
			t.CurrentStartLine, t.CurrentLine = n.StartLine, n.Line
		}
		for _, c := range n.Comments.Nodes {
			cm := Comment{
				ID:        c.ID,
				Author:    login(c.Author),
				Body:      c.Body,
				CreatedAt: c.CreatedAt,
				DiffHunk:  c.DiffHunk,
			}
			if c.OriginalCommit != nil {
				cm.OriginalCommit = c.OriginalCommit.OID
			}
			if c.PullRequestReview != nil {
				cm.Review = c.PullRequestReview.ID
			}
			t.Comments = append(t.Comments, cm)
		}
		pr.Threads = append(pr.Threads, t)
	}
	for _, n := range p.Comments.Nodes {
		pr.Comments = append(pr.Comments, IssueComment{
			ID:        n.ID,
			Author:    login(n.Author),
			Body:      n.Body,
			CreatedAt: n.CreatedAt,
		})
	}
	if truncated {
		return PullRequest{}, ErrTruncated
	}
	return pr, nil
}

// Lines is the content of a thread's lines on its side, and up to before lines leading up to them,
// read from the root comment's diff hunk. ok is false when the hunk does not hold them.
func (t Thread) Lines(before int) (lines, context []string, ok bool) {
	if t.Line == 0 || len(t.Comments) == 0 {
		return nil, nil, false
	}
	var side []string
	skip := byte('-')
	if t.Side == Left {
		skip = '+'
	}
	for _, l := range strings.Split(strings.TrimSuffix(t.Comments[0].DiffHunk, "\n"), "\n") {
		if l == "" {
			side = append(side, "")
			continue
		}
		switch l[0] {
		case '@', '\\', skip:
			continue
		}
		side = append(side, l[1:])
	}
	n := 1
	if t.StartLine != 0 {
		n = t.Line - t.StartLine + 1
	}
	if n < 1 || n > len(side) {
		return nil, nil, false
	}
	end := len(side)
	return side[end-n:], side[max(0, end-n-before) : end-n], true
}
