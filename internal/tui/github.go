package tui

import (
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/chancez/gr/internal/github"
	"github.com/chancez/gr/internal/tui/look"
)

// pulledMsg is the result of pulling the change's pull request from GitHub. noPR says the branch
// has none, so one is asked for.
type pulledMsg struct {
	opMsg
	noPR bool
}

// pullGitHub pulls the change's pull request from GitHub in the background: spec's, else the one
// pulled before, else the branch's.
func (m *model) pullGitHub(spec string) tea.Cmd {
	svc, ctx, change := m.svc, m.ctx, m.data.change
	m.setStatus("pulling from GitHub...")
	return func() tea.Msg {
		pr, p, err := svc.PullFromGitHub(ctx, change, spec)
		if err != nil {
			return pulledMsg{opMsg: opMsg{err: err}, noPR: errors.Is(err, github.ErrNoPR)}
		}
		return pulledMsg{opMsg: opMsg{status: fmt.Sprintf("pulled %s: %s", pr.PR, p)}}
	}
}

// linkGitHub asks for a pull request to pull the change from, holding the one it was pulled from,
// labeled why it is asked.
func (m *model) linkGitHub(label string) tea.Cmd {
	var current string
	if pr, err := m.svc.GitHubPR(m.ctx, m.data.change); err == nil {
		current = pr.URL
	}
	return m.openPrompt(modeLinkPR, label, "number or URL", current)
}

func (m *model) linkPRKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	var spec *string
	model, cmd := m.promptKey(msg, func(s string) { spec = &s })
	if spec == nil {
		return model, cmd
	}
	if s := strings.TrimSpace(*spec); s != "" {
		return m, m.pullGitHub(s)
	}
	return m, nil
}

func (m *model) pulled(msg pulledMsg) (tea.Model, tea.Cmd) {
	if msg.noPR {
		return m, m.linkGitHub(msg.err.Error() + "; link one: ")
	}
	return m.Update(msg.opMsg)
}

// githubLine says, in the overview's details, which pull request the change was pulled from and
// when, linked to it on GitHub, with the button that pulls it again.
func (m *model) githubLine() []look.Span {
	d := m.data
	if d == nil || d.github == nil {
		return nil
	}
	pr := d.github
	ref := look.Hyperlink(fmt.Sprintf("%s/%s#%d", pr.Owner, pr.Name, pr.Number), pr.URL)
	line := append([]look.Span{look.Muted("GitHub: ")}, look.Mark(pullRequestMentions.Zone("pr"), ref)...)
	line = append(line, look.Muted(", pulled "), look.Time(pr.PulledAt), look.Default("  "))
	return append(line, m.controls("pinned", modeNormal, theChange.Target(changeSubject{}), pullButton)...)
}

// openURL opens url in the browser. Tests replace it.
var openURL = func(url string) error {
	name := "xdg-open"
	if runtime.GOOS == "darwin" {
		name = "open"
	}
	return exec.Command(name, url).Start()
}

// openInBrowser opens url in the browser, saying so.
func (m *model) openInBrowser(url string) tea.Cmd {
	return func() tea.Msg {
		if err := openURL(url); err != nil {
			return opMsg{err: fmt.Errorf("open %s: %w", url, err)}
		}
		return opMsg{status: "opened " + url}
	}
}
