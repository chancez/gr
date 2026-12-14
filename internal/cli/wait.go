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
	"github.com/chancez/gr/internal/store"
)

var (
	// errWaitTimeout is the cause of gr wait's context ending at --timeout.
	errWaitTimeout = errors.New("wait timed out")
	// errTakenOver is the cause of gr wait's context ending when a later wait for its session starts.
	errTakenOver = errors.New("taken over")
)

// sessionPoll is how often a session's wait looks for a later one taking over.
const sessionPoll = time.Second

// sessionName is what a session may be called, as it names files.
var sessionName = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]*$`)

func (a *app) waitCommand() *cobra.Command {
	var cf changeRef
	var timeout time.Duration
	var since, session string
	cmd := &cobra.Command{
		Use:   "wait [change]",
		Short: "Wait for a review to be submitted",
		Long: `Wait until someone else submits a review on a change, then print every review submitted since
and exit. Reviews by the author are skipped, so an agent waiting for its reviewer sets GR_AUTHOR. A
branch with no open change yet is waited on until one is opened and reviewed. Only reviews
submitted after --since count, by default the time gr wait starts.

With --session, a wait takes over from an earlier one with the same session, which exits with an
error, and counts reviews submitted since the session's last wait returned. An agent's hook that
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
			change, reviews, err := svc.WaitForReview(ctx, find, from)
			switch cause := context.Cause(ctx); {
			case errors.Is(cause, errWaitTimeout):
				return fmt.Errorf("no review in %s", timeout)
			case errors.Is(cause, errTakenOver):
				return errors.New("a later gr wait for this session took over")
			}
			if err != nil {
				return err
			}
			if s != nil {
				if err := s.advance(reviews[len(reviews)-1].SubmittedAt); err != nil {
					return err
				}
			}
			if a.json {
				l := newLookups(svc)
				out := make([]reviewJSON, len(reviews))
				for i, r := range reviews {
					if out[i], err = l.review(ctx, r); err != nil {
						return err
					}
				}
				return a.printJSON(out)
			}
			for i, r := range reviews {
				if i > 0 {
					fmt.Fprintln(a.stdout)
				}
				fmt.Fprintf(a.stdout, "review #%d on change #%d by %s: %s\n", r.Seq, change.Seq, r.Author, r.Verdict)
				if r.Body != "" {
					fmt.Fprintf(a.stdout, "\n%s\n", r.Body)
				}
			}
			return nil
		},
	}
	cf.register(cmd)
	cmd.Flags().DurationVar(&timeout, "timeout", 0, "give up after this long, as 30m (default: wait forever)")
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
