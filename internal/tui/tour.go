package tui

import (
	"errors"
	"fmt"
	"image/color"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/chancez/gr/internal/review"
	"github.com/chancez/gr/internal/store"
	"github.com/chancez/gr/internal/tui/look"
)

// tour is where a tour of the change's walkthrough is: at its introduction when stop is -1, at its
// conclusion when stop is one past its last, else at location loc of stop, or at the stop alone
// when it has no locations.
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
		if stop < 0 || stop >= len(w.Stops) {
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
	if t.stop > lastStep(w) {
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
	m.buildNav()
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
	t.stop = min(t.stop, lastStep(w))
	if t.stop >= 0 && t.stop < len(w.Stops) {
		t.loc = min(t.loc, max(len(w.Stops[t.stop].Locations)-1, 0))
	}
}

// showTourStep shows where the tour is: its panel pinned over the main pane, and the location's
// lines selected in their commit or diff.
func (m *model) showTourStep() {
	m.buildTourNav()
	m.relayout(false)
	t, w := m.tour, m.data.walkthrough
	if t.stop < 0 || t.stop >= len(w.Stops) {
		return
	}
	st := w.Stops[t.stop]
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

// goToStop moves the tour to stop i, or its introduction for -1, starting it if needed.
func (m *model) goToStop(i int) {
	w := m.data.walkthrough
	if w == nil || i < -1 || i > lastStep(w) {
		return
	}
	if m.tour == nil {
		m.tour = &tour{}
	}
	m.tour.stop, m.tour.loc = i, 0
	m.showTourStep()
}

// tourBar is the tour's bar: its chapters, each title above the buttons that go to its stops, the
// step the tour is at solid and those before it checked, laid out in rows of width, breaking
// between chapters; then Prev, Next, and End on a line of their own. The sidebar lists the stops
// by name.
func (m *model) tourBar(width int) [][]look.Span {
	w, t := m.data.walkthrough, m.tour
	th := m.r.th
	type group struct {
		title string
		steps [][]look.Span
	}
	step := func(i int, label string) []look.Span {
		if i == t.stop {
			return look.Current(label)
		}
		c := stopButton.labeled(label)
		if i < t.stop {
			c.icon = look.GlyphReviewed
		}
		return m.controls(fmt.Sprintf("tour-stop-%d", i), modeNormal, tourStops.Target(stopSubject{i}), c)
	}
	groups := []group{{title: "Start", steps: [][]look.Span{step(-1, "Intro")}}}
	for ci, ch := range w.Chapters {
		g := group{title: ch.Title}
		for i, s := range w.Stops {
			if s.Chapter == ci {
				g.steps = append(g.steps, step(i, fmt.Sprint(i+1)))
			}
		}
		groups = append(groups, g)
	}
	if w.Conclusion != "" {
		groups = append(groups, group{title: "End", steps: [][]look.Span{step(len(w.Stops), "Wrap-up")}})
	}
	widthOf := func(spans []look.Span) int { return ansi.StringWidth(th.Render(look.Plain, spans...)) }
	pad := func(spans []look.Span, n int) []look.Span {
		if n <= 0 {
			return spans
		}
		return append(spans, look.Default(strings.Repeat(" ", n)))
	}
	const gap = 3
	var lines [][]look.Span
	var titles, steps []look.Span
	used := 0
	for _, g := range groups {
		var row []look.Span
		for k, s := range g.steps {
			if k > 0 {
				row = append(row, look.Default(" "))
			}
			row = append(row, s...)
		}
		rw := widthOf(row)
		// A title no wider than its chapter's stops, or than the room there is when they are few.
		title := ansi.Truncate(g.title, max(rw, min(16, width)), "...")
		gw := max(rw, ansi.StringWidth(title))
		if used > 0 && used+gap+gw > width {
			lines = append(lines, titles, steps)
			titles, steps, used = nil, nil, 0
		}
		if used > 0 {
			titles, steps = pad(titles, gap), pad(steps, gap)
			used += gap
		}
		titles = pad(append(titles, look.Muted(title)), gw-ansi.StringWidth(title))
		steps = pad(append(steps, row...), gw-rw)
		used += gw
	}
	lines = append(lines, titles, steps)
	at := "Introduction"
	switch {
	case t.stop >= len(w.Stops):
		at = "Wrapping up"
	case t.stop >= 0:
		at = fmt.Sprintf("Stop %d of %d, %s", t.stop+1, len(w.Stops), w.Chapters[w.Stops[t.stop].Chapter].Title)
	}
	nav := m.controls("tour", modeNormal, theApp.Target(appSubject{}),
		prevStop.disabledIf(t.stop < 0), nextStop.disabledIf(t.stop >= lastStep(w)), endTour)
	return append(lines, append(nav, look.Default("  "), look.Muted(at)))
}

// viewsList is the sidebar's upper list: the tour's steps while touring, else the views.
func (m *model) viewsList() *navList {
	if m.tour != nil {
		return &m.tourNav
	}
	return &m.viewsNav
}

// buildTourNav lists the tour's steps for the sidebar: the introduction, each chapter's title and
// its stops by name, and the conclusion, at the step the tour is at.
func (m *model) buildTourNav() {
	keep := m.tourNav.pos
	m.tourNav.items = nil
	if m.tour == nil || m.data == nil || m.data.walkthrough == nil {
		return
	}
	w, t := m.data.walkthrough, m.tour
	add := func(it navItem) {
		if !it.chapter && it.stop < t.stop {
			if len(it.badge) > 0 {
				it.badge = append(it.badge, look.Default(" "))
			}
			it.badge = append(it.badge, look.Badge(0, false, true)...)
		}
		m.tourNav.items = append(m.tourNav.items, it)
	}
	add(navItem{label: "Introduction", stop: -1, heading: true})
	for ci, ch := range w.Chapters {
		first := firstOfChapter(w, ci)
		add(navItem{label: ch.Title, stop: first, heading: true, chapter: true})
		for i, s := range w.Stops {
			if s.Chapter != ci {
				continue
			}
			it := navItem{label: s.Stop.Title, prefix: fmt.Sprintf("%2d ", i+1), stop: i}
			if s.Stop.Importance == store.ImportanceCritical {
				it.badge = []look.Span{look.Critical("!")}
			}
			add(it)
		}
	}
	if w.Conclusion != "" {
		add(navItem{label: "Wrapping up", stop: len(w.Stops), heading: true})
	}
	// The cursor stays on a chapter's title that goes where the tour is.
	if keep < len(m.tourNav.items) && m.tourNav.items[keep].stop == t.stop {
		m.tourNav.pos = keep
		return
	}
	for i, it := range m.tourNav.items {
		if it.stop == t.stop && !it.chapter {
			m.tourNav.pos = i
		}
	}
}

// tourText is the stop's, or the introduction's, title and text, each line after the accent rule
// that sets them apart from the diff below, at most max lines of them.
func (m *model) tourText(width, maxLines int) [][]look.Span {
	w, t := m.data.walkthrough, m.tour
	var head []look.Span
	var body string
	var notes [][]look.Span
	if t.stop < 0 {
		head = []look.Span{look.Heading(w.Title), look.Muted(fmt.Sprintf("  by %s, %d stops", w.Author.Name, len(w.Stops)))}
		if w.Revision.ID != w.RevisionID {
			notes = append(notes, []look.Span{look.Warning("written for an earlier revision; its code may have changed since")})
		}
		body = w.Summary
	} else if t.stop >= len(w.Stops) {
		head = []look.Span{look.Heading("Wrapping up"), look.Muted(fmt.Sprintf("  after %d stops", len(w.Stops)))}
		body = w.Conclusion
	} else {
		st := w.Stops[t.stop]
		ch := w.Chapters[st.Chapter]
		head = []look.Span{look.Heading(st.Stop.Title)}
		switch st.Stop.Importance {
		case store.ImportanceCritical:
			head = append(head, look.Default("  "), look.Critical("CRITICAL"))
		case store.ImportanceContext:
			head = append(head, look.Default("  "), look.Muted("context"))
		}
		var note []look.Span
		if t.loc < len(st.Locations) {
			lv := st.Locations[t.loc]
			note = append(append(note, look.Muted("at ")), look.Location(lv.Location)...)
			if len(st.Locations) > 1 {
				note = append(note, look.Muted(fmt.Sprintf(" (%d of %d)", t.loc+1, len(st.Locations))))
			}
			if lv.Outdated {
				note = append(note, look.Warning("  outdated: its lines changed"))
			}
		}
		if note != nil {
			notes = append(notes, note)
		}
		body = st.Stop.Body
		if t.stop == firstOfChapter(w, st.Chapter) && ch.Summary != "" {
			body = ch.Summary + "\n\n" + body
		}
	}
	lines := append([][]look.Span{head}, notes...)
	for _, l := range m.r.renderMarkdown(body, width-2) {
		lines = append(lines, []look.Span{look.Styled(func(color.Color) string { return l })})
	}
	if len(lines) > maxLines {
		lines = append(lines[:max(maxLines-1, 1):max(maxLines-1, 1)], []look.Span{look.Muted("...")})
	}
	for i, l := range lines {
		lines[i] = append([]look.Span{look.Rule(), look.Default(" ")}, l...)
	}
	return lines
}

// lastStep is the tour's last step: the conclusion, when the walkthrough has one, else its last
// stop.
func lastStep(w *review.WalkthroughView) int {
	if w.Conclusion != "" {
		return len(w.Stops)
	}
	return len(w.Stops) - 1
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

// pinnedTour is the tour's panel as pinned: its bar, then the stop's text, and a blank line before
// the rows. The text, rendered markdown, is drawn again only when the step, the walkthrough, or
// the room for it changes; the bar each time, as its controls are recorded as it is drawn.
func (m *model) pinnedTour() [][]look.Span {
	_, mw, bh := m.layoutSizes()
	// Past the margin pinned lines are drawn in.
	width := mw - 2
	bar := m.tourBar(width)
	// The rows keep at least half the pane, but for the introduction's, which shows no code of its
	// own: it keeps a few lines.
	maxLines := max(mainHeight(bh)/2-len(bar)-1, 3)
	if m.tour.stop < 0 {
		maxLines = max(mainHeight(bh)-len(bar)-6, 3)
	}
	w := m.data.walkthrough
	key := fmt.Sprint(m.tour.stop, m.tour.loc, width, maxLines, w.UpdatedAt.UnixNano(), w.Revision.ID)
	if key != m.tourKey {
		m.tourCache, m.tourKey = m.tourText(width, maxLines), key
	}
	m.tourBarLines = len(bar)
	return append(append(bar, m.tourCache...), nil)
}

// pinnedSurface is the surface pinned line i is drawn on: the tour's bar on the heading's, so the
// tour stands out from the view under it.
func (m *model) pinnedSurface(i int) look.Surface {
	if m.tour != nil && i < m.tourBarLines {
		return look.HeadingBar
	}
	return look.Plain
}

// walkthroughLine offers the change's walkthrough in the overview's details, with a button that
// tours it.
func (m *model) walkthroughLine() []look.Span {
	w := m.data.walkthrough
	if w == nil {
		return nil
	}
	// The button first, where a long title cannot push it off the line.
	line := m.controls("pinned", modeNormal, theApp.Target(appSubject{}), startTour)
	return append(line, look.Default("  "), look.Text(w.Title),
		look.Muted(fmt.Sprintf(" by %s, %d stops", w.Author.Name, len(w.Stops))))
}
