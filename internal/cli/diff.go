package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/chancez/gr/internal/git"
	"github.com/chancez/gr/internal/review"
	"github.com/chancez/gr/internal/store"
)

// diffJSON is what a change's whole diff, or one of its commits, changes: files and their hunks,
// for an editor to show where threads can go.
type diffJSON struct {
	Change   int `json:"change"`
	Revision int `json:"revision"`
	// From and To are the commits diffed: the revision's base and head, or a commit's parent and
	// the commit. From is empty for a root commit.
	From   string     `json:"from"`
	To     string     `json:"to"`
	Commit string     `json:"commit,omitempty"`
	Files  []fileJSON `json:"files"`
}

type fileJSON struct {
	Path    string `json:"path"`
	OldPath string `json:"old_path,omitempty"`
	Status  string `json:"status"`
	OldBlob string `json:"old_blob,omitempty"`
	NewBlob string `json:"new_blob,omitempty"`
	Binary  bool   `json:"binary"`
	Added   int    `json:"added"`
	Deleted int    `json:"deleted"`
	// Reviewed is whether the author marked the file reviewed, in the commit or the whole diff.
	Reviewed bool `json:"reviewed"`
	// Ignored is whether an ignore file matches the file, as the TUI collapses it.
	Ignored bool       `json:"ignored"`
	Hunks   []hunkJSON `json:"hunks"`
}

type hunkJSON struct {
	OldStart int    `json:"old_start"`
	OldLines int    `json:"old_lines"`
	NewStart int    `json:"new_start"`
	NewLines int    `json:"new_lines"`
	Section  string `json:"section,omitempty"`
}

func (a *app) diffCommand() *cobra.Command {
	var cf changeFlags
	var commit string
	var paths []string
	cmd := &cobra.Command{
		Use:   "diff [target]",
		Short: "List the files and hunks of a change's whole diff, or of one of its commits",
		Long: `List the files a change's whole diff changes, with their hunks: the lines a thread can go on.
With --commit, the files of that commit, its message first as ` + review.CommitMsgPath + `. -p narrows
it to files.`,
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeArgs(a.completeTargets),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			svc, change, rev, err := a.resolveChange(ctx, cf, firstArg(args))
			if err != nil {
				return err
			}
			out, err := diffOf(ctx, svc, change, rev, commit, paths)
			if err != nil {
				return err
			}
			if a.json {
				return a.printJSON(out)
			}
			for _, f := range out.Files {
				fmt.Fprintf(a.stdout, "%-8s +%d -%d %s\n", f.Status, f.Added, f.Deleted, f.Path)
			}
			return nil
		},
	}
	cf.register(cmd)
	a.syncFlag(cmd)
	cmd.Flags().StringVar(&commit, "commit", "", "a commit of the change")
	cmd.Flags().StringArrayVarP(&paths, "path", "p", nil, "only this file; repeatable")
	return cmd
}

func diffOf(ctx context.Context, svc *review.Service, change store.Change, rev store.Revision, commit string, paths []string) (diffJSON, error) {
	marks, err := svc.Marks(ctx, change)
	if err != nil {
		return diffJSON{}, err
	}
	out := diffJSON{Change: change.Seq, Revision: rev.Seq, From: rev.BaseSHA, To: rev.HeadSHA, Files: []fileJSON{}}
	var files []git.FileDiff
	reviewed := func(f git.FileDiff) bool { return marks[review.DiffFileMark(f)] }
	if commit == "" {
		if files, err = svc.RevisionFiles(ctx, rev, git.DiffOptions{}); err != nil {
			return diffJSON{}, err
		}
	} else {
		c, err := svc.CommitInRevision(ctx, rev, commit)
		if err != nil {
			return diffJSON{}, err
		}
		if files, err = svc.CommitFiles(ctx, c, git.DiffOptions{}); err != nil {
			return diffJSON{}, err
		}
		out.Commit, out.To = c.SHA, c.SHA
		out.From = ""
		if len(c.Parents) > 0 {
			out.From = c.Parents[0]
		}
		reviewed = func(f git.FileDiff) bool { return marks.FileReviewed(c.SHA, f) }
	}
	var filePaths []string
	for _, f := range files {
		filePaths = append(filePaths, f.Path())
	}
	ignored, err := svc.Ignored(ctx, rev.HeadSHA, filePaths)
	if err != nil {
		return diffJSON{}, err
	}
	for _, p := range paths {
		if _, ok := fileByPath(files, p); !ok {
			return diffJSON{}, fmt.Errorf("%s is not in the diff", p)
		}
	}
	for _, f := range files {
		if len(paths) > 0 && !pathIn(paths, f) {
			continue
		}
		fj := fileJSON{
			Path:     f.Path(),
			Status:   string(f.Status),
			OldBlob:  f.OldBlob,
			NewBlob:  f.NewBlob,
			Binary:   f.Binary,
			Added:    f.Added,
			Deleted:  f.Deleted,
			Reviewed: reviewed(f),
			Ignored:  f.Path() != review.CommitMsgPath && ignored.Match(f.Path()),
			Hunks:    []hunkJSON{},
		}
		if f.OldPath != f.Path() {
			fj.OldPath = f.OldPath
		}
		for _, h := range f.Hunks {
			fj.Hunks = append(fj.Hunks, hunkJSON{
				OldStart: h.OldStart,
				OldLines: h.OldLines,
				NewStart: h.NewStart,
				NewLines: h.NewLines,
				Section:  h.Section,
			})
		}
		out.Files = append(out.Files, fj)
	}
	return out, nil
}

// pathIn reports whether f's new or old path is one of paths.
func pathIn(paths []string, f git.FileDiff) bool {
	for _, p := range paths {
		if f.NewPath == p || f.OldPath == p {
			return true
		}
	}
	return false
}
