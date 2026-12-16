package cli

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/chancez/gr/internal/gittest"
)

func TestDiff(t *testing.T) {
	e := newCLIEnv(t)
	e.repo.Write("a.txt", gittest.Lines("a", "b", "c"), "gen.txt", gittest.Lines("g"), ".gitattributes", "b.txt linguist-vendored\n")
	root := e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Write("a.txt", gittest.Lines("a", "B", "c"), "gen.txt", gittest.Lines("G"))
	first := e.repo.Commit("change both")
	e.repo.Write("b.txt", gittest.Lines("new"))
	second := e.repo.Commit("add b")
	if err := os.WriteFile(filepath.Join(e.repo.Dir, ".grignore"), []byte("gen.txt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	blob := func(rev, path string) string { return strings.TrimSpace(e.repo.Git("rev-parse", rev+":"+path)) }
	agent := "agent"
	e.run(agent, "mark", "-p", "b.txt")

	var got diffJSON
	if err := json.Unmarshal([]byte(e.run(agent, "diff", "--json")), &got); err != nil {
		t.Fatal(err)
	}
	want := diffJSON{
		Change:   1,
		Revision: 1,
		From:     root,
		To:       second,
		Files: []fileJSON{
			{
				Path:    "a.txt",
				Status:  "modified",
				OldBlob: blob(root, "a.txt"),
				NewBlob: blob(second, "a.txt"),
				Added:   1,
				Deleted: 1,
				Hunks:   []hunkJSON{{OldStart: 1, OldLines: 3, NewStart: 1, NewLines: 3}},
			},
			{
				Path:     "b.txt",
				Status:   "added",
				NewBlob:  blob(second, "b.txt"),
				Added:    1,
				Reviewed: true,
				Ignored:  true,
				Hunks:    []hunkJSON{{NewStart: 1, NewLines: 1}},
			},
			{
				Path:    "gen.txt",
				Status:  "modified",
				OldBlob: blob(root, "gen.txt"),
				NewBlob: blob(second, "gen.txt"),
				Added:   1,
				Deleted: 1,
				Ignored: true,
				Hunks:   []hunkJSON{{OldStart: 1, OldLines: 1, NewStart: 1, NewLines: 1}},
			},
		},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("diff --json mismatch (-want +got):\n%s", diff)
	}

	e.run(agent, "mark", "--commit", first, "-p", "a.txt")
	var commit diffJSON
	if err := json.Unmarshal([]byte(e.run(agent, "diff", "--json", "--commit", first, "-p", "a.txt")), &commit); err != nil {
		t.Fatal(err)
	}
	wantCommit := diffJSON{
		Change:   1,
		Revision: 1,
		From:     root,
		To:       first,
		Commit:   first,
		Files: []fileJSON{{
			Path:     "a.txt",
			Status:   "modified",
			OldBlob:  blob(root, "a.txt"),
			NewBlob:  blob(first, "a.txt"),
			Added:    1,
			Deleted:  1,
			Reviewed: true,
			Hunks:    []hunkJSON{{OldStart: 1, OldLines: 3, NewStart: 1, NewLines: 3}},
		}},
	}
	if diff := cmp.Diff(wantCommit, commit); diff != "" {
		t.Errorf("diff --json --commit mismatch (-want +got):\n%s", diff)
	}

	wantText := "modified +1 -1 a.txt\n" +
		"added    +1 -0 b.txt\n" +
		"modified +1 -1 gen.txt\n"
	if got := e.run(agent, "diff"); got != wantText {
		t.Errorf("diff = %q, want %q", got, wantText)
	}
	if err := e.runErr(agent, "diff", "-p", "missing.txt"); err.Error() != "missing.txt is not in the diff" {
		t.Errorf("diff -p missing.txt: %v", err)
	}
}
