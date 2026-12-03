package cli

import (
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/chancez/gr/internal/git"
	"github.com/chancez/gr/internal/review"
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

// completionService opens the service to read from, without asking git whether changes moved.
func (a *app) completionService(cmd *cobra.Command) (*review.Service, error) {
	a.sync = false
	svc, err := a.service(cmd.Context())
	if err != nil {
		cobra.CompErrorln(err.Error())
	}
	return svc, err
}

// completionChange finds the change a command line names, by --change or target, else the
// current branch's.
func (a *app) completionChange(cmd *cobra.Command, target string) (*review.Service, store.Change, store.Revision, error) {
	var f changeRef
	if flag := cmd.Flags().Lookup("change"); flag != nil {
		f.change = flag.Value.String()
	}
	if _, err := a.completionService(cmd); err != nil {
		return nil, store.Change{}, store.Revision{}, err
	}
	svc, c, rev, err := a.findChange(cmd.Context(), f, target, false)
	if err != nil {
		cobra.CompErrorln(err.Error())
	}
	return svc, c, rev, err
}

// completeThreads completes the refs of the change's threads not in one of skip and not already
// given, with their first lines.
func (a *app) completeThreads(skip ...store.ThreadState) cobra.CompletionFunc {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		svc, change, _, err := a.completionChange(cmd, "")
		if err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		threads, err := svc.Threads(cmd.Context(), change, review.ThreadFilter{})
		if err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		hash := ""
		if strings.HasPrefix(toComplete, "#") {
			hash = "#"
		}
		var out []cobra.Completion
		for _, t := range threads {
			ref := t.Ref()
			if !t.Summary {
				ref = hash + ref
			}
			if slices.Contains(skip, t.State) || slices.Contains(args, ref) || !strings.HasPrefix(ref, toComplete) {
				continue
			}
			var first string
			if len(t.Comments) > 0 {
				first, _, _ = strings.Cut(strings.TrimSpace(t.Comments[0].Body), "\n")
			}
			out = append(out, cobra.CompletionWithDesc(ref, string(t.State)+": "+first))
		}
		return out, cobra.ShellCompDirectiveNoFileComp
	}
}

// completeCommits completes the commits of the change's latest revision, the one a [target]
// argument names if given, with their subjects.
func (a *app) completeCommits(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
	svc, _, rev, err := a.completionChange(cmd, firstArg(args))
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	commits, err := svc.Commits(cmd.Context(), rev)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var out []cobra.Completion
	for _, c := range commits {
		if sha := short(c.SHA); strings.HasPrefix(sha, toComplete) {
			out = append(out, cobra.CompletionWithDesc(sha, c.Subject()))
		}
	}
	return out, cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveKeepOrder
}

// completePaths completes the files of the commit --commit names, or of the change's whole diff.
func (a *app) completePaths(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
	ctx := cmd.Context()
	svc, _, rev, err := a.completionChange(cmd, firstArg(args))
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var files []git.FileDiff
	if commit, _ := cmd.Flags().GetString("commit"); commit != "" {
		c, err := svc.CommitInRevision(ctx, rev, commit)
		if err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		lists, err := svc.CommitFileLists(ctx, rev, []git.Commit{c})
		if err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		files = lists[c.SHA]
	} else if files, err = svc.RevisionFileList(ctx, rev); err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	paths := make([]string, 0, len(files))
	for _, f := range files {
		paths = append(paths, f.Path())
	}
	return withPrefix(paths, toComplete), cobra.ShellCompDirectiveNoFileComp
}

// completeChanges completes open changes by number, with their titles.
func (a *app) completeChanges(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
	svc, err := a.completionService(cmd)
	if err != nil {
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

// registerCompletions completes --change, --base, --commit, and -p wherever a command has them,
// under cmd and its subcommands, and arguments that have no completion of their own complete nothing rather
// than files.
func (a *app) registerCompletions(cmd *cobra.Command) {
	if cmd.Flags().Lookup("change") != nil {
		cmd.RegisterFlagCompletionFunc("change", a.completeChanges)
	}
	if cmd.Flags().Lookup("base") != nil {
		cmd.RegisterFlagCompletionFunc("base", a.completeBranches)
	}
	if cmd.Flags().Lookup("commit") != nil {
		cmd.RegisterFlagCompletionFunc("commit", a.completeCommits)
	}
	if cmd.Flags().Lookup("path") != nil {
		cmd.RegisterFlagCompletionFunc("path", a.completePaths)
	}
	if cmd.ValidArgsFunction == nil {
		cmd.ValidArgsFunction = cobra.NoFileCompletions
	}
	for _, c := range cmd.Commands() {
		a.registerCompletions(c)
	}
}
