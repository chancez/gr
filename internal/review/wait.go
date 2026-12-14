package review

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/chancez/gr/internal/store"
)

// waitPoll is how often WaitForReview looks for a commit by another process.
const waitPoll = time.Second

// WaitForReview blocks until someone other than the author submits a review after since on the
// change find returns, and returns the change and every such review, in order. find reporting
// store.ErrNotFound is waited out, as a change nobody has opened yet.
func (s *Service) WaitForReview(ctx context.Context, find func(context.Context) (store.Change, error), since time.Time) (store.Change, []store.Review, error) {
	w, err := s.store.DataVersion(ctx)
	if err != nil {
		return store.Change{}, nil, err
	}
	defer w.Close()
	var change store.Change
	var last int64
	ticker := time.NewTicker(waitPoll)
	defer ticker.Stop()
	for first := true; ; first = false {
		if !first {
			select {
			case <-ctx.Done():
				return store.Change{}, nil, ctx.Err()
			case <-ticker.C:
			}
		}
		// Read before looking, so a commit made while looking is seen at the next tick.
		v, err := w.Version(ctx)
		if err != nil {
			return store.Change{}, nil, err
		}
		if !first && v == last {
			continue
		}
		last = v
		if change.ID == "" {
			if change, err = find(ctx); errors.Is(err, store.ErrNotFound) {
				continue
			} else if err != nil {
				return store.Change{}, nil, err
			}
		}
		reviews, err := s.Reviews(ctx, change)
		if err != nil {
			return store.Change{}, nil, err
		}
		var found []store.Review
		for _, r := range reviews {
			if r.State == store.ReviewSubmitted && r.Author != s.author && r.SubmittedAt.After(since) {
				found = append(found, r)
			}
		}
		if len(found) > 0 {
			slices.SortFunc(found, func(a, b store.Review) int { return a.SubmittedAt.Compare(b.SubmittedAt) })
			return change, found, nil
		}
	}
}
