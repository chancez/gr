// Package tui is gr's terminal interface, where reviews are written.
package tui

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/help"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/chancez/gr/internal/anchor"
	"github.com/chancez/gr/internal/git"
	"github.com/chancez/gr/internal/ignore"
	"github.com/chancez/gr/internal/review"
	"github.com/chancez/gr/internal/store"
	"github.com/chancez/gr/internal/termtext"
	"github.com/chancez/gr/internal/tui/look"
)

// The built-in themes, one of which Options picks.
const (
	ThemeDefault    = look.ThemeDefault
	ThemeColorblind = look.ThemeColorblind
)

// Themes lists the built-in themes.
var Themes = look.Themes

// Options configure the TUI.
type Options struct {
	// Theme is a built-in palette, one of Themes. Empty is ThemeDefault.
	Theme string
	// Notice is shown in the status bar when the TUI opens, such as a base gr chose.
	Notice string
	// Rename is a change of the branch the one opened was copied from, which the TUI offers to
	// move onto it.
	Rename *review.Rename
	// Glyphs is "ascii", "unicode", or "nerd". Empty picks them from what the terminal is.
	Glyphs string
	// Scrolloff is the lines kept between the cursor and the main pane's edges. Nil is the default.
	Scrolloff *int
	// SidebarWidth is the sidebar's width until it is dragged. Zero sizes it to the terminal.
	SidebarWidth int
	// AutoAdvance starts with moving on to the next unreviewed file after marking one reviewed.
	AutoAdvance bool
	// IgnoreWhitespace starts with diffs ignoring whitespace, as git diff -w.
	IgnoreWhitespace bool
	// Vim edits comments with vim's modes.
	Vim bool
	// OpenRepo opens a service for the repository at dir, for its changes to open in tabs. Nil
	// keeps tabs to the first change's repository.
	OpenRepo func(ctx context.Context, dir string) (*review.Service, error)
}

// Run opens the TUI on a change.
func Run(ctx context.Context, svc *review.Service, change store.Change, opts Options) error {
	if opts.Theme != "" && !slices.Contains(Themes, opts.Theme) {
		return fmt.Errorf("unknown theme %q, want one of %s", opts.Theme, strings.Join(Themes, ", "))
	}
	if opts.Glyphs != "" {
		if _, ok := look.ParseGlyphs(opts.Glyphs); !ok {
			return fmt.Errorf("unknown glyphs %q, want ascii, unicode, or nerd", opts.Glyphs)
		}
	}
	m, err := newTab(ctx, svc, change, opts)
	if err != nil {
		return err
	}
	if opts.Notice != "" {
		m.setStatus("%s", opts.Notice)
	}
	a := newApp(ctx, opts, m)
	defer a.quit()
	_, err = tea.NewProgram(a, tea.WithContext(ctx)).Run()
	return err
}

// newTab opens change c of svc's repository with gr's settings, in a model of its own.
func newTab(ctx context.Context, svc *review.Service, change store.Change, opts Options) (*model, error) {
	m, err := newModel(ctx, svc, change)
	if err != nil {
		return nil, err
	}
	m.theme = opts.Theme
	if g, ok := look.ParseGlyphs(opts.Glyphs); ok {
		m.glyphs, m.glyphsSet = g, true
	} else {
		m.glyphs = look.GlyphsFromEnv()
	}
	m.setTheme(true)
	if opts.Scrolloff != nil {
		m.main.scrolloff = *opts.Scrolloff
	}
	m.navWidth, m.autoAdvance, m.vim, m.ignoreSpace = opts.SidebarWidth, opts.AutoAdvance, opts.Vim, opts.IgnoreWhitespace
	m.openRepo, m.opened = opts.OpenRepo, change
	if p, ok := m.readPlace(change); ok {
		m.savedPlace = &p
	}
	if opts.Rename != nil && opts.Rename.Kept {
		m.offerRename(*opts.Rename)
	}
	return m, nil
}

// shownChange is the change the model shows: as loaded, or as it was opened until then.
func (m *model) shownChange() store.Change {
	if m.data == nil {
		return m.opened
	}
	return m.data.change
}

type focus int

const (
	focusMain focus = iota
	focusViews
	focusFiles
)

type mode int

const (
	modeNormal mode = iota
	modeCompose
	modeVerdict
	modeConfirm
	modeHelp
	modeSearch
	modePicker
	// modeFilter is the file filter's prompt.
	modeFilter
	// modeLinkPR is the prompt for a GitHub pull request to pull from.
	modeLinkPR
)

type model struct {
	ctx      context.Context
	svc      *review.Service
	changeID string
	help     help.Model
	r        *renderer

	data    *changeData
	views   []view
	current int
	// viewsNav lists the overview, interdiff, commits, and whole diff. filesNav lists the current
	// view's files.
	viewsNav navList
	// tourNav lists the tour's steps, in viewsNav's place while touring.
	tourNav  navList
	filesNav navList
	// navWidth is the sidebar width once dragged or set in the config, or 0 for the default.
	navWidth int
	// navHidden hides the sidebar, for the main pane to take its width.
	navHidden bool
	dragging  bool
	// navHovering is set while the mouse is over line navHover of the sidebar, whose entry there
	// is drawn in full when truncated.
	navHovering bool
	navHover    int
	// subjectHover is set while the mouse is over a commit's subject on its bar.
	subjectHover bool
	// search is the last search pattern, and prompt the status line's input while typing one, or
	// the file filter. searchPos and searchHits are the current match's position among the
	// matches.
	search     string
	searchPos  int
	searchHits int
	prompt     prompt
	// picker is the popup open in modePicker.
	picker *picker
	// vim edits comments, and the prompt, with vim's modes.
	vim bool
	// repoNames are the names of repositories by directory, as git gives them.
	repoNames map[string]string
	// opened is the change the model was opened on, which names its tab until its data loads.
	opened store.Change
	// openRepo opens another repository, for its changes to open in tabs.
	openRepo func(ctx context.Context, dir string) (*review.Service, error)
	// text is code text selected with the mouse, or nil.
	text *textDrag
	// asked is what askAboutLanding asked already, so it is asked once.
	asked map[string]bool
	// renamed is, while a branch picked is opened, the change of the branch it was copied from,
	// for whichever tab shows it to offer.
	renamed *review.Rename
	// savedPlace is where you were in the change, to open once it loads, and pendingPlace where to
	// go once its view's diff does.
	savedPlace   *place
	pendingPlace *jumpPoint
	// glyphs are the symbols drawn with, and glyphsSet is set when they were asked for rather than
	// picked from what the terminal is.
	glyphs    look.Glyphs
	glyphsSet bool
	// zones are where the last frame drew marked spans, such as mentions, by id.
	zones map[string][]look.Zone
	// drawnControls are the controls drawn, by zone id. They are kept as long as the rows, whose
	// drawings are kept across frames.
	drawnControls map[string]drawnControl
	// theme is the built-in palette, and isDark whether the terminal's background is dark.
	theme  string
	isDark bool
	// autoAdvance moves on to the next unreviewed file or commit after marking one reviewed. It is
	// off by default and toggled for the session.
	autoAdvance bool
	// ignoreSpace is whether diffs start ignoring whitespace, until the change's data has options
	// of its own.
	ignoreSpace bool
	// confirm is the action waiting on a y/n prompt.
	confirm confirmation
	// filter selects the threads the overview shows.
	filter threadFilter
	// lastSidebar is the sidebar section h returns to.
	lastSidebar focus
	// viewsHeight is the commit list's height once its divider is dragged, or 0 for the default.
	viewsHeight int
	// draggingSplit is set while the divider between the sidebar lists is dragged.
	draggingSplit bool
	// pickDrag is a drag from a file list checkbox, while the button is down.
	pickDrag *pickDrag
	// selecting is set while the mouse drags a line selection from the + that comments.
	selecting *selecting
	// pendingLoads are views whose diffs to load once the current message is handled, and
	// syncLoads loads them at once instead, for tests. pendingThread and pendingFile are where to go
	// once the current view's diff arrives, pendingThread in the whole diff when pendingInDiff.
	pendingLoads  []int
	syncLoads     bool
	pendingThread *review.ThreadView
	pendingInDiff bool
	pendingFile   string
	// pendingStop is set when the tour's step is to be shown once the current view's diff arrives.
	pendingStop bool
	// tour is where the tour of the walkthrough is, while touring. tourCache is its panel as last
	// drawn, under tourKey.
	tour      *tour
	tourCache [][]look.Span
	tourKey   string
	// tourBarLines is how many of the pinned lines are the tour's bar.
	tourBarLines int
	// comparing is the revisions picked to compare in the interdiff, by seq, if any.
	comparing *[2]int
	// jumps is the jump list and jumpAt the place in it, as in vim. restoring is set while going to
	// a place in it, so that does not record a jump of its own.
	jumps     []jumpPoint
	jumpAt    int
	restoring bool
	// returns is where the keys that open a view, such as the overview's and the whole diff's, go
	// back to, by the kind of view they open.
	returns map[viewKind]jumpPoint
	// segments holds where each overview row's items start, filled as rows render.
	segments map[int][]int
	// threadFolds overrides whether a thread is collapsed, by thread id. Resolved threads are
	// collapsed by default.
	threadFolds map[string]bool
	// openGaps holds how much of each fold of unchanged lines is open, keyed by gapKey. A closed
	// one has none.
	openGaps map[string]gapShown
	// contents caches files' lines by revision and path, for open folds.
	contents map[string][]string
	// pending is the first key of a two-key command, such as z in zo.
	pending string
	// expanded overrides whether a file is collapsed, keyed by view and path.
	expanded map[string]bool
	// showIgnored lists the ignored files in the sidebar, under the entry they fold into.
	showIgnored bool
	// hidden overrides whether a file is hidden from the review, by path: true hides it, and false
	// shows one fileFilter hides.
	hidden     map[string]bool
	fileFilter ignore.Filter
	// showHidden lists the hidden files in the sidebar, under the entry they fold into.
	showHidden bool
	// picking shows checkboxes in the file list, to check files to act on together, and picked
	// holds the checked ones by path.
	picking bool
	picked  map[string]bool
	main    pane
	split   bool
	focus   focus
	mode    mode
	compose composer

	status    string
	statusErr bool
	statusAt  time.Time
	width     int
	height    int

	watcher *store.Watcher
	version int64
	// polling is set while a refresh, or the load it started, runs, so a tick starts no other.
	polling bool
	// blurred is set while the terminal is not focused, when git is looked at only every
	// blurredPoll, and gitAt is when it was last.
	blurred bool
	gitAt   time.Time
	// tips are the branch's and its base's as last read, to see them move. They start as the
	// loaded data's, and a refresh finding them unmoved updates when that was.
	tips review.Tips
}

// blurredPoll is how often a tab looks at git while the terminal is not focused. With many gr
// running, each looking every second adds up, as for a virus scanner checking every process.
const blurredPoll = 30 * time.Second

type dataMsg struct {
	data *changeData
	err  error
	// polled is set on a load a refresh started.
	polled bool
}

type opMsg struct {
	status string
	err    error
	// revised is set when the action recorded a new revision, so git needs reading again.
	revised bool
}

type tickMsg struct{}

// refreshMsg reports another process's writes (changed), or the branch or its base moving
// (headMoved), which needs git read again.
type refreshMsg struct {
	version   int64
	changed   bool
	headMoved bool
	// uncommittedMoved is set when what is uncommitted in the branch's worktree changed.
	uncommittedMoved bool
	// tips are the branch's and its base's as read again, when unmoved.
	tips *review.Tips
}

type editorMsg struct {
	text string
	err  error
}

func newModel(ctx context.Context, svc *review.Service, change store.Change) (*model, error) {
	w, err := svc.Store().DataVersion(ctx)
	if err != nil {
		return nil, err
	}
	version, err := w.Version(ctx)
	if err != nil {
		w.Close()
		return nil, err
	}
	m := &model{
		ctx:      ctx,
		svc:      svc,
		changeID: change.ID,
		watcher:  w,
		version:  version,
		main: pane{
			anchor:    -1,
			side:      anchor.SideNew,
			scrolloff: defaultScrolloff,
		},
		expanded:    map[string]bool{},
		hidden:      map[string]bool{},
		picked:      map[string]bool{},
		openGaps:    map[string]gapShown{},
		threadFolds: map[string]bool{},
		contents:    map[string][]string{},
		returns:     map[viewKind]jumpPoint{},
		lastSidebar: focusFiles,
	}
	// Dark until the terminal reports its background.
	m.setTheme(true)
	return m, nil
}

// setTheme rebuilds colors for a dark or light background.
func (m *model) setTheme(isDark bool) {
	m.isDark = isDark
	m.r = newRenderer(isDark, m.theme, m.glyphs)
	h := help.New()
	h.ShortSeparator, h.FullSeparator, h.Ellipsis = " | ", "   ", "..."
	m.r.th.StyleHelp(&h)
	h.SetWidth(m.width)
	m.help = h
}

func (m *model) close() {
	m.closePicker()
	if m.watcher != nil {
		m.watcher.Close()
	}
}

func (m *model) Init() tea.Cmd {
	cmds := []tea.Cmd{m.loadCmd(), tick(), tea.RequestBackgroundColor}
	if !m.glyphsSet {
		cmds = append(cmds, tea.RequestTerminalVersion)
	}
	return tea.Batch(cmds...)
}

// How long messages stay in the status bar before the key hints come back.
const (
	statusTTL = 5 * time.Second
	errorTTL  = 10 * time.Second
)

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	mdl, cmd := m.update(msg)
	if len(m.pendingLoads) > 0 {
		cmds := []tea.Cmd{cmd}
		for _, i := range m.pendingLoads {
			cmds = append(cmds, m.loadViewCmd(i))
		}
		m.pendingLoads = nil
		return mdl, tea.Batch(cmds...)
	}
	return mdl, cmd
}

func (m *model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.help.SetWidth(msg.Width)
		m.relayout(true)
		return m, nil
	case tea.BackgroundColorMsg:
		m.setTheme(msg.IsDark())
		// Rows drawn so far hold the old theme's renderer.
		m.rebuildMain()
		m.relayout(true)
		return m, nil
	case tea.TerminalVersionMsg:
		// The terminal's name only adds Nerd Font icons, for a terminal that bundles them: a
		// multiplexer answers as itself, though the terminal outside it may bring them.
		if !m.glyphsSet && look.GlyphsFor(msg.Name) == look.GlyphsNerd && m.glyphs != look.GlyphsNerd {
			m.glyphs = look.GlyphsNerd
			m.setTheme(m.isDark)
			m.rebuildMain()
			m.relayout(true)
		}
		return m, nil
	case dataMsg:
		if msg.polled {
			m.polling = false
		}
		if msg.err == nil && msg.data.change.ID != m.changeID {
			// Loaded for the change shown before a switch.
			return m, nil
		}
		if msg.err != nil {
			m.setError(msg.err)
			return m, nil
		}
		m.applyData(msg.data)
		return m, nil
	case viewLoadedMsg:
		m.applyView(msg)
		return m, nil
	case landedMsg:
		msg.picker.checking--
		// Only into the picker it was looked up for, while it is open.
		if m.mode != modePicker || m.picker != msg.picker {
			return m, nil
		}
		if msg.err != nil {
			m.setError(msg.err)
		}
		m.picker.replace(msg.landed)
		return m, nil
	case openedMsg:
		if msg.err != nil {
			m.setError(msg.err)
			return m, nil
		}
		cmd := m.switchChange(msg.change)
		m.setStatus("%s", msg.status)
		return m, cmd
	case movedMsg:
		if msg.err != nil {
			m.setError(msg.err)
			return m, nil
		}
		cmd := m.switchChange(msg.change)
		m.setStatus("change #%d follows %s now", msg.change.Seq, msg.change.Branch)
		return m, cmd
	case pulledMsg:
		return m.pulled(msg)
	case opMsg:
		if msg.err != nil {
			m.setError(msg.err)
		} else if msg.status != "" {
			m.setStatus("%s", msg.status)
		}
		if msg.revised {
			return m, m.loadCmd()
		}
		// An action changes the database, not git: reload just that.
		return m, m.reloadCmd()
	case tickMsg:
		m.expireStatus(time.Now())
		// Git slowed down, as by a virus scanner, would otherwise have refreshes pile up.
		if m.polling {
			return m, tick()
		}
		m.polling = true
		now := time.Now()
		withGit := !m.blurred || now.Sub(m.gitAt) >= blurredPoll
		if withGit {
			m.gitAt = now
		}
		return m, tea.Batch(m.refreshCmd(withGit), tick())
	case tea.FocusMsg:
		// What changed while away is looked at on the next tick.
		m.blurred, m.gitAt = false, time.Time{}
		return m, nil
	case tea.BlurMsg:
		m.blurred = true
		return m, nil
	case refreshMsg:
		m.version = msg.version
		if msg.tips != nil {
			m.tips = *msg.tips
		}
		// A question about the change that waited on something else open, as each tick looks.
		m.askAboutLanding()
		switch {
		case msg.headMoved, msg.uncommittedMoved:
			return m, polled(m.loadCmd())
		case msg.changed:
			return m, polled(m.reloadCmd())
		}
		m.polling = false
		return m, nil
	case editorMsg:
		if msg.err != nil {
			m.setError(msg.err)
		} else if m.mode == modeCompose {
			m.compose.area.SetValue(msg.text)
		}
		return m, nil
	case tea.MouseWheelMsg:
		return m.mouseWheel(msg)
	case tea.MouseClickMsg:
		return m.mouseClick(msg)
	case tea.MouseMotionMsg:
		return m.mouseMotion(msg)
	case tea.MouseReleaseMsg:
		m.dragging, m.draggingSplit, m.pickDrag = false, false, nil
		if m.mode == modeCompose && m.compose.dragging {
			m.composeRelease()
			return m, nil
		}
		if m.text != nil && m.text.down {
			return m, m.textRelease()
		}
		if m.selecting != nil {
			return m, m.selected()
		}
		return m, nil
	case tea.KeyPressMsg:
		switch m.mode {
		case modeCompose:
			return m.composeKey(msg)
		case modeVerdict:
			return m.verdictKey(msg)
		case modeConfirm:
			return m.confirmKey(msg)
		case modeHelp:
			m.mode = modeNormal
			return m, nil
		case modeSearch:
			return m.searchKey(msg)
		case modeFilter:
			return m.fileFilterKey(msg)
		case modeLinkPR:
			return m.linkPRKey(msg)
		case modePicker:
			return m.pickerKey(msg)
		}
		cursor, view := m.main.cursor, m.current
		model, cmd := m.normalKey(msg)
		if m.text != nil && (m.main.cursor != cursor || m.current != view) {
			// Moving on from text selected with the mouse lets it go, with the lines it selected,
			// as an editor's selection goes.
			m.text = nil
			m.main.anchor = -1
		}
		return model, cmd
	}
	switch m.mode {
	case modeCompose:
		var cmd tea.Cmd
		m.compose.area, cmd = m.compose.area.Update(msg)
		return m, cmd
	case modeSearch, modeFilter, modeLinkPR:
		var cmd tea.Cmd
		m.prompt.area, cmd = m.prompt.area.Update(msg)
		return m, cmd
	case modePicker:
		return m, m.picker.edit(msg)
	}
	return m, nil
}

func (m *model) layoutSizes() (navWidth, mainWidth, bodyHeight int) {
	navWidth = min(max(m.width/6, 18), 32)
	if m.navWidth > 0 {
		navWidth = min(m.navWidth, m.width-20)
	}
	if m.width < 50 || m.navHidden {
		navWidth = 0
	}
	mainWidth = m.width - navWidth
	if navWidth > 0 {
		mainWidth--
	}
	bodyHeight = m.height - 1
	return navWidth, max(mainWidth, 10), max(bodyHeight, 1)
}

// composeHeight is the comment box's text area, in lines.
const composeHeight = 6

// mainHeight is the main pane's row area, below its header line.
func mainHeight(bodyHeight int) int { return max(bodyHeight-1, 1) }

// pinned are the lines pinned under the main pane's title bar, which stay put while it scrolls: the
// overview's change details.
func (m *model) pinned() [][]look.Span {
	if m.data == nil || m.current >= len(m.views) {
		return nil
	}
	if m.tour != nil {
		return m.pinnedTour()
	}
	if m.views[m.current].kind != viewOverview {
		return nil
	}
	details := overviewDetails(m.data)
	if line := m.baseRewrittenLine(); line != nil {
		details = append(details[:len(details)-1:len(details)-1], line, details[len(details)-1])
	}
	if line := m.githubLine(); line != nil {
		details = append(details[:len(details)-1:len(details)-1], line, details[len(details)-1])
	}
	if line := m.walkthroughLine(); line != nil {
		details = append(details[:len(details)-1:len(details)-1], line, details[len(details)-1])
	}
	if line := m.newWorkLine(); line != nil {
		// Before the blank line that ends them.
		details = append(details[:len(details)-1:len(details)-1], line, details[len(details)-1])
	}
	return details
}

// mainTop is the screen line the main pane's rows start on, under its title bar and what is
// pinned there.
func (m *model) mainTop() int { return 1 + len(m.pinned()) }

// rowsHeight is the main pane's height for rows, less what is pinned.
func (m *model) rowsHeight(bodyHeight int) int { return max(mainHeight(bodyHeight)-len(m.pinned()), 1) }

// relayout recomputes row heights after a size change.
func (m *model) relayout(resized bool) {
	_, mw, bh := m.layoutSizes()
	m.main.height = m.rowsHeight(bh)
	if resized || m.main.width != mw {
		m.main.width = mw
		if m.data != nil {
			m.main.layout(m.renderMainRow)
		}
	}
	m.main.clamp()
}

func (m *model) normalKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if m.pending != "" {
		return m.pendingKey(msg)
	}
	cmd, _ := m.dispatch(msg)
	return m, cmd
}

// focusOrder is the panes from left to right. The files list is skipped when the view has none,
// and the sidebar while it is hidden.
func (m *model) focusOrder() []focus {
	if m.navHidden {
		return []focus{focusMain}
	}
	if len(m.filesNav.items) == 0 {
		return []focus{focusViews, focusMain}
	}
	return []focus{focusViews, focusFiles, focusMain}
}

// cycleFocus moves focus n panes along focusOrder, wrapping around.
func (m *model) cycleFocus(n int) {
	order := m.focusOrder()
	i := 0
	for j, f := range order {
		if f == m.focus {
			i = j
		}
	}
	m.setFocus(order[(i+n+len(order))%len(order)])
}

// setFocus focuses a pane, remembering the sidebar section so h returns to it. Focusing the
// sidebar shows it, if it is hidden.
func (m *model) setFocus(f focus) {
	if f == focusFiles && len(m.filesNav.items) == 0 {
		f = focusViews
	}
	if f == focusViews || f == focusFiles {
		m.lastSidebar = f
		m.setNavHidden(false)
	}
	m.focus = f
}

// setNavHidden hides the sidebar, moving focus to the main pane, or shows it again.
func (m *model) setNavHidden(hidden bool) {
	if m.navHidden == hidden {
		return
	}
	m.navHidden, m.navHovering = hidden, false
	if hidden {
		m.focus = focusMain
	}
	m.relayout(false)
}

// focusSidebar focuses the sidebar section used last, the file list by default.
func (m *model) focusSidebar() { m.setFocus(m.lastSidebar) }

// focusSection moves between the stacked sidebar sections.
func (m *model) focusSection(dir int) {
	switch {
	case m.focus == focusViews && dir > 0:
		m.setFocus(focusFiles)
	case m.focus == focusFiles && dir < 0:
		m.setFocus(focusViews)
	}
}

// confirmation is a destructive action waiting for y, or a choice between two, waiting for y or n.
type confirmation struct {
	prompt string
	run    func() tea.Msg
	// no runs on n, for a choice whose no is an answer of its own, as abandoned is to merged, and
	// yes and noLabel name the answers. Without it, n is no, as esc and any other key are.
	no      func() tea.Msg
	yes     string
	noLabel string
}

// ask puts a destructive action behind a y/n prompt.
func (m *model) ask(prompt string, run func() tea.Msg) {
	m.confirm = confirmation{prompt: prompt, run: run}
	m.mode = modeConfirm
}

// choose asks to pick between two answers, yes on y and no on n, or neither for now on esc.
func (m *model) choose(prompt, yesLabel string, yes func() tea.Msg, noLabel string, no func() tea.Msg) {
	m.confirm = confirmation{prompt: prompt, run: yes, no: no, yes: yesLabel, noLabel: noLabel}
	m.mode = modeConfirm
}

// confirmKey answers the y/n prompt: any key but its own is no.
func (m *model) confirmKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	c, ok := m.runOn(msg, theConfirm.Target(confirmSubject{}))
	if !ok {
		m.endConfirm()
	}
	return m, c
}

// endConfirm closes the y/n prompt.
func (m *model) endConfirm() {
	m.mode = modeNormal
	m.confirm = confirmation{}
}

func (m *model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	// Every motion, not only drags, so what the mouse is over can show its controls.
	v.MouseMode = tea.MouseModeAllMotion
	v.Cursor = m.composeCursor()
	v.WindowTitle = "gr"
	if m.data != nil {
		v.WindowTitle = fmt.Sprintf("gr #%d %s", m.data.change.Seq, termtext.Line(m.data.change.Title))
	}
	return v
}

// render draws the frame, and records where its marked spans landed for the mouse.
func (m *model) render() string {
	out, zones := look.Scan(m.frame())
	m.zones = zones
	return out
}

func (m *model) frame() string {
	if m.width == 0 {
		return ""
	}
	if m.mode == modeHelp {
		return m.renderHelp()
	}
	if m.data == nil {
		msg := "loading..."
		if m.statusErr {
			msg = m.status
		}
		return msg
	}
	nw, mw, bh := m.layoutSizes()
	m.main.focusThread = m.focusedThread()
	body := m.main.visible(m.renderMainRow)
	sticky := m.stickyRows()
	for y, h := range sticky {
		if y < len(body) {
			body[y] = m.renderSticky(h)
		}
	}
	if m.search != "" {
		for i := range body {
			body[i] = m.highlightMatches(body[i])
		}
	}
	mainLines := []string{m.mainHeader(mw)}
	for i, l := range m.pinned() {
		// Past the margin the overview's reader marks its item in, as its rows are.
		mainLines = append(mainLines, m.r.th.Draw(m.pinnedSurface(i), mw, append([]look.Span{look.Default(" ")}, l...)...))
	}
	mainLines = append(mainLines, body...)
	navLines := m.renderSidebar(nw, bh)
	sep := m.r.th.Render(look.Plain, look.Border("|", m.dragging))
	screen := make([]string, bh)
	for y := range bh {
		var line strings.Builder
		if nw > 0 {
			nl := ""
			if y < len(navLines) {
				nl = navLines[y]
			}
			line.WriteString(look.Fit(nl, nw))
			line.WriteString(sep)
		}
		ml := ""
		if y < len(mainLines) {
			ml = mainLines[y]
		}
		line.WriteString(look.Fit(ml, mw))
		screen[y] = line.String()
	}
	if line, ok := m.navPeek(nw); ok {
		screen = m.peek(screen, []string{line}, 0, m.navHover)
	}
	if lines, z, ok := m.subjectPeek(); ok {
		screen = m.peek(screen, lines, z.X, z.Y)
	}
	if m.mode == modePicker {
		m.picker.layout(m.width, bh)
		screen = overlay(screen, m.picker.render(m.r.th), m.picker.x, m.picker.y)
	}
	if m.mode == modeConfirm {
		// What the prompt covers fades, so the prompt is what stands out.
		for i := range screen {
			screen[i] = m.r.th.Fade(screen[i])
		}
		lines, x, y := m.renderConfirm(m.width, bh)
		screen = overlay(screen, lines, x, y)
	}
	if hints := m.prefixHints(); len(hints) > 0 {
		// At the bottom right, over the main pane, clear of the status bar.
		w := ansi.StringWidth(hints[0])
		screen = overlay(screen, hints, max(m.width-w-1, 0), max(bh-len(hints), 0))
	}
	var b strings.Builder
	for _, line := range screen {
		b.WriteString(line)
		b.WriteString("\n")
	}
	b.WriteString(m.renderStatus())
	return b.String()
}

// peek draws a peek's lines over screen from x, y, and fades the rest of the lines they are on,
// so the peek stands out from what it covers.
func (m *model) peek(screen, lines []string, x, y int) []string {
	out := make([]string, len(lines))
	for k, l := range lines {
		if row := y + k; row >= 0 && row < len(screen) {
			end := x + ansi.StringWidth(l)
			l += m.r.th.Fade(ansi.Cut(screen[row], end, ansi.StringWidth(screen[row])))
		}
		out[k] = l
	}
	return overlay(screen, out, x, y)
}

// clearTransient clears the selection, the status message, and the search.
func (m *model) clearTransient() {
	if m.picking {
		m.stopPicking()
	}
	m.main.anchor, m.text = -1, nil
	m.status = ""
	m.search, m.searchPos, m.searchHits = "", 0, 0
}

// diffOptions are how the change's diffs are shown.
func (m *model) diffOptions() *diffOptions {
	if m.data != nil {
		return m.data.opts
	}
	return &diffOptions{ignoreSpace: m.ignoreSpace}
}

// setDiffOptions shows the change's diffs with opts, loading the view on screen again. What is
// shown stays until it loads.
func (m *model) setDiffOptions(opts *diffOptions) {
	if m.data == nil {
		return
	}
	d := *m.data
	d.opts, d.loaded = opts, map[string]bool{}
	m.data = &d
	m.requestLoad()
}

// toggleIgnoreSpace ignores whitespace in every file of the change, or in none.
func (m *model) toggleIgnoreSpace() {
	// Every file the same way: none is set apart any more.
	on := !m.diffOptions().ignoreSpace
	m.setDiffOptions(&diffOptions{ignoreSpace: on, withUncommitted: m.diffOptions().withUncommitted})
	if on {
		m.setStatus("hiding whitespace changes")
	} else {
		m.setStatus("showing whitespace changes")
	}
}

// ignoresSpace reports whether file f is shown with whitespace changes hidden.
func (m *model) ignoresSpace(f git.FileDiff) bool {
	return m.diffOptions().forFile(f.Path()).IgnoreAllSpace
}

// flipFileSpace shows file f's whitespace changes the other way from now on.
func (m *model) flipFileSpace(f git.FileDiff) {
	o := m.diffOptions()
	flipped := map[string]bool{}
	maps.Copy(flipped, o.flipped)
	if flipped[f.Path()] {
		delete(flipped, f.Path())
	} else {
		flipped[f.Path()] = true
	}
	hide := !m.ignoresSpace(f)
	m.setDiffOptions(&diffOptions{ignoreSpace: o.ignoreSpace, flipped: flipped, withUncommitted: o.withUncommitted})
	if hide {
		m.setStatus("hiding whitespace changes in %s", f.Path())
	} else {
		m.setStatus("showing whitespace changes in %s", f.Path())
	}
}

// toggleUncommitted shows the whole diff with what is uncommitted on top, or without.
func (m *model) toggleUncommitted() {
	o := *m.diffOptions()
	o.withUncommitted = !o.withUncommitted
	m.setDiffOptions(&o)
	if o.withUncommitted {
		m.setStatus("all changes include what is uncommitted, read-only")
	} else {
		m.setStatus("all changes show only what is committed")
	}
}

func (m *model) toggleAutoAdvance() {
	m.autoAdvance = !m.autoAdvance
	if m.autoAdvance {
		m.setStatus("auto-advance on: marking reviewed moves to the next unreviewed file")
	} else {
		m.setStatus("auto-advance off: marking reviewed stays put")
	}
}
