package review

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/chancez/gr/internal/anchor"
	"github.com/chancez/gr/internal/store"
)

// NewWalkthrough is a walkthrough to set on a change.
type NewWalkthrough struct {
	Title    string
	Summary  string
	Chapters []NewChapter
	// Conclusion is the tour's last page, if any.
	Conclusion string
}

// NewChapter is a group of a new walkthrough's stops.
type NewChapter struct {
	Title   string
	Summary string
	Stops   []NewStop
}

// NewStop is one step of a new walkthrough.
type NewStop struct {
	Title string
	Body  string
	// Importance defaults to normal.
	Importance store.Importance
	Locations  []NewLocation
}

// NewLocation is what a stop points at, checked and anchored as a new thread's target is.
type NewLocation struct {
	// Commit is a commit-ish in the change. Empty means the change's whole diff.
	Commit string
	// Path is a file in the commit or diff, or CommitMsgPath. Empty, with a commit, means the whole
	// commit.
	Path string
	// Side defaults to new.
	Side anchor.Side
	// StartLine and EndLine are 1-based and inclusive. Zero means the whole file. EndLine defaults to
	// StartLine.
	StartLine int
	EndLine   int
}

func (l NewLocation) thread() NewThread {
	nt := NewThread{Scope: store.ScopeDiff, Commit: l.Commit, Path: l.Path, Side: l.Side, StartLine: l.StartLine, EndLine: l.EndLine}
	if l.Commit != "" {
		nt.Scope = store.ScopeCommit
	}
	return nt
}

// WalkthroughView is a walkthrough with its stops' locations moved onto the change's latest
// revision.
type WalkthroughView struct {
	store.Walkthrough
	// Revision is the latest revision, which Stops' locations are on.
	Revision store.Revision
	// Stops are every chapter's stops, in order.
	Stops []StopView
}

// StopView is a walkthrough's stop with its locations on the latest revision.
type StopView struct {
	// Chapter indexes the walkthrough's chapters.
	Chapter int
	// Stop is as written; its locations are on the revision the walkthrough was written on.
	Stop      store.Stop
	Locations []LocationView
}

// LocationView is a stop's location on the latest revision.
type LocationView struct {
	store.Location
	// Outdated is set when the location could not be moved onto the latest revision. It is then as
	// written.
	Outdated bool
}

// WalkthroughError lists what is wrong with a new walkthrough, all at once, so its author can fix
// it in one go.
type WalkthroughError struct {
	Problems []string
}

func (e *WalkthroughError) Error() string {
	return "the walkthrough has problems:\n  " + strings.Join(e.Problems, "\n  ")
}

// SetWalkthrough checks a walkthrough against the change's latest revision, anchors its locations
// there, and stores it in place of the change's walkthrough. A *WalkthroughError lists everything
// wrong with it.
func (s *Service) SetWalkthrough(ctx context.Context, change store.Change, nw NewWalkthrough) (store.Walkthrough, error) {
	for range syncAttempts {
		w, err := s.setWalkthrough(ctx, change, nw)
		if !errors.Is(err, errStale) {
			return w, err
		}
		slog.Info("a new revision was recorded while placing a walkthrough, placing it again", "change", change.Seq)
	}
	return store.Walkthrough{}, fmt.Errorf("set walkthrough on change #%d: %w", change.Seq, errStale)
}

func (s *Service) setWalkthrough(ctx context.Context, change store.Change, nw NewWalkthrough) (store.Walkthrough, error) {
	rev, err := s.store.LatestRevision(ctx, change.ID)
	if err != nil {
		return store.Walkthrough{}, err
	}
	w := store.Walkthrough{
		ChangeID:   change.ID,
		RevisionID: rev.ID,
		Author:     s.author,
		Title:      strings.TrimSpace(nw.Title),
		Summary:    nw.Summary,
		Conclusion: nw.Conclusion,
	}
	var problems []string
	if w.Title == "" {
		problems = append(problems, "the walkthrough has no title")
	}
	if len(nw.Chapters) == 0 {
		problems = append(problems, "the walkthrough has no chapters")
	}
	for ci, nc := range nw.Chapters {
		where := fmt.Sprintf("chapter %d", ci+1)
		c := store.Chapter{Title: strings.TrimSpace(nc.Title), Summary: nc.Summary}
		if c.Title == "" {
			problems = append(problems, where+" has no title")
		}
		if len(nc.Stops) == 0 {
			problems = append(problems, where+" has no stops")
		}
		for si, ns := range nc.Stops {
			where := fmt.Sprintf("%s, stop %d", where, si+1)
			st := store.Stop{Title: strings.TrimSpace(ns.Title), Body: ns.Body, Importance: ns.Importance}
			if st.Title == "" {
				problems = append(problems, where+" has no title")
			}
			switch st.Importance {
			case "":
				st.Importance = store.ImportanceNormal
			case store.ImportanceCritical, store.ImportanceNormal, store.ImportanceContext:
			default:
				problems = append(problems, fmt.Sprintf("%s: importance must be critical, normal, or context, not %q", where, st.Importance))
			}
			for li, nl := range ns.Locations {
				loc, err := s.locationFor(ctx, rev, nl.thread())
				if err != nil {
					problems = append(problems, fmt.Sprintf("%s, location %d: %v", where, li+1, err))
					continue
				}
				st.Locations = append(st.Locations, loc)
			}
			c.Stops = append(c.Stops, st)
		}
		w.Chapters = append(w.Chapters, c)
	}
	if len(problems) > 0 {
		return store.Walkthrough{}, &WalkthroughError{Problems: problems}
	}
	err = s.store.Tx(ctx, func(tx *store.Tx) error {
		latest, err := tx.LatestRevision(ctx, change.ID)
		if err != nil {
			return err
		}
		if latest.ID != rev.ID {
			return errStale
		}
		w, err = tx.SetWalkthrough(ctx, w)
		return err
	})
	return w, err
}

// Walkthrough is a change's walkthrough with its locations moved onto the latest revision, and
// whether it has one.
func (s *Service) Walkthrough(ctx context.Context, change store.Change) (WalkthroughView, bool, error) {
	w, err := s.store.Walkthrough(ctx, change.ID)
	if errors.Is(err, store.ErrNotFound) {
		return WalkthroughView{}, false, nil
	}
	if err != nil {
		return WalkthroughView{}, false, err
	}
	rev, err := s.store.LatestRevision(ctx, change.ID)
	if err != nil {
		return WalkthroughView{}, false, err
	}
	view := WalkthroughView{Walkthrough: w, Revision: rev}
	var r *reanchorer
	if w.RevisionID != rev.ID {
		if r, err = s.newReanchorer(ctx, rev.BaseSHA, rev.HeadSHA); err != nil {
			return WalkthroughView{}, false, err
		}
	}
	for ci, c := range w.Chapters {
		for _, st := range c.Stops {
			sv := StopView{Chapter: ci, Stop: st}
			for _, loc := range st.Locations {
				lv := LocationView{Location: loc}
				if r != nil {
					moved, ok, _, err := r.locate(ctx, loc)
					if err != nil {
						return WalkthroughView{}, false, err
					}
					if ok {
						moved.RevisionID = rev.ID
						lv.Location = moved
					} else {
						lv.Outdated = true
					}
				}
				sv.Locations = append(sv.Locations, lv)
			}
			view.Stops = append(view.Stops, sv)
		}
	}
	return view, true, nil
}

// DeleteWalkthrough removes a change's walkthrough.
func (s *Service) DeleteWalkthrough(ctx context.Context, change store.Change) error {
	return s.store.DeleteWalkthrough(ctx, change.ID)
}
