package cli

import (
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/chancez/gr/internal/git"
	"github.com/chancez/gr/internal/store"
)

// Shell completion: the values a command's arguments and flags take, read from git and the
// database. Completion never creates a change or asks git whether one moved, and a failure
// completes nothing rather than printing an error into the shell.

// completeArgs completes each positional argument with its own function; arguments past the last
// complete nothing.
func completeArgs(fns ...cobra.CompletionFunc) cobra.CompletionFunc {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		if len(args) >= len(fns) {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return fns[len(args)](cmd, args, toComplete)
	}
}

// completeBranches completes local and remote branch names.
func (a *app) completeBranches(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
	g, err := git.Open(cmd.Context(), a.dir)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	branches, err := g.Branches(cmd.Context())
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return withPrefix(branches, toComplete), cobra.ShellCompDirectiveNoFileComp
}

// completeTargets completes a target: a branch, or either end of a range A..B or A...B.
func (a *app) completeTargets(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
	i := strings.LastIndex(toComplete, "..")
	if i < 0 {
		return a.completeBranches(cmd, args, toComplete)
	}
	from, to := toComplete[:i+2], toComplete[i+2:]
	if rest, ok := strings.CutPrefix(to, "."); ok {
		from, to = from+".", rest
	}
	ends, directive := a.completeBranches(cmd, args, to)
	for j, e := range ends {
		ends[j] = from + e
	}
	return ends, directive
}

// completeChanges completes open changes by number, with their titles.
func (a *app) completeChanges(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
	a.sync = false
	svc, err := a.service(cmd.Context())
	if err != nil {
		cobra.CompErrorln(err.Error())
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	changes, err := svc.ListChanges(cmd.Context(), store.ChangeOpen)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	hash := ""
	if strings.HasPrefix(toComplete, "#") {
		hash = "#"
	}
	var out []cobra.Completion
	for _, c := range changes {
		n := hash + strconv.Itoa(c.Seq)
		if !strings.HasPrefix(n, toComplete) {
			continue
		}
		desc := c.Title
		if desc == "" {
			desc = describeTarget(c)
		}
		out = append(out, cobra.CompletionWithDesc(n, desc))
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}

// completeChangeOrTarget completes what the commands acting on an existing change take: a change
// number or a target.
func (a *app) completeChangeOrTarget(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
	changes, _ := a.completeChanges(cmd, args, toComplete)
	targets, _ := a.completeTargets(cmd, args, toComplete)
	return append(changes, targets...), cobra.ShellCompDirectiveNoFileComp
}

// withPrefix keeps the values that start with prefix.
func withPrefix(values []string, prefix string) []cobra.Completion {
	var out []cobra.Completion
	for _, v := range values {
		if strings.HasPrefix(v, prefix) {
			out = append(out, v)
		}
	}
	return out
}

// registerCompletions completes --change and --base wherever a command has them, under cmd and
// its subcommands, and arguments that have no completion of their own complete nothing rather
// than files.
func (a *app) registerCompletions(cmd *cobra.Command) {
	if cmd.Flags().Lookup("change") != nil {
		cmd.RegisterFlagCompletionFunc("change", a.completeChanges)
	}
	if cmd.Flags().Lookup("base") != nil {
		cmd.RegisterFlagCompletionFunc("base", a.completeBranches)
	}
	if cmd.ValidArgsFunction == nil {
		cmd.ValidArgsFunction = cobra.NoFileCompletions
	}
	for _, c := range cmd.Commands() {
		a.registerCompletions(c)
	}
}
