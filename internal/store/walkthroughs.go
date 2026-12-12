package store

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"

	"github.com/chancez/gr/internal/anchor"
)

// The chapters column's JSON. It is kept apart from the types, so renaming a field does not lose
// what was stored under the old name.
type chapterDoc struct {
	Title   string    `json:"title"`
	Summary string    `json:"summary,omitempty"`
	Stops   []stopDoc `json:"stops"`
}

type stopDoc struct {
	Title      string        `json:"title"`
	Body       string        `json:"body,omitempty"`
	Importance string        `json:"importance"`
	Locations  []locationDoc `json:"locations,omitempty"`
}

type locationDoc struct {
	Scope      string   `json:"scope"`
	RevisionID string   `json:"revision_id"`
	Commit     string   `json:"commit,omitempty"`
	BlobSHA    string   `json:"blob_sha,omitempty"`
	Path       string   `json:"path,omitempty"`
	Side       string   `json:"side,omitempty"`
	StartLine  int      `json:"start_line,omitempty"`
	EndLine    int      `json:"end_line,omitempty"`
	Lines      []string `json:"lines,omitempty"`
	Before     []string `json:"before,omitempty"`
	After      []string `json:"after,omitempty"`
}

func encodeChapters(chapters []Chapter) (string, error) {
	docs := make([]chapterDoc, 0, len(chapters))
	for _, c := range chapters {
		cd := chapterDoc{Title: c.Title, Summary: c.Summary, Stops: []stopDoc{}}
		for _, s := range c.Stops {
			sd := stopDoc{Title: s.Title, Body: s.Body, Importance: string(s.Importance)}
			for _, l := range s.Locations {
				sd.Locations = append(sd.Locations, locationDoc{
					Scope:      string(l.Scope),
					RevisionID: l.RevisionID,
					Commit:     l.Commit,
					BlobSHA:    l.BlobSHA,
					Path:       l.Path,
					Side:       string(l.Side),
					StartLine:  l.StartLine,
					EndLine:    l.EndLine,
					Lines:      l.Lines,
					Before:     l.Before,
					After:      l.After,
				})
			}
			cd.Stops = append(cd.Stops, sd)
		}
		docs = append(docs, cd)
	}
	b, err := json.Marshal(docs)
	return string(b), err
}

func decodeChapters(text string) ([]Chapter, error) {
	var docs []chapterDoc
	if err := json.Unmarshal([]byte(text), &docs); err != nil {
		return nil, fmt.Errorf("walkthrough chapters: %w", err)
	}
	var chapters []Chapter
	for _, cd := range docs {
		c := Chapter{Title: cd.Title, Summary: cd.Summary}
		for _, sd := range cd.Stops {
			s := Stop{Title: sd.Title, Body: sd.Body, Importance: Importance(sd.Importance)}
			for _, l := range sd.Locations {
				s.Locations = append(s.Locations, Location{
					Scope:      Scope(l.Scope),
					RevisionID: l.RevisionID,
					Commit:     l.Commit,
					BlobSHA:    l.BlobSHA,
					Anchor: anchor.Anchor{
						Path:      l.Path,
						Side:      anchor.Side(l.Side),
						StartLine: l.StartLine,
						EndLine:   l.EndLine,
						Lines:     l.Lines,
						Before:    l.Before,
						After:     l.After,
					},
				})
			}
			c.Stops = append(c.Stops, s)
		}
		chapters = append(chapters, c)
	}
	return chapters, nil
}

const walkthroughColumns = `id, change_id, revision_id, author_name, author_email, title, summary, chapters, created_at, updated_at,
	conclusion`

// SetWalkthrough stores a change's walkthrough, replacing the one it had. The replaced one's
// creation time is kept.
func (q queries) SetWalkthrough(ctx context.Context, w Walkthrough) (Walkthrough, error) {
	chapters, err := encodeChapters(w.Chapters)
	if err != nil {
		return Walkthrough{}, err
	}
	now := q.now()
	w.ID, w.CreatedAt, w.UpdatedAt = newID(), now, now
	if old, err := q.Walkthrough(ctx, w.ChangeID); err == nil {
		w.ID, w.CreatedAt = old.ID, old.CreatedAt
	} else if !errors.Is(err, ErrNotFound) {
		return Walkthrough{}, err
	}
	_, err = q.q.ExecContext(ctx,
		`INSERT INTO walkthroughs (`+walkthroughColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (change_id) DO UPDATE SET revision_id = excluded.revision_id,
		author_name = excluded.author_name, author_email = excluded.author_email, title = excluded.title,
		summary = excluded.summary, chapters = excluded.chapters, updated_at = excluded.updated_at,
		conclusion = excluded.conclusion`,
		w.ID, w.ChangeID, w.RevisionID, w.Author.Name, w.Author.Email, w.Title, w.Summary, chapters,
		formatTime(w.CreatedAt), formatTime(w.UpdatedAt), w.Conclusion)
	if err != nil {
		return Walkthrough{}, fmt.Errorf("set walkthrough: %w", err)
	}
	return w, nil
}

// Walkthrough is a change's walkthrough, or ErrNotFound.
func (q queries) Walkthrough(ctx context.Context, changeID string) (Walkthrough, error) {
	var w Walkthrough
	var chapters string
	err := q.q.QueryRowContext(ctx, `SELECT `+walkthroughColumns+` FROM walkthroughs WHERE change_id = ?`, changeID).
		Scan(&w.ID, &w.ChangeID, &w.RevisionID, &w.Author.Name, &w.Author.Email, &w.Title, &w.Summary, &chapters,
			scanTime(&w.CreatedAt), scanTime(&w.UpdatedAt), &w.Conclusion)
	if errors.Is(err, sql.ErrNoRows) {
		return Walkthrough{}, ErrNotFound
	}
	if err != nil {
		return Walkthrough{}, err
	}
	if w.Chapters, err = decodeChapters(chapters); err != nil {
		return Walkthrough{}, err
	}
	return w, nil
}

// DeleteWalkthrough removes a change's walkthrough.
func (q queries) DeleteWalkthrough(ctx context.Context, changeID string) error {
	return q.execOne(ctx, "walkthrough", `DELETE FROM walkthroughs WHERE change_id = ?`, changeID)
}
