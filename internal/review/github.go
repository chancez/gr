package review

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/chancez/gr/internal/anchor"
	"github.com/chancez/gr/internal/github"
	"github.com/chancez/gr/internal/store"
)

// GitHubAuthor is who a GitHub account is in gr.
func GitHubAuthor(login string) store.Author {
	return store.Author{Name: login, Email: login + "@users.noreply.github.com"}
}

// Pulled counts what PullGitHub changed.
type Pulled struct {
	Reviews  int `json:"reviews"`
	Threads  int `json:"threads"`
	Comments int `json:"comments"`
	// Outdated is how many of the new threads' lines are not in the change's latest revision.
	Outdated int `json:"outdated"`
	Edited   int `json:"edited"`
	Resolved int `json:"resolved"`
	Reopened int `json:"reopened"`
	// Removed is how many comments pulled before were removed, as their authors are skipped now.
	Removed int `json:"removed"`
}

// String says what a pull changed, as "2 reviews, 3 threads, 4 comments (1 outdated), 1 resolved".
func (p Pulled) String() string {
	s := fmt.Sprintf("%s, %s, %s", plural(p.Reviews, "review", "reviews"), plural(p.Threads, "thread", "threads"), plural(p.Comments, "comment", "comments"))
	if p.Outdated > 0 {
		s += fmt.Sprintf(" (%d outdated)", p.Outdated)
	}
	for _, x := range []struct {
		n    int
		what string
	}{{p.Edited, "edited"}, {p.Resolved, "resolved"}, {p.Reopened, "reopened"}, {p.Removed, "removed"}} {
		if x.n > 0 {
			s += fmt.Sprintf(", %d %s", x.n, x.what)
		}
	}
	return s
}

// PullGitHub brings a pull request's submitted reviews, threads, and comments into a change, and
// records the change as the pull request's. Pulling again adds what is new, takes edits, and
// resolves or reopens a thread that was resolved or reopened on GitHub since. What the config's
// github.skip_authors match is left out, and removed if it was pulled before. A new thread is
// placed by its lines' content, as re-anchoring does, on the latest revision, and is outdated if
// they are not there.
func (s *Service) PullGitHub(ctx context.Context, change store.Change, pr github.PullRequest) (Pulled, error) {
	for range syncAttempts {
		p, err := s.pullGitHub(ctx, change, pr)
		if !errors.Is(err, errStale) {
			return p, err
		}
		slog.Info("a new revision was recorded while pulling from github, pulling again", "change", change.Seq)
	}
	return Pulled{}, fmt.Errorf("pull %s into change #%d: %w", pr.PR, change.Seq, errStale)
}

// gitHubSkip reports whether the config's github.skip_authors skip a GitHub login.
func (s *Service) gitHubSkip(ctx context.Context) (func(login string) bool, error) {
	cfg, err := s.Config(ctx)
	if err != nil {
		return nil, err
	}
	return func(login string) bool {
		return slices.ContainsFunc(cfg.GitHub.SkipAuthors, func(p string) bool { return matchLogin(p, login) })
	}, nil
}

// PruneGitHub removes what a change pulled from GitHub by authors the config skips now, as the
// next pull would, without reaching GitHub, so an edit to the config applies on opening the
// change. It returns how many comments it removed.
func (s *Service) PruneGitHub(ctx context.Context, change store.Change) (int, error) {
	skip, err := s.gitHubSkip(ctx)
	if err != nil {
		return 0, err
	}
	removed := 0
	err = s.store.Tx(ctx, func(tx *store.Tx) error {
		removed = 0
		reviews, err := tx.GitHubReviews(ctx, change.ID)
		if err != nil {
			return err
		}
		g := gitHubPull{tx: tx, pulled: &Pulled{}}
		for _, r := range reviews {
			if !skip(r.Author.Name) {
				continue
			}
			if err := g.removeReview(ctx, r.ID); err != nil {
				return err
			}
		}
		removed = g.pulled.Removed
		return nil
	})
	if removed > 0 {
		slog.Info("removed what skipped github authors wrote", "change", change.Seq, "comments", removed)
	}
	return removed, err
}

// placed is where a new thread goes, worked out before the write transaction as it runs git.
type placed struct {
	loc      store.Location
	outdated bool
}

func (s *Service) pullGitHub(ctx context.Context, change store.Change, pr github.PullRequest) (Pulled, error) {
	skip, err := s.gitHubSkip(ctx)
	if err != nil {
		return Pulled{}, err
	}
	rev, err := s.store.LatestRevision(ctx, change.ID)
	if err != nil {
		return Pulled{}, err
	}
	links, err := s.store.GitHubLinks(ctx, change.ID)
	if err != nil {
		return Pulled{}, err
	}
	r, err := s.newReanchorer(ctx, rev.BaseSHA, rev.HeadSHA)
	if err != nil {
		return Pulled{}, err
	}
	places := map[string]placed{}
	for _, t := range pr.Threads {
		if _, ok := links.Threads[t.ID]; ok || len(t.Comments) == 0 || skip(t.Comments[0].Author) {
			continue
		}
		if places[t.ID], err = s.placeGitHubThread(ctx, r, rev, pr.HeadOID, t); err != nil {
			return Pulled{}, err
		}
	}

	var p Pulled
	err = s.store.Tx(ctx, func(tx *store.Tx) error {
		p = Pulled{}
		latest, err := tx.LatestRevision(ctx, change.ID)
		if err != nil {
			return err
		}
		if latest.ID != rev.ID {
			return errStale
		}
		// Another pull may have run since links were read.
		if links, err = tx.GitHubLinks(ctx, change.ID); err != nil {
			return err
		}
		pull := gitHubPull{s: s, tx: tx, change: change, rev: rev, links: links, places: places, skip: skip, pulled: &p}
		if err := pull.reviews(ctx, pr.Reviews); err != nil {
			return err
		}
		// Threads and comments on the pull request are numbered in the order they were made.
		type conversation struct {
			at   time.Time
			pull func() error
		}
		var convs []conversation
		for _, t := range pr.Threads {
			if len(t.Comments) > 0 {
				convs = append(convs, conversation{t.Comments[0].CreatedAt, func() error { return pull.thread(ctx, t) }})
			}
		}
		for _, c := range pr.Comments {
			convs = append(convs, conversation{c.CreatedAt, func() error { return pull.issueComment(ctx, c) }})
		}
		slices.SortStableFunc(convs, func(a, b conversation) int { return a.at.Compare(b.at) })
		for _, c := range convs {
			if err := c.pull(); err != nil {
				return err
			}
		}
		return tx.SetGitHubPR(ctx, store.GitHubPR{ChangeID: change.ID, Owner: pr.Owner, Name: pr.Name,
			Number: pr.Number, URL: pr.URL})
	})
	if err != nil {
		return Pulled{}, err
	}
	slog.Info("pulled from github", "change", change.Seq, "pr", pr.PR.String(), "reviews", p.Reviews,
		"threads", p.Threads, "comments", p.Comments, "edited", p.Edited)
	return p, nil
}

// placeGitHubThread finds a GitHub thread's lines in the revision, from the diff hunk its first
// comment was made on. Lines it cannot find there, when the revision is the pull request's head,
// go where GitHub has them, as it maps a range through edits around and within it.
func (s *Service) placeGitHubThread(ctx context.Context, r *reanchorer, rev store.Revision, head string, t github.Thread) (placed, error) {
	side := anchor.SideNew
	if t.Side == github.Left {
		side = anchor.SideOld
	}
	loc := store.Location{Scope: store.ScopeDiff, RevisionID: rev.ID, Anchor: anchor.Anchor{Path: t.Path, Side: side}}
	if t.Line != 0 {
		lines, before, ok := t.Lines(anchor.ContextLines)
		if !ok {
			return placed{loc: loc, outdated: true}, nil
		}
		loc.StartLine, loc.EndLine = t.Line-len(lines)+1, t.Line
		loc.Lines, loc.Before = lines, before
	}
	moved, ok, _, err := r.locate(ctx, loc)
	if err != nil {
		return placed{}, err
	}
	if ok {
		moved.RevisionID = rev.ID
		return placed{loc: moved}, nil
	}
	if t.CurrentLine != 0 && head == rev.HeadSHA {
		current, err := s.locationFor(ctx, rev, NewThread{Scope: store.ScopeDiff, Path: t.Path, Side: side,
			StartLine: cmp.Or(t.CurrentStartLine, t.CurrentLine), EndLine: t.CurrentLine})
		if err == nil {
			return placed{loc: current}, nil
		}
		slog.Info("github's lines for a thread are not in the diff", "path", t.Path, "line", t.CurrentLine, "err", err)
	}
	return placed{loc: loc, outdated: true}, nil
}

// gitHubPull writes one pull request into a change, inside the write transaction.
type gitHubPull struct {
	s      *Service
	tx     *store.Tx
	change store.Change
	rev    store.Revision
	links  store.GitHubLinks
	places map[string]placed
	// skip is whether an author's reviews and comments are left out.
	skip   func(login string) bool
	pulled *Pulled
}

var gitHubVerdicts = map[github.ReviewState]store.Verdict{
	github.Approved:         store.VerdictApprove,
	github.ChangesRequested: store.VerdictRequestChanges,
	github.Commented:        store.VerdictComment,
	// A dismissed review's verdict no longer counts, and GitHub does not say what it was.
	github.Dismissed: store.VerdictComment,
}

func (g *gitHubPull) reviews(ctx context.Context, reviews []github.Review) error {
	revs, err := g.tx.ListRevisions(ctx, g.change.ID)
	if err != nil {
		return err
	}
	byHead := map[string]string{}
	for _, r := range revs {
		byHead[r.HeadSHA] = r.ID
	}
	removed := false
	for _, gr := range reviews {
		verdict, ok := gitHubVerdicts[gr.State]
		if !ok {
			// A pending review is the viewer's own, not submitted yet.
			continue
		}
		if g.skip(gr.Author) {
			if id, ok := g.links.Reviews[gr.ID]; ok {
				if err := g.removeReview(ctx, id); err != nil {
					return err
				}
				removed = true
			}
			continue
		}
		if id, ok := g.links.Reviews[gr.ID]; ok {
			if err := g.editSummary(ctx, id, gr.Body); err != nil {
				return err
			}
			continue
		}
		revID, ok := byHead[gr.Commit]
		if !ok {
			revID = g.rev.ID
		}
		r, err := g.tx.ImportReview(ctx, store.Review{ChangeID: g.change.ID, RevisionID: revID,
			Author: GitHubAuthor(gr.Author), Verdict: verdict, Body: gr.Body, SubmittedAt: gr.SubmittedAt})
		if err != nil {
			return err
		}
		if err := g.tx.LinkGitHubReview(ctx, g.change.ID, gr.ID, r.ID); err != nil {
			return err
		}
		if strings.TrimSpace(gr.Body) != "" {
			if _, err := g.tx.CreateSummaryThread(ctx, r); err != nil {
				return err
			}
		}
		g.links.Reviews[gr.ID] = r.ID
		g.pulled.Reviews++
	}
	if removed {
		// Its threads and comments went with it, and their links.
		g.links, err = g.tx.GitHubLinks(ctx, g.change.ID)
	}
	return err
}

// removeReview removes a pulled review, with the threads it started and the comments in it.
func (g *gitHubPull) removeReview(ctx context.Context, id string) error {
	n, err := g.tx.CountReviewComments(ctx, id)
	if err != nil {
		return err
	}
	g.pulled.Removed += n
	return g.tx.DeleteReview(ctx, id)
}

// matchLogin reports whether a GitHub login matches pattern, in which * matches any run of
// characters, ignoring case.
func matchLogin(pattern, login string) bool {
	pattern, login = strings.ToLower(pattern), strings.ToLower(login)
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == login
	}
	if !strings.HasPrefix(login, parts[0]) {
		return false
	}
	login = login[len(parts[0]):]
	last := parts[len(parts)-1]
	for _, part := range parts[1 : len(parts)-1] {
		i := strings.Index(login, part)
		if i < 0 {
			return false
		}
		login = login[i+len(part):]
	}
	return strings.HasSuffix(login, last) && len(login) >= len(last)
}

// editSummary takes an edit to a pulled review's summary.
func (g *gitHubPull) editSummary(ctx context.Context, reviewID, body string) error {
	r, err := g.tx.GetReview(ctx, reviewID)
	if err != nil || r.Body == body {
		return err
	}
	if err := g.tx.SetSubmittedReviewBody(ctx, reviewID, body); err != nil {
		return err
	}
	g.pulled.Edited++
	t, err := g.tx.ThreadBySeq(ctx, g.change.ID, store.SummarySeq(r.Seq))
	if errors.Is(err, store.ErrNotFound) {
		r.Body = body
		_, err = g.tx.CreateSummaryThread(ctx, r)
		return err
	}
	if err != nil {
		return err
	}
	comments, err := g.tx.ListComments(ctx, t.ID, store.Author{})
	if err != nil || len(comments) == 0 {
		return err
	}
	return g.tx.EditComment(ctx, comments[0].ID, body)
}

func (g *gitHubPull) thread(ctx context.Context, t github.Thread) error {
	if g.skip(t.Comments[0].Author) {
		// Removed with its review, if it was pulled.
		return nil
	}
	state, by := store.ThreadOpen, store.Author{}
	if t.Resolved {
		state, by = store.ThreadResolved, GitHubAuthor(t.ResolvedBy)
	}
	link, ok := g.links.Threads[t.ID]
	if ok && link.Resolved != t.Resolved {
		if err := g.tx.SetThreadState(ctx, link.ThreadID, state, by); err != nil {
			return err
		}
		if err := g.tx.LinkGitHubThread(ctx, g.change.ID, t.ID, link.ThreadID, t.Resolved); err != nil {
			return err
		}
		if t.Resolved {
			g.pulled.Resolved++
		} else {
			g.pulled.Reopened++
		}
	}
	if !ok {
		root := t.Comments[0]
		reviewID, ok := g.links.Reviews[root.Review]
		if !ok {
			// Started in the viewer's pending review.
			return nil
		}
		pl, ok := g.places[t.ID]
		if !ok {
			// It was pulled when the threads were placed, and has been deleted since.
			return errStale
		}
		th, err := g.tx.CreateThread(ctx, store.Thread{ChangeID: g.change.ID, RevisionID: g.rev.ID, ReviewID: reviewID,
			State: state, StateBy: by, Outdated: pl.outdated, Location: pl.loc, CreatedAt: root.CreatedAt})
		if err != nil {
			return err
		}
		if err := g.tx.LinkGitHubThread(ctx, g.change.ID, t.ID, th.ID, t.Resolved); err != nil {
			return err
		}
		link = store.GitHubThread{ThreadID: th.ID, Resolved: t.Resolved}
		g.pulled.Threads++
		if pl.outdated {
			g.pulled.Outdated++
		}
	}
	for _, c := range t.Comments {
		reviewID, ok := g.links.Reviews[c.Review]
		if !ok || g.skip(c.Author) {
			continue
		}
		if err := g.comment(ctx, link.ThreadID, reviewID, c.ID, c.Author, c.Body, c.CreatedAt); err != nil {
			return err
		}
	}
	return nil
}

// comment adds a pulled comment to a thread, or takes an edit to one pulled before.
func (g *gitHubPull) comment(ctx context.Context, threadID, reviewID, nodeID, login, body string, at time.Time) error {
	if id, ok := g.links.Comments[nodeID]; ok {
		c, err := g.tx.GetComment(ctx, id)
		if err != nil || c.Body == body {
			return err
		}
		g.pulled.Edited++
		return g.tx.EditComment(ctx, id, body)
	}
	c, err := g.tx.AddComment(ctx, store.Comment{ThreadID: threadID, ReviewID: reviewID, Author: GitHubAuthor(login),
		Body: body, CreatedAt: at})
	if err != nil {
		return err
	}
	g.links.Comments[nodeID] = c.ID
	g.pulled.Comments++
	return g.tx.LinkGitHubComment(ctx, g.change.ID, nodeID, c.ID)
}

// issueComment pulls a comment on the pull request as a whole as a change thread, published on
// its own as a single comment is.
func (g *gitHubPull) issueComment(ctx context.Context, c github.IssueComment) error {
	id, linked := g.links.Comments[c.ID]
	if g.skip(c.Author) {
		if !linked {
			return nil
		}
		// Its thread is in a review of its own.
		cm, err := g.tx.GetComment(ctx, id)
		if err != nil {
			return err
		}
		t, err := g.tx.GetThread(ctx, cm.ThreadID)
		if err != nil {
			return err
		}
		return g.removeReview(ctx, t.ReviewID)
	}
	if linked {
		return g.comment(ctx, "", "", c.ID, c.Author, c.Body, c.CreatedAt)
	}
	author := GitHubAuthor(c.Author)
	r, err := g.tx.ImportReview(ctx, store.Review{ChangeID: g.change.ID, RevisionID: g.rev.ID, Author: author,
		Verdict: store.VerdictComment, SubmittedAt: c.CreatedAt})
	if err != nil {
		return err
	}
	t, err := g.tx.CreateThread(ctx, store.Thread{ChangeID: g.change.ID, RevisionID: g.rev.ID, ReviewID: r.ID,
		Location: store.Location{Scope: store.ScopeChange, RevisionID: g.rev.ID}, CreatedAt: c.CreatedAt})
	if err != nil {
		return err
	}
	g.pulled.Threads++
	return g.comment(ctx, t.ID, r.ID, c.ID, c.Author, c.Body, c.CreatedAt)
}

// GitHubPR returns the pull request a change was pulled from, or store.ErrNotFound.
func (s *Service) GitHubPR(ctx context.Context, change store.Change) (store.GitHubPR, error) {
	return s.store.GitHubPR(ctx, change.ID)
}

// FetchGitHub reads a change's pull request from GitHub, returning the response for github.Parse.
// The pull request is spec, a number, URL, or branch, else the one the change was pulled from,
// else its branch's; github.ErrNoPR says the branch has none.
func (s *Service) FetchGitHub(ctx context.Context, change store.Change, spec string) ([]byte, error) {
	if spec == "" {
		linked, err := s.GitHubPR(ctx, change)
		if err == nil {
			return github.Fetch(ctx, s.git.Dir, github.PR{Owner: linked.Owner, Name: linked.Name, Number: linked.Number})
		}
		if !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		if change.Kind != store.KindBranch {
			return nil, fmt.Errorf("change #%d is not of a branch: name its pull request", change.Seq)
		}
		spec = change.Branch
	}
	pr, err := github.Find(ctx, s.git.Dir, spec)
	if err != nil {
		return nil, err
	}
	return github.Fetch(ctx, s.git.Dir, pr)
}

// PullFromGitHub fetches a change's pull request, as FetchGitHub finds it, and pulls it in.
func (s *Service) PullFromGitHub(ctx context.Context, change store.Change, spec string) (github.PullRequest, Pulled, error) {
	data, err := s.FetchGitHub(ctx, change, spec)
	if err != nil {
		return github.PullRequest{}, Pulled{}, err
	}
	pr, err := github.Parse(data)
	if err != nil {
		return github.PullRequest{}, Pulled{}, err
	}
	p, err := s.PullGitHub(ctx, change, pr)
	return pr, p, err
}
