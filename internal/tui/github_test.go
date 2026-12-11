package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/google/go-cmp/cmp"
)

// fakeGH puts a gh on PATH that answers pr view with the fixture's pull request, or with none
// for the branch while noPR exists, and api graphql with the fixture, logging each call's arguments.
func fakeGH(t *testing.T) (log, noPR string) {
	t.Helper()
	dir := t.TempDir()
	fixture, err := filepath.Abs("../github/testdata/pr.json")
	if err != nil {
		t.Fatal(err)
	}
	log, noPR = filepath.Join(dir, "log"), filepath.Join(dir, "nopr")
	script := `#!/bin/sh
echo "$1 $2 $3" >> ` + log + `
case "$1 $2" in
"pr view")
	if [ -e ` + noPR + ` ] && [ "$3" = feature ]; then echo "no pull requests found for branch \"$3\"" >&2; exit 1; fi
	echo https://github.com/acme/widgets/pull/7 ;;
"api graphql") cat ` + fixture + ` ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log, noPR
}

func calls(t *testing.T, log string) []string {
	t.Helper()
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

// A branch with no pull request asks for one to link, and pulling it shows it in the overview,
// to pull again from.
func TestPullFromGitHub(t *testing.T) {
	log, noPR := fakeGH(t)
	if err := os.WriteFile(noPR, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	e := newTUIEnv(t)
	e.openNav("Overview")

	e.drain(actPullGitHub.Run(e.m, changeSubject{}))
	if e.m.mode != modeLinkPR {
		t.Fatalf("no pull request found left mode %d, want the link prompt", e.m.mode)
	}
	if bar := e.screen(); !strings.Contains(bar, "no pull request for feature; link one:") {
		t.Errorf("link prompt does not say why:\n%s", bar)
	}
	e.typeText("7")
	_, cmd := e.m.Update(keyMsg("enter"))
	e.drain(cmd)
	if want := "pulled acme/widgets#7: 3 reviews, 7 threads, 8 comments (5 outdated)"; e.m.status != want {
		t.Errorf("status after linking = %q, want %q", e.m.status, want)
	}
	if screen := e.screen(); !strings.Contains(screen, "GitHub: acme/widgets#7, pulled") {
		t.Errorf("overview does not show the pull request:\n%s", screen)
	}

	// Pulling again uses the link, without looking the pull request up.
	if err := os.Remove(noPR); err != nil {
		t.Fatal(err)
	}
	e.drain(actPullGitHub.Run(e.m, changeSubject{}))
	if want := "pulled acme/widgets#7: 0 reviews, 0 threads, 0 comments"; e.m.status != want {
		t.Errorf("status after pulling again = %q, want %q", e.m.status, want)
	}
	// The pull request links to GitHub, and a right click on it offers what to do with it.
	if frame := e.m.render(); !strings.Contains(frame, "\x1b]8;;https://github.com/acme/widgets/pull/7") {
		t.Errorf("the pull request is not a hyperlink:\n%q", frame)
	}
	x, y := -1, -1
	for i, line := range strings.Split(e.screen(), "\n") {
		if j := strings.Index(line, "acme/widgets#7"); j >= 0 && strings.Contains(line, "GitHub:") {
			x, y = ansi.StringWidth(line[:j]), i
		}
	}
	if y < 0 {
		t.Fatalf("no pull request on screen:\n%s", e.screen())
	}
	_, cmd = e.m.Update(tea.MouseClickMsg{X: x + 2, Y: y, Button: tea.MouseRight})
	e.drain(cmd)
	if e.m.mode != modePicker {
		t.Fatalf("right click on the pull request opened no menu: mode %d", e.m.mode)
	}
	var titles []string
	for _, it := range e.m.picker.items {
		titles = append(titles, it.value)
	}
	wantMenu := []string{"open in browser", "pull from GitHub", "link another pull request"}
	if diff := cmp.Diff(wantMenu, titles); diff != "" {
		t.Errorf("pull request menu mismatch (-want +got):\n%s", diff)
	}
	var opened []string
	openURL = func(url string) error { opened = append(opened, url); return nil }
	t.Cleanup(func() { openURL = nil })
	_, cmd = e.m.Update(keyMsg("enter"))
	e.drain(cmd)
	if diff := cmp.Diff([]string{"https://github.com/acme/widgets/pull/7"}, opened); diff != "" {
		t.Errorf("opened mismatch (-want +got):\n%s", diff)
	}

	want := []string{"pr view feature", "pr view 7", "api graphql -F", "api graphql -F"}
	if diff := cmp.Diff(want, calls(t, log)); diff != "" {
		t.Errorf("gh calls mismatch (-want +got):\n%s", diff)
	}
}
