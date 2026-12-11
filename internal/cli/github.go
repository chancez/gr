package cli

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/chancez/gr/internal/github"
	"github.com/chancez/gr/internal/review"
)

func (a *app) githubCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "github",
		Short: "Pull reviews from GitHub",
	}
	cmd.AddCommand(a.githubPullCommand())
	return cmd
}

type pulledJSON struct {
	PR  string `json:"pr"`
	URL string `json:"url"`
	review.Pulled
}

func (a *app) githubPullCommand() *cobra.Command {
	var cf changeFlags
	var fromFile, save string
	cmd := &cobra.Command{
		Use:   "pull [<pr>]",
		Short: "Pull a pull request's reviews and comments into a change",
		Long: "Pull a GitHub pull request's submitted reviews, threads, and comments into a change, through gh. " +
			"The pull request is a number, URL, or branch, as gh pr view takes; it defaults to the one the change " +
			"was pulled from before, then to its branch's. Pulling again adds what is new, takes edits, and " +
			"resolves or reopens threads as they were on GitHub since.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			svc, change, _, err := a.resolveChange(ctx, cf, "")
			if err != nil {
				return err
			}
			var data []byte
			if fromFile != "" {
				if data, err = os.ReadFile(fromFile); err != nil {
					return err
				}
			} else {
				var spec string
				if len(args) > 0 {
					spec = args[0]
				}
				if data, err = svc.FetchGitHub(ctx, change, spec); err != nil {
					return err
				}
			}
			if save != "" {
				if err := os.WriteFile(save, data, 0o644); err != nil {
					return err
				}
			}
			pr, err := github.Parse(data)
			if err != nil {
				return err
			}
			p, err := svc.PullGitHub(ctx, change, pr)
			if err != nil {
				return err
			}
			if a.json {
				return a.printJSON(pulledJSON{PR: pr.PR.String(), URL: pr.URL, Pulled: p})
			}
			fmt.Fprintf(a.stderr, "pulled %s into change #%d: %s\n", pr.PR, change.Seq, p)
			return nil
		},
	}
	cf.register(cmd)
	cmd.Flags().StringVar(&fromFile, "from-file", "", "read the pull request from a file --save wrote, rather than GitHub")
	cmd.Flags().StringVar(&save, "save", "", "write what GitHub returned to a file, for --from-file")
	return cmd
}
