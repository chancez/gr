package tui

import (
	"fmt"
	"image/color"
	"log/slog"
	"strings"
	"time"

	"github.com/chancez/gr/internal/store"
	"github.com/chancez/gr/internal/tui/look"
	"github.com/charmbracelet/x/ansi"
)

func (m *model) setStatus(format string, args ...any) {
	m.status, m.statusErr, m.statusAt = fmt.Sprintf(format, args...), false, time.Now()
}

func (m *model) setError(err error) {
	slog.Warn("tui error", "err", err)
	m.status, m.statusErr, m.statusAt = err.Error(), true, time.Now()
}

// expireStatus clears a message once it has been shown long enough. A pending two-key command
// keeps its prompt.
func (m *model) expireStatus(now time.Time) {
	if m.status == "" || m.pending != "" {
		return
	}
	ttl := statusTTL
	if m.statusErr {
		ttl = errorTTL
	}
	if now.Sub(m.statusAt) >= ttl {
		m.status = ""
	}
}

func (m *model) renderStatus() string {
	th := m.r.th
	switch m.mode {
	case modeSearch, modeFilter, modeLinkPR:
		return m.renderPrompt(m.width)
	case modeVerdict:
		t := theVerdict.Target(verdictSubject{})
		spans := append([]look.Span{look.Heading("Submit review: ")}, m.controls("verdict", modeVerdict, t,
			button(actVerdictApprove, look.GlyphApprove, "Approve"),
			button(actVerdictRequestChanges, look.GlyphRequestChanges, "Request changes"),
			button(actVerdictComment, look.GlyphVerdictComment, "Comment"),
			button(actVerdictCancel, look.GlyphCancel, "Cancel"))...)
		spans = append(append(spans, look.Default("  ")), look.Hint("A R C", "skip the summary")...)
		return th.DrawCut(look.Plain, m.width, spans...)
	}
	if m.picking && m.mode == modeNormal {
		return m.renderPicking()
	}
	d := m.data
	text := fmt.Sprintf("#%d rev %d", d.change.Seq, d.revision.Seq)
	if d.change.State != store.ChangeOpen {
		text += " " + string(d.change.State)
	}
	left := []look.Span{look.Text(text)}
	if _, ok := d.draft(); ok {
		left = append(left, look.Draft(" draft"))
	}
	left = append(left, look.Text(" "+m.reviewProgress()))
	if m.autoAdvance {
		left = append(left, look.Mode(" auto-advance"))
	}
	if d.opts.ignoreSpace {
		left = append(left, look.Mode(" whitespace hidden"))
	}
	if d.baseRewritten {
		left = append(left, look.Warning(" base rewritten"))
	}
	if d.showsUncommitted() {
		left = append(left, look.Mode(" with uncommitted"))
	}
	if m.split {
		left = append(left, look.Text(" split"))
	}
	if m.main.anchor >= 0 {
		left = append(left, look.Mode(" selecting"))
	}
	if label := m.searchLabel(); label != "" {
		left = append(left, look.Text(" "), look.Styled(func(color.Color) string { return th.Render(look.SearchMatch, look.Text(label)) }),
			look.Text(" "))
		left = append(left, look.Hint("esc", "clears")...)
	}
	l := th.Render(look.Plain, left...)
	if m.mode == modeCompose || m.mode == modeConfirm {
		// Keys go to the comment box or the prompt, whose controls are their hints.
		return look.Fit(l, m.width)
	}
	// Fit the hints in what the left side leaves, keeping help and quit.
	right := m.renderHints(m.shortHelp(), max(m.width-ansi.StringWidth(l)-2, 10), 3)
	gap := max(m.width-ansi.StringWidth(l)-ansi.StringWidth(right)-1, 1)
	return look.Fit(l+strings.Repeat(" ", gap)+right, m.width)
}

// renderPicking is the status line while files are selected in the file list: how many, and what
// to do with them.
func (m *model) renderPicking() string {
	n := len(m.picked)
	shown, _ := m.pickedFiles()
	spans := []look.Span{look.Heading(fmt.Sprintf("%d selected  ", n))}
	spans = append(spans, m.controls("picking", modeNormal, thePicked.Target(pickedSubject{}),
		button(actHidePicked, look.GlyphNone, "Hide").disabledIf(len(shown) == 0), button(actUnhidePicked, look.GlyphNone, "Unhide"),
		button(actPickAll, look.GlyphNone, "Select all"))...)
	spans = append(spans, look.Default(" "))
	spans = append(spans, m.controls("picking", modeNormal, theSidebarPane.Target(paneSubject{}),
		button(actStopPicking, look.GlyphCancel, "Done"))...)
	spans = append(append(spans, look.Default("  ")), look.Hint("x", "selects")...)
	return m.r.th.DrawCut(look.Plain, m.width, spans...)
}

// renderConfirm draws the y/n prompt as a popup, centered in a screen of width by height, so it
// is not missed as a status line is: its lines and where they go.
func (m *model) renderConfirm(width, height int) (lines []string, x, y int) {
	th := m.r.th
	t := theConfirm.Target(confirmSubject{})
	c := m.confirm
	prompt := look.Error
	var buttons []look.Span
	if c.no != nil {
		// A choice, not a warning: its answers are its own.
		prompt = look.Warning
		buttons = m.controls("confirm", modeConfirm, t,
			button(actConfirmYes, look.GlyphNone, c.yes),
			button(actConfirmNo, look.GlyphNone, c.noLabel),
			button(actConfirmLater, look.GlyphNone, "Later"))
	} else {
		buttons = m.controls("confirm", modeConfirm, t,
			button(actConfirmYes, look.GlyphYes, "Yes"),
			button(actConfirmNo, look.GlyphNo, "No"))
	}
	w := max(ansi.StringWidth(c.prompt), ansi.StringWidth(th.Render(look.Plain, buttons...)))
	w = min(max(w+4, 40), 72, width-4)
	inner := w - 4
	var body []string
	for _, l := range look.Wrap(c.prompt, inner) {
		body = append(body, th.Draw(look.Plain, inner, prompt(l)))
	}
	body = append(body, look.Fit("", inner))
	for _, l := range th.Wrap(inner, buttons...) {
		body = append(body, th.Draw(look.Plain, inner, l...))
	}
	lines = strings.Split(th.Box(w, true).Render(strings.Join(body, "\n")), "\n")
	return lines, max((width-w)/2, 0), max((height-len(lines))/2, 0)
}
