package cli

import (
	"encoding/json/v2"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/chancez/gr/internal/gittest"
	"github.com/chancez/gr/internal/review"
)

func TestGitHubPullFromFile(t *testing.T) {
	e := newCLIEnv(t)
	e.repo.Write("a.go", gittest.Lines(gittest.Numbered(10)...))
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	lines := gittest.Numbered(10)
	lines[4] = "changed 5"
	e.repo.Write("a.go", gittest.Lines(lines...), "b.go", gittest.Lines("b 1", "b 2", "b 3"))
	e.repo.Commit("change line 5")
	human := "Human <h@example.com>"

	pull := func(want pulledJSON) {
		t.Helper()
		var got pulledJSON
		if err := json.Unmarshal([]byte(e.run(human, "github", "pull", "--from-file", "../github/testdata/pr.json", "--json")), &got); err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("pull mismatch (-want +got):\n%s", diff)
		}
	}
	pr := pulledJSON{PR: "acme/widgets#7", URL: "https://github.com/acme/widgets/pull/7"}
	first := pr
	// The fixture's head is not this repository's, so the lines GitHub mapped are not used.
	first.Pulled = review.Pulled{Reviews: 3, Threads: 7, Comments: 8, Outdated: 2}
	pull(first)
	pull(pr)
}
