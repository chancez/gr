package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/chancez/gr/internal/gittest"
)

// complete runs gr's shell completion for args, the last being the word completed, and returns
// the completions and the directive line.
func (e *cliEnv) complete(args ...string) []string {
	e.t.Helper()
	var stdout, stderr bytes.Buffer
	a := &app{stdin: strings.NewReader(""), stdout: &stdout, stderr: &stderr, logPath: e.log}
	defer a.close()
	cmd := a.rootCommand()
	cmd.SetArgs(append([]string{"__complete", "--db", e.db, "-C", e.repo.Dir, "--author", "Human"}, args...))
	if err := cmd.ExecuteContext(e.t.Context()); err != nil {
		e.t.Fatalf("gr __complete %s: %v\n%s", strings.Join(args, " "), err, stderr.String())
	}
	return strings.Split(strings.TrimSuffix(stdout.String(), "\n"), "\n")
}

func TestComplete(t *testing.T) {
	e := newCLIEnv(t)
	e.repo.Write("f.txt", gittest.Lines("a"))
	e.repo.Commit("root")
	e.repo.Git("checkout", "-q", "-b", "feature")
	e.repo.Write("f.txt", gittest.Lines("b"))
	commit := e.repo.Commit("b")
	e.repo.Git("branch", "fix")
	e.run("Human", "review")
	e.run("Human", "change", "title", "Feature work")
	e.run("Human", "comment", "--commit", commit, "-p", "f.txt", "-l", "1", "-m", "why?\nmore")
	e.run("Human", "comment", "-m", "overall")
	e.run("Human", "submit", "-m", "summary")
	e.run("Human", "resolve", "2")

	tests := []struct {
		args []string
		want []string
	}{{
		args: []string{"review", ""},
		want: []string{"feature", "fix", "main", ":4"},
	}, {
		args: []string{"review", "f"},
		want: []string{"feature", "fix", ":4"},
	}, {
		args: []string{"review", "main..fe"},
		want: []string{"main..feature", ":4"},
	}, {
		args: []string{"review", "main...fi"},
		want: []string{"main...fix", ":4"},
	}, {
		// One target only.
		args: []string{"review", "main", ""},
		want: []string{":4"},
	}, {
		args: []string{"change", "show", ""},
		want: []string{"1\tFeature work", "feature", "fix", "main", ":4"},
	}, {
		args: []string{"change", "show", "#"},
		want: []string{"#1\tFeature work", ":4"},
	}, {
		args: []string{"change", "base", ""},
		want: []string{"feature", "fix", "main", ":4"},
	}, {
		args: []string{"change", "base", "main", "1"},
		want: []string{"1\tFeature work", ":4"},
	}, {
		args: []string{"threads", "--change", ""},
		want: []string{"1\tFeature work", ":4"},
	}, {
		args: []string{"comment", "--base", "m"},
		want: []string{"main", ":4"},
	}, {
		args: []string{"thread", ""},
		want: []string{"r1\topen: summary", "1\topen: why?", "2\tresolved: overall", ":4"},
	}, {
		args: []string{"thread", "#"},
		want: []string{"#1\topen: why?", "#2\tresolved: overall", ":4"},
	}, {
		args: []string{"resolve", ""},
		want: []string{"r1\topen: summary", "1\topen: why?", ":4"},
	}, {
		// Each thread once.
		args: []string{"reopen", "1", ""},
		want: []string{"2\tresolved: overall", ":4"},
	}, {
		args: []string{"delete", "--thread", "2"},
		want: []string{"2\tresolved: overall", ":4"},
	}, {
		args: []string{"comment", "--commit", ""},
		want: []string{short(commit) + "\tb", ":36"},
	}, {
		args: []string{"mark", "-p", ""},
		want: []string{"f.txt", ":4"},
	}, {
		args: []string{"mark", "--commit", commit, "-p", ""},
		want: []string{"/COMMIT_MSG", "f.txt", ":4"},
	}, {
		args: []string{"comment", "--side", ""},
		want: []string{"old", "new", ":4"},
	}, {
		args: []string{"threads", "--state", ""},
		want: []string{"open", "addressed", "resolved", ":4"},
	}, {
		args: []string{"change", "list", ""},
		want: []string{":4"},
	}}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			if diff := cmp.Diff(tt.want, e.complete(tt.args...)); diff != "" {
				t.Errorf("completions mismatch (-want +got):\n%s", diff)
			}
		})
	}
}
