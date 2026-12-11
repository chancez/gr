package tui

import (
	"errors"
	"fmt"
	"image/color"

	"github.com/chancez/gr/internal/review"
	"github.com/chancez/gr/internal/store"
	"github.com/chancez/gr/internal/tui/look"
)

// tour is where a tour of the change's walkthrough is: at its introduction when stop is -1, else
// at location loc of stop, or at the stop alone when it has no locations.
type tour struct {
	stop int
	loc  int
}

var errNoWalkthrough = errors.New("this change has no walkthrough; its author writes one with gr walkthrough set")

// stepTour moves the tour a step on, or back with dir -1: through each stop's locations, then to
// the next stop. With no tour, it starts one at its introduction.
func (m *model) stepTour(dir int) {
	w := m.data.walkthrough
	if w == nil {
		m.setError(errNoWalkthrough)
		return
	}
	if m.tour == nil {
		m.tour = &tour{stop: -1}
		m.showTourStep()
		return
	}
	t := *m.tour
	locs := func(stop int) int {
		if stop < 0 {
			return 1
		}
		return max(len(w.Stops[stop].Locations), 1)
	}
	t.loc += dir
	switch {
	case t.loc >= locs(t.stop):
		t.stop, t.loc = t.stop+1, 0
	case t.loc < 0:
		t.stop--
		t.loc = locs(t.stop) - 1
	}
	if t.stop >= len(w.Stops) {
		m.setStatus("that was the walkthrough's last stop; ; ends the tour")
		return
	}
	if t.stop < -1 {
		return
	}
	*m.tour = t
	m.showTourStep()
}

// endTour stops touring, leaving the view where the tour was.
func (m *model) endTour() {
	if m.tour == nil {
		return
	}
	m.tour = nil
	m.relayout(false)
	m.setStatus("tour ended; . starts it again")
}

// clampTour keeps the tour on a stop the walkthrough still has after a reload, and ends it when
// the walkthrough is gone.
func (m *model) clampTour() {
	t := m.tour
	if t == nil {
		return
	}
	w := m.data.walkthrough
	if w == nil {
		m.tour = nil
		return
	}
	t.stop = min(t.stop, len(w.Stops)-1)
	if t.stop >= 0 {
		t.loc = min(t.loc, max(len(w.Stops[t.stop].Locations)-1, 0))
	}
}

// showTourStep shows where the tour is: its panel pinned over the main pane, and the location's
// lines selected in their commit or diff.
func (m *model) showTourStep() {
	m.relayout(false)
	t := m.tour
	if t.stop < 0 {
		return
	}
	st := m.data.walkthrough.Stops[t.stop]
	if t.loc < len(st.Locations) {
		m.openLocation(st.Locations[t.loc])
	}
}

// openLocation shows a stop's location: its lines selected in the commit or whole diff, its file,
// or its commit. An outdated one is shown about where it was, in the whole diff.
func (m *model) openLocation(lv review.LocationView) {
	loc := lv.Location
	target := -1
	for i, v := range m.views {
		switch {
		case loc.Scope == store.ScopeCommit && v.kind == viewCommit && v.commit.SHA == loc.Commit:
			target = i
		case v.kind == viewDiff && target < 0 && (loc.Scope == store.ScopeDiff || lv.Outdated):
			target = i
		}
	}
	if target < 0 {
		m.setError(fmt.Errorf("the stop's commit %s is no longer in the change", shortSHA(loc.Commit)))
		return
	}
	if target != m.current {
		m.viewsNav.show(target, -1)
		m.openView()
	}
	v := m.views[m.current]
	if m.needsLoad(v) {
		if !m.syncLoads {
			// Shown once its diff arrives.
			m.pendingStop = true
			return
		}
		m.data.apply(loadView(m.ctx, m.svc, m.data, v))
		m.views = buildViews(m.data)
		m.rebuildMain()
		v = m.views[m.current]
	}
	if loc.Path == "" {
		m.main.jump(0)
		m.syncNav()
		return
	}
	file := -1
	for f, d := range v.files {
		if d.NewPath == loc.Path || d.OldPath == loc.Path {
			file = f
		}
	}
	if file < 0 {
		m.setError(fmt.Errorf("%s is not in %s", loc.Path, m.viewLabel(v)))
		return
	}
	if m.fileHidden(v, file) {
		m.setHidden([]string{v.files[file].Path()}, false)
	}
	if m.collapsed(v, file) {
		m.toggleCollapsed(v, file)
	}
	side := sideOr(loc.Side)
	first, last, near, best := -1, -1, -1, 0
	for i, r := range m.main.rows {
		if r.file != file {
			continue
		}
		if r.kind == rowFile && near < 0 {
			near = i
		}
		n := lineOn(r, side)
		if r.kind != rowLine || n == 0 {
			continue
		}
		if loc.StartLine > 0 && n >= loc.StartLine && n <= max(loc.EndLine, loc.StartLine) && !lv.Outdated {
			if first < 0 {
				first = i
			}
			last = i
		}
		if d := abs(n - loc.StartLine); m.main.rows[near].kind != rowLine || d < best {
			near, best = i, d
		}
	}
	switch {
	case first >= 0:
		m.main.jump(first)
		if last > first {
			m.main.anchor = last
		}
	case loc.StartLine == 0:
		m.main.jump(near)
	default:
		m.main.jump(near)
		m.setStatus("this stop's lines changed since it was written; this is about where they were")
	}
	m.syncNav()
}

// tourPanel is the panel pinned over the main pane while touring: where the tour is, and the
// introduction's or the stop's text, at most max lines of it.
func (m *model) tourPanel(width, maxLines int) [][]look.Span {
	w, t := m.data.walkthrough, m.tour
	var head []look.Span
	var body string
	var notes [][]look.Span
	if t.stop < 0 {
		head = []look.Span{
			look.Heading("Walkthrough: " + w.Title),
			look.Muted(fmt.Sprintf("  by %s, %d stops", w.Author.Name, len(w.Stops))),
		}
		if w.Revision.ID != w.RevisionID {
			notes = append(notes, []look.Span{look.Warning("written for an earlier revision; its code may have changed since")})
		}
		body = w.Summary
	} else {
		st := w.Stops[t.stop]
		ch := w.Chapters[st.Chapter]
		head = []look.Span{
			look.Muted(fmt.Sprintf("Stop %d of %d  %s: ", t.stop+1, len(w.Stops), ch.Title)),
			look.Heading(st.Stop.Title),
		}
		switch st.Stop.Importance {
		case store.ImportanceCritical:
			head = append(head, look.Warning("  critical"))
		case store.ImportanceContext:
			head = append(head, look.Muted("  context"))
		}
		if t.loc < len(st.Locations) {
			lv := st.Locations[t.loc]
			note := append([]look.Span{look.Muted("at ")}, look.Location(lv.Location)...)
			if len(st.Locations) > 1 {
				note = append(note, look.Muted(fmt.Sprintf("  (%d of %d)", t.loc+1, len(st.Locations))))
			}
			if lv.Outdated {
				note = append(note, look.Warning("  outdated: its lines changed"))
			}
			notes = append(notes, note)
		}
		body = st.Stop.Body
		if t.stop == firstOfChapter(w, st.Chapter) && ch.Summary != "" {
			body = ch.Summary + "\n\n" + body
		}
	}
	keys := look.Muted("   . next  , back  ; end")
	lines := [][]look.Span{append(head, keys)}
	lines = append(lines, notes...)
	for _, l := range m.r.renderMarkdown(body, width) {
		lines = append(lines, []look.Span{look.Styled(func(color.Color) string { return l })})
	}
	if len(lines) > maxLines {
		lines = append(lines[:max(maxLines-1, 1):max(maxLines-1, 1)], []look.Span{look.Muted("...")})
	}
	return append(lines, nil)
}

// firstOfChapter is the index of a chapter's first stop.
func firstOfChapter(w *review.WalkthroughView, chapter int) int {
	for i, s := range w.Stops {
		if s.Chapter == chapter {
			return i
		}
	}
	return -1
}

// pinnedTour is the tour's panel as pinned, drawn again only when the step, the walkthrough, or
// the room for it changes.
func (m *model) pinnedTour() [][]look.Span {
	_, mw, bh := m.layoutSizes()
	// Past the margin pinned lines are drawn in, leaving the rows at least half the pane.
	width, maxLines := mw-2, max(mainHeight(bh)/2, 3)
	w := m.data.walkthrough
	key := fmt.Sprint(m.tour.stop, m.tour.loc, width, maxLines, w.UpdatedAt.UnixNano(), w.Revision.ID)
	if key != m.tourKey {
		m.tourCache, m.tourKey = m.tourPanel(width, maxLines), key
	}
	return m.tourCache
}
