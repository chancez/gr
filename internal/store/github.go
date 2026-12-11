package store

import (
	"context"
	"fmt"
	"time"
)

// GitHubPR is the GitHub pull request a change's reviews were pulled from.
type GitHubPR struct {
	ChangeID string
	Owner    string
	Name     string
	Number   int
	URL      string
	PulledAt time.Time
}

// GitHubPR returns the pull request a change was pulled from.
func (q queries) GitHubPR(ctx context.Context, changeID string) (GitHubPR, error) {
	p := GitHubPR{ChangeID: changeID}
	err := q.q.QueryRowContext(ctx,
		`SELECT owner, name, number, url, pulled_at FROM github_prs WHERE change_id = ?`, changeID,
	).Scan(&p.Owner, &p.Name, &p.Number, &p.URL, scanTime(&p.PulledAt))
	return p, notFound(err, "github pull request of change "+changeID)
}

// SetGitHubPR records that a change was pulled from a pull request now.
func (q queries) SetGitHubPR(ctx context.Context, p GitHubPR) error {
	_, err := q.q.ExecContext(ctx,
		`INSERT INTO github_prs (change_id, owner, name, number, url, pulled_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (change_id) DO UPDATE SET owner = excluded.owner, name = excluded.name,
			number = excluded.number, url = excluded.url, pulled_at = excluded.pulled_at`,
		p.ChangeID, p.Owner, p.Name, p.Number, p.URL, formatTime(q.now()))
	if err != nil {
		return fmt.Errorf("record github pull request: %w", err)
	}
	return nil
}

// GitHubLinks is what a change's pulled reviews, threads, and comments are here, by the node id
// they have on GitHub.
type GitHubLinks struct {
	// Reviews and Comments map to review and comment ids.
	Reviews  map[string]string
	Threads  map[string]GitHubThread
	Comments map[string]string
}

// GitHubThread is a thread pulled from GitHub, and whether it was resolved there when last pulled.
type GitHubThread struct {
	ThreadID string
	Resolved bool
}

// GitHubLinks returns what a change has pulled from GitHub.
func (q queries) GitHubLinks(ctx context.Context, changeID string) (GitHubLinks, error) {
	l := GitHubLinks{Reviews: map[string]string{}, Threads: map[string]GitHubThread{}, Comments: map[string]string{}}
	if err := q.scanLinks(ctx, `SELECT node_id, review_id FROM github_reviews WHERE change_id = ?`, changeID, l.Reviews); err != nil {
		return GitHubLinks{}, err
	}
	if err := q.scanLinks(ctx, `SELECT node_id, comment_id FROM github_comments WHERE change_id = ?`, changeID, l.Comments); err != nil {
		return GitHubLinks{}, err
	}
	rows, err := q.q.QueryContext(ctx, `SELECT node_id, thread_id, resolved FROM github_threads WHERE change_id = ?`, changeID)
	if err != nil {
		return GitHubLinks{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var node string
		var t GitHubThread
		if err := rows.Scan(&node, &t.ThreadID, &t.Resolved); err != nil {
			return GitHubLinks{}, err
		}
		l.Threads[node] = t
	}
	return l, rows.Err()
}

func (q queries) scanLinks(ctx context.Context, query, changeID string, into map[string]string) error {
	rows, err := q.q.QueryContext(ctx, query, changeID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var node, id string
		if err := rows.Scan(&node, &id); err != nil {
			return err
		}
		into[node] = id
	}
	return rows.Err()
}

// LinkGitHubReview records the GitHub review a review was pulled from.
func (q queries) LinkGitHubReview(ctx context.Context, changeID, nodeID, reviewID string) error {
	_, err := q.q.ExecContext(ctx, `INSERT INTO github_reviews (review_id, change_id, node_id) VALUES (?, ?, ?)`,
		reviewID, changeID, nodeID)
	return err
}

// LinkGitHubThread records the GitHub thread a thread was pulled from, and whether it is resolved
// there.
func (q queries) LinkGitHubThread(ctx context.Context, changeID, nodeID, threadID string, resolved bool) error {
	_, err := q.q.ExecContext(ctx,
		`INSERT INTO github_threads (thread_id, change_id, node_id, resolved) VALUES (?, ?, ?, ?)
		ON CONFLICT (thread_id) DO UPDATE SET resolved = excluded.resolved`,
		threadID, changeID, nodeID, resolved)
	return err
}

// LinkGitHubComment records the GitHub comment a comment was pulled from.
func (q queries) LinkGitHubComment(ctx context.Context, changeID, nodeID, commentID string) error {
	_, err := q.q.ExecContext(ctx, `INSERT INTO github_comments (comment_id, change_id, node_id) VALUES (?, ?, ?)`,
		commentID, changeID, nodeID)
	return err
}

// GitHubReviews returns a change's reviews pulled from GitHub: its reviews, and those holding its
// comments on the pull request as a whole.
func (q queries) GitHubReviews(ctx context.Context, changeID string) ([]Review, error) {
	rows, err := q.q.QueryContext(ctx, `SELECT `+reviewColumns+` FROM reviews WHERE id IN (
			SELECT review_id FROM github_reviews WHERE change_id = ?
			UNION
			SELECT t.review_id FROM github_comments g JOIN comments c ON c.id = g.comment_id
				JOIN threads t ON t.id = c.thread_id WHERE g.change_id = ?)
		ORDER BY seq`, changeID, changeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var reviews []Review
	for rows.Next() {
		r, err := scanReview(rows)
		if err != nil {
			return nil, err
		}
		reviews = append(reviews, r)
	}
	return reviews, rows.Err()
}
