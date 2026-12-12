package cli

import (
	"context"
	_ "embed"
	"encoding/json/v2"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/chancez/gr/internal/anchor"
	"github.com/chancez/gr/internal/review"
	"github.com/chancez/gr/internal/store"
)

//go:embed walkthrough.schema.json
var walkthroughSchema string

// walkthroughInput is what gr walkthrough set reads, as walkthrough.schema.json describes.
type walkthroughInput struct {
	Title      string         `json:"title"`
	Summary    string         `json:"summary"`
	Chapters   []chapterInput `json:"chapters"`
	Conclusion string         `json:"conclusion"`
}

type chapterInput struct {
	Title   string      `json:"title"`
	Summary string      `json:"summary"`
	Stops   []stopInput `json:"stops"`
}

type stopInput struct {
	Title      string          `json:"title"`
	Body       string          `json:"body"`
	Importance string          `json:"importance"`
	Locations  []locationInput `json:"locations"`
}

type locationInput struct {
	Commit string `json:"commit"`
	Path   string `json:"path"`
	Lines  string `json:"lines"`
	Side   string `json:"side"`
}

// parseWalkthrough reads a walkthrough's JSON, refusing fields the format does not have, so a
// misspelt one is not silently dropped.
func parseWalkthrough(data []byte) (review.NewWalkthrough, error) {
	var in walkthroughInput
	if err := json.Unmarshal(data, &in, json.RejectUnknownMembers(true)); err != nil {
		return review.NewWalkthrough{}, fmt.Errorf("read walkthrough: %w; see gr walkthrough schema", err)
	}
	nw := review.NewWalkthrough{Title: in.Title, Summary: in.Summary, Conclusion: in.Conclusion}
	for ci, c := range in.Chapters {
		nc := review.NewChapter{Title: c.Title, Summary: c.Summary}
		for si, s := range c.Stops {
			ns := review.NewStop{Title: s.Title, Body: s.Body, Importance: store.Importance(s.Importance)}
			for li, l := range s.Locations {
				nl := review.NewLocation{Commit: l.Commit, Path: l.Path, Side: anchor.Side(l.Side)}
				if l.Lines != "" {
					var err error
					if nl.StartLine, nl.EndLine, err = parseLines(l.Lines); err != nil {
						return review.NewWalkthrough{}, fmt.Errorf("chapter %d, stop %d, location %d: %w", ci+1, si+1, li+1, err)
					}
				}
				ns.Locations = append(ns.Locations, nl)
			}
			nc.Stops = append(nc.Stops, ns)
		}
		nw.Chapters = append(nw.Chapters, nc)
	}
	return nw, nil
}

type walkthroughJSON struct {
	Title   string     `json:"title"`
	Summary string     `json:"summary,omitempty"`
	Author  authorJSON `json:"author"`
	// Revision is the revision it was written on; its locations are shown on Revision.
	WrittenOn int           `json:"written_on"`
	Revision  int           `json:"revision"`
	Chapters  []chapterJSON `json:"chapters"`
	// Conclusion is the tour's last page.
	Conclusion string    `json:"conclusion,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type chapterJSON struct {
	Title   string     `json:"title"`
	Summary string     `json:"summary,omitempty"`
	Stops   []stopJSON `json:"stops"`
}

type stopJSON struct {
	Title      string             `json:"title"`
	Body       string             `json:"body,omitempty"`
	Importance string             `json:"importance"`
	Locations  []stopLocationJSON `json:"locations"`
}

type stopLocationJSON struct {
	locationJSON
	// Outdated is set when the location could not be moved onto the latest revision: it is where
	// it was written.
	Outdated bool `json:"outdated"`
}

func (l *lookups) walkthrough(ctx context.Context, w review.WalkthroughView) (walkthroughJSON, error) {
	written, err := l.revision(ctx, w.RevisionID)
	if err != nil {
		return walkthroughJSON{}, err
	}
	out := walkthroughJSON{
		Title:      w.Title,
		Summary:    w.Summary,
		Author:     toAuthor(w.Author),
		WrittenOn:  written,
		Revision:   w.Revision.Seq,
		Chapters:   []chapterJSON{},
		Conclusion: w.Conclusion,
		CreatedAt:  w.CreatedAt,
		UpdatedAt:  w.UpdatedAt,
	}
	for _, c := range w.Chapters {
		out.Chapters = append(out.Chapters, chapterJSON{Title: c.Title, Summary: c.Summary, Stops: []stopJSON{}})
	}
	for _, s := range w.Stops {
		sj := stopJSON{Title: s.Stop.Title, Body: s.Stop.Body, Importance: string(s.Stop.Importance), Locations: []stopLocationJSON{}}
		for _, lv := range s.Locations {
			rev, err := l.revision(ctx, lv.RevisionID)
			if err != nil {
				return walkthroughJSON{}, err
			}
			loc := lv.Location
			sj.Locations = append(sj.Locations, stopLocationJSON{
				locationJSON: locationJSON{
					Scope: string(loc.Scope), Revision: rev, Commit: loc.Commit, Path: loc.Path, Side: string(loc.Side),
					StartLine: loc.StartLine, EndLine: loc.EndLine, Lines: loc.Lines,
				},
				Outdated: lv.Outdated,
			})
		}
		stops := &out.Chapters[s.Chapter].Stops
		*stops = append(*stops, sj)
	}
	return out, nil
}

func (a *app) walkthroughCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "walkthrough",
		Short: "Write or read a change's walkthrough, a guided tour of it for reviewers",
		Long: `A walkthrough is a guided tour of a change, written by its author for reviewers: why it was
made, then chapters of stops, each explaining what to see at a commit, a file, or lines. A
change has at most one. In the TUI, . tours it, showing each stop where its code is.`,
	}

	var setCF changeFlags
	var file string
	set := &cobra.Command{
		Use:   "set [target]",
		Short: "Set the change's walkthrough from JSON, replacing the one it had",
		Long: `Set the change's walkthrough from JSON, replacing the one it had. gr walkthrough schema prints
the format. Locations are checked against the change's latest revision, and anchored there as
comments are, so they follow the code through later revisions. Every problem is listed at once.`,
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeArgs(a.completeTargets),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			var data []byte
			var err error
			switch file {
			case "":
				return fmt.Errorf(`no walkthrough: pass -F with a file, or - for stdin`)
			case "-":
				data, err = io.ReadAll(a.stdin)
			default:
				data, err = os.ReadFile(file)
			}
			if err != nil {
				return err
			}
			nw, err := parseWalkthrough(data)
			if err != nil {
				return err
			}
			svc, change, _, err := a.resolveChange(ctx, setCF, firstArg(args))
			if err != nil {
				return err
			}
			w, err := svc.SetWalkthrough(ctx, change, nw)
			if err != nil {
				return err
			}
			stops := 0
			for _, c := range w.Chapters {
				stops += len(c.Stops)
			}
			fmt.Fprintf(a.stderr, "set the walkthrough of change #%d: %d chapters, %d stops\n", change.Seq, len(w.Chapters), stops)
			return nil
		},
	}
	setCF.register(set)
	set.Flags().StringVarP(&file, "file", "F", "", `read the walkthrough from a file, "-" for stdin`)
	set.Annotations = map[string]string{writesAsAuthor: "true"}

	var showCF changeFlags
	show := &cobra.Command{
		Use:               "show [target]",
		Short:             "Show the change's walkthrough, its locations on the latest revision",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeArgs(a.completeTargets),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			svc, change, _, err := a.resolveChange(ctx, showCF, firstArg(args))
			if err != nil {
				return err
			}
			w, ok, err := svc.Walkthrough(ctx, change)
			if err != nil {
				return err
			}
			if !ok {
				return fmt.Errorf("change #%d has no walkthrough; set one with gr walkthrough set", change.Seq)
			}
			out, err := newLookups(svc).walkthrough(ctx, w)
			if err != nil {
				return err
			}
			if a.json {
				return a.printJSON(out)
			}
			printWalkthrough(a.stdout, out)
			return nil
		},
	}
	showCF.register(show)
	a.syncFlag(show)

	var deleteCF changeFlags
	del := &cobra.Command{
		Use:               "delete [target]",
		Short:             "Delete the change's walkthrough",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeArgs(a.completeTargets),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			svc, change, _, err := a.resolveChange(ctx, deleteCF, firstArg(args))
			if err != nil {
				return err
			}
			if err := svc.DeleteWalkthrough(ctx, change); err != nil {
				return err
			}
			fmt.Fprintf(a.stderr, "deleted the walkthrough of change #%d\n", change.Seq)
			return nil
		},
	}
	deleteCF.register(del)
	del.Annotations = map[string]string{writesAsAuthor: "true"}

	schema := &cobra.Command{
		Use:   "schema",
		Short: "Print the JSON Schema of what gr walkthrough set reads",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			_, err := io.WriteString(a.stdout, walkthroughSchema)
			return err
		},
	}

	cmd.AddCommand(set, show, del, schema)
	return cmd
}

func printWalkthrough(w io.Writer, out walkthroughJSON) {
	fmt.Fprintf(w, "%s\n", out.Title)
	fmt.Fprintf(w, "by %s, written on revision %d", out.Author.Name, out.WrittenOn)
	if out.Revision != out.WrittenOn {
		fmt.Fprintf(w, ", shown on revision %d", out.Revision)
	}
	fmt.Fprintln(w)
	if s := strings.TrimSpace(out.Summary); s != "" {
		fmt.Fprintf(w, "\n%s\n", indent(s, ""))
	}
	for ci, c := range out.Chapters {
		fmt.Fprintf(w, "\n%d. %s\n", ci+1, c.Title)
		if s := strings.TrimSpace(c.Summary); s != "" {
			fmt.Fprintf(w, "%s\n", indent(s, "   "))
		}
		for si, s := range c.Stops {
			fmt.Fprintf(w, "\n   %d.%d %s", ci+1, si+1, s.Title)
			if s.Importance != string(store.ImportanceNormal) {
				fmt.Fprintf(w, " [%s]", s.Importance)
			}
			fmt.Fprintln(w)
			for _, l := range s.Locations {
				fmt.Fprintf(w, "       at %s", describeLocation(store.Location{
					Scope:  store.Scope(l.Scope),
					Commit: l.Commit,
					Anchor: anchor.Anchor{Path: l.Path, Side: anchor.Side(l.Side), StartLine: l.StartLine, EndLine: l.EndLine},
				}))
				if l.Outdated {
					fmt.Fprintf(w, " (outdated)")
				}
				fmt.Fprintln(w)
			}
			if b := strings.TrimSpace(s.Body); b != "" {
				fmt.Fprintf(w, "%s\n", indent(b, "       "))
			}
		}
	}
	if c := strings.TrimSpace(out.Conclusion); c != "" {
		fmt.Fprintf(w, "\nWrapping up\n%s\n", indent(c, "   "))
	}
}
