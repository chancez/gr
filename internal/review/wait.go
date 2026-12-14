package review

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/chancez/gr/internal/store"
)

// waitPoll is how often WaitForFeedback looks for a commit by another process.
const waitPoll = time.Second

// Feedback is what others published on a change: submitted reviews, and replies published outside
// a review, each in order.
type Feedback struct {
	Change  store.Change
	Reviews []store.Review
	Replies []Reply
}

// Reply is a comment published outside a review, with its thread.
type Reply struct {
	Thread  store.Thread
	Comment store.Comment
}

// Empty reports whether there is no feedback.
func (f Feedback) Empty() bool { return len(f.Reviews) == 0 && len(f.Replies) == 0 }

// Latest is when the newest of the feedback was published.
func (f Feedback) Latest() time.Time {
	var t time.Time
	for _, r := range f.Reviews {
		if r.SubmittedAt.After(t) {
			t = r.SubmittedAt
		}
	}
	for _, r := range f.Replies {
		if r.Comment.CreatedAt.After(t) {
			t = r.Comment.CreatedAt
		}
	}
	return t
}

// WaitForFeedback blocks until someone other than the author submits a review or publishes a
// reply after since on the change find returns, then until nothing more is published for settle,
// and returns everything they published since. find reporting store.ErrNotFound is waited out, as
// a change nobody has opened yet. If ctx ends while settling, what was found is returned with
// ctx's error.
func (s *Service) WaitForFeedback(ctx context.Context, find func(context.Context) (store.Change, error), since time.Time, settle time.Duration) (Feedback, error) {
	w, err := s.store.DataVersion(ctx)
	if err != nil {
		return Feedback{}, err
	}
	defer w.Close()
	var change store.Change
	var f Feedback
	var last int64
	ticker := time.NewTicker(waitPoll)
	defer ticker.Stop()
	for first := true; ; first = false {
		if !first {
			select {
			case <-ctx.Done():
				return f, ctx.Err()
			case <-ticker.C:
			}
		}
		// Read before looking, so a commit made while looking is seen at the next tick.
		v, err := w.Version(ctx)
		if err != nil {
			return Feedback{}, err
		}
		if first || v != last {
			last = v
			if change.ID == "" {
				if change, err = find(ctx); errors.Is(err, store.ErrNotFound) {
					continue
				} else if err != nil {
					return Feedback{}, err
				}
			}
			if f, err = s.feedback(ctx, change, since); err != nil {
				return Feedback{}, err
			}
		}
		if !f.Empty() && !time.Now().Before(f.Latest().Add(settle)) {
			return f, nil
		}
	}
}

// feedback reads what others published on change after since.
func (s *Service) feedback(ctx context.Context, change store.Change, since time.Time) (Feedback, error) {
	f := Feedback{Change: change}
	reviews, err := s.Reviews(ctx, change)
	if err != nil {
		return Feedback{}, err
	}
	for _, r := range reviews {
		if r.State == store.ReviewSubmitted && r.Author != s.author && r.SubmittedAt.After(since) {
			f.Reviews = append(f.Reviews, r)
		}
	}
	slices.SortFunc(f.Reviews, func(a, b store.Review) int { return a.SubmittedAt.Compare(b.SubmittedAt) })
	comments, err := s.store.PublishedReplies(ctx, change.ID)
	if err != nil {
		return Feedback{}, err
	}
	threads := map[string]store.Thread{}
	for _, c := range comments {
		if c.Author == s.author || !c.CreatedAt.After(since) {
			continue
		}
		t, ok := threads[c.ThreadID]
		if !ok {
			if t, err = s.store.GetThread(ctx, c.ThreadID); err != nil {
				return Feedback{}, err
			}
			threads[c.ThreadID] = t
		}
		f.Replies = append(f.Replies, Reply{Thread: t, Comment: c})
	}
	return f, nil
}
