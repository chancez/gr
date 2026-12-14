package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/chancez/gr/internal/logging"
	"github.com/chancez/gr/internal/review"
	"github.com/chancez/gr/internal/store"
)

var (
	// errWaitTimeout is the cause of gr wait's context ending at --timeout.
	errWaitTimeout = errors.New("wait timed out")
	// errTakenOver is the cause of gr wait's context ending when a later wait for its session starts.
	errTakenOver = errors.New("taken over")
)

// defaultSettle is how long gr wait lets feedback go quiet before returning it, unless the config
// or --settle says otherwise.
const defaultSettle = 15 * time.Second

// sessionPoll is how often a session's wait looks for a later one taking over.
const sessionPoll = time.Second

// sessionName is what a session may be called, as it names files.
var sessionName = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]*$`)

func (a *app) waitCommand() *cobra.Command {
	var cf changeRef
	var timeout, settle time.Duration
	var since, session string
	cmd := &cobra.Command{
		Use:   "wait [change]",
		Short: "Wait for a review or a reply",
		Long: `Wait until someone else submits a review or publishes a reply on a change, then print every
review and reply since and exit. The author's own are skipped, so an agent waiting for its reviewer
sets GR_AUTHOR. Once something is published, gr wait waits until nothing more is for --settle, by
default wait.settle in the config or 15s, so a reviewer replying to several threads in a row is
returned as one. A branch with no open change yet is waited on until one is opened and reviewed. Only
what was published after --since counts, by default the time gr wait starts.

With --session, a wait takes over from an earlier one with the same session, which exits with an
error, and counts what was published since the session's last wait returned. An agent's hook that
waits after every turn passes its session id, so one wait runs at a time and no review is missed
between them.

` + changeArgHelp,
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeArgs(a.completeChangeOrTarget),
		RunE: func(cmd *cobra.Command, args []string) error {
			from := time.Now()
			if since != "" && session != "" {
				return errors.New("pass --since or --session, not both")
			}
			if since != "" {
				t, err := time.Parse(time.RFC3339Nano, since)
				if err != nil {
					return fmt.Errorf("--since: %w", err)
				}
				from = t
			}
			ctx := cmd.Context()
			if timeout > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeoutCause(ctx, timeout, errWaitTimeout)
				defer cancel()
			}
			var s *waitSession
			if session != "" {
				var err error
				if s, err = claimSession(session); err != nil {
					return err
				}
				if !s.since.IsZero() {
					from = s.since
				}
				var cancel context.CancelCauseFunc
				ctx, cancel = context.WithCancelCause(ctx)
				defer cancel(nil)
				go s.watch(ctx, cancel)
			}
			svc, err := a.service(ctx)
			if err != nil {
				return err
			}
			find := func(ctx context.Context) (store.Change, error) {
				_, c, _, err := a.findChange(ctx, cf, firstArg(args), false)
				return c, err
			}
			if !cmd.Flags().Changed("settle") {
				settle = defaultSettle
				if a.config.Wait.Settle != nil {
					settle = time.Duration(*a.config.Wait.Settle)
				}
			}
			f, err := svc.WaitForFeedback(ctx, find, from, settle)
			switch cause := context.Cause(ctx); {
			case errors.Is(cause, errWaitTimeout) && f.Empty():
				return fmt.Errorf("no review or reply in %s", timeout)
			case errors.Is(cause, errTakenOver):
				return errors.New("a later gr wait for this session took over")
			}
			if err != nil && f.Empty() {
				return err
			}
			if s != nil {
				if err := s.advance(f.Latest()); err != nil {
					return err
				}
			}
			if a.json {
				out, err := feedbackJSONOf(ctx, newLookups(svc), f)
				if err != nil {
					return err
				}
				return a.printJSON(out)
			}
			var entries []string
			for _, r := range f.Reviews {
				e := fmt.Sprintf("review #%d on change #%d by %s: %s\n", r.Seq, f.Change.Seq, r.Author, r.Verdict)
				if r.Body != "" {
					e += "\n" + r.Body + "\n"
				}
				entries = append(entries, e)
			}
			for _, r := range f.Replies {
				entries = append(entries, fmt.Sprintf("reply on thread %s of change #%d by %s:\n\n%s\n",
					r.Thread.Label(), f.Change.Seq, r.Comment.Author, r.Comment.Body))
			}
			fmt.Fprint(a.stdout, strings.Join(entries, "\n"))
			return nil
		},
	}
	cf.register(cmd)
	cmd.Flags().DurationVar(&timeout, "timeout", 0, "give up after this long, as 30m (default: wait forever)")
	cmd.Flags().DurationVar(&settle, "settle", defaultSettle, "return once nothing more is published for this long (default: wait.settle in the config)")
	cmd.Flags().StringVar(&since, "since", "", "count reviews submitted after this RFC 3339 time (default: now)")
	cmd.Flags().StringVar(&session, "session", "", "take over from an earlier wait for this session, and count reviews since its last")
	return cmd
}

// waitSession is a wait's claim on its session: files in the state directory naming the wait that
// holds the session, and when the session's last wait returned.
type waitSession struct {
	holder string
	token  string
	cursor string
	since  time.Time
}

// claimSession makes this wait the session's holder and reads where its last wait left off.
func claimSession(name string) (*waitSession, error) {
	if !sessionName.MatchString(name) {
		return nil, fmt.Errorf("--session %q: use letters, digits, '.', '_', and '-'", name)
	}
	state, err := logging.StateDir()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(state, "wait")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	s := &waitSession{
		holder: filepath.Join(dir, name+".holder"),
		token:  fmt.Sprintf("%d %d", os.Getpid(), time.Now().UnixNano()),
		cursor: filepath.Join(dir, name+".since"),
	}
	if err := writeAtomic(s.holder, s.token); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(s.cursor)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return s, nil
	case err != nil:
		return nil, err
	}
	if s.since, err = time.Parse(time.RFC3339Nano, strings.TrimSpace(string(b))); err != nil {
		return nil, fmt.Errorf("read %s: %w", s.cursor, err)
	}
	return s, nil
}

// watch cancels ctx when a later wait takes the session over.
func (s *waitSession) watch(ctx context.Context, cancel context.CancelCauseFunc) {
	ticker := time.NewTicker(sessionPoll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if b, err := os.ReadFile(s.holder); err == nil && string(b) != s.token {
			cancel(errTakenOver)
			return
		}
	}
}

// advance records that the session has seen reviews submitted up to t.
func (s *waitSession) advance(t time.Time) error {
	return writeAtomic(s.cursor, t.Format(time.RFC3339Nano)+"\n")
}

// writeAtomic replaces path's content, so a reader never sees it half written.
func writeAtomic(path, content string) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	if _, err := f.WriteString(content); err != nil {
		f.Close()
		os.Remove(f.Name())
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(f.Name())
		return err
	}
	return os.Rename(f.Name(), path)
}

// feedbackJSON is what gr wait --json prints.
type feedbackJSON struct {
	Change  int          `json:"change"`
	Reviews []reviewJSON `json:"reviews"`
	Replies []replyJSON  `json:"replies"`
}

// replyJSON is a reply published outside a review, with the ref of its thread.
type replyJSON struct {
	Thread  string      `json:"thread"`
	Comment commentJSON `json:"comment"`
}

func feedbackJSONOf(ctx context.Context, l *lookups, f review.Feedback) (feedbackJSON, error) {
	out := feedbackJSON{
		Change:  f.Change.Seq,
		Reviews: []reviewJSON{},
		Replies: []replyJSON{},
	}
	for _, r := range f.Reviews {
		j, err := l.review(ctx, r)
		if err != nil {
			return feedbackJSON{}, err
		}
		out.Reviews = append(out.Reviews, j)
	}
	for _, r := range f.Replies {
		c := r.Comment
		out.Replies = append(out.Replies, replyJSON{
			Thread: r.Thread.Ref(),
			Comment: commentJSON{
				ID:        c.ID,
				Author:    toAuthor(c.Author),
				Body:      c.Body,
				CreatedAt: c.CreatedAt,
				UpdatedAt: c.UpdatedAt,
			},
		})
	}
	return out, nil
}
