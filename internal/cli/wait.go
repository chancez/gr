package cli

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/chancez/gr/internal/store"
)

// errWaitTimeout is the cause of gr wait's context ending at --timeout.
var errWaitTimeout = errors.New("wait timed out")

func (a *app) waitCommand() *cobra.Command {
	var cf changeRef
	var timeout time.Duration
	var since string
	cmd := &cobra.Command{
		Use:   "wait [change]",
		Short: "Wait for a review to be submitted",
		Long: `Wait until someone else submits a review on a change, then print it and exit. Reviews by
the author are skipped, so an agent waiting for its reviewer sets GR_AUTHOR. A branch with no open
change yet is waited on until one is opened and reviewed. Only reviews submitted after --since
count, by default the time gr wait starts.

` + changeArgHelp,
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeArgs(a.completeChangeOrTarget),
		RunE: func(cmd *cobra.Command, args []string) error {
			from := time.Now()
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
			svc, err := a.service(ctx)
			if err != nil {
				return err
			}
			find := func(ctx context.Context) (store.Change, error) {
				_, c, _, err := a.findChange(ctx, cf, firstArg(args), false)
				return c, err
			}
			change, r, err := svc.WaitForReview(ctx, find, from)
			if errors.Is(context.Cause(ctx), errWaitTimeout) {
				return fmt.Errorf("no review in %s", timeout)
			}
			if err != nil {
				return err
			}
			if a.json {
				out, err := newLookups(svc).review(ctx, r)
				if err != nil {
					return err
				}
				return a.printJSON(out)
			}
			fmt.Fprintf(a.stdout, "review #%d on change #%d by %s: %s\n", r.Seq, change.Seq, r.Author, r.Verdict)
			if r.Body != "" {
				fmt.Fprintf(a.stdout, "\n%s\n", r.Body)
			}
			return nil
		},
	}
	cf.register(cmd)
	cmd.Flags().DurationVar(&timeout, "timeout", 0, "give up after this long, as 30m (default: wait forever)")
	cmd.Flags().StringVar(&since, "since", "", "count reviews submitted after this RFC 3339 time (default: now)")
	return cmd
}
