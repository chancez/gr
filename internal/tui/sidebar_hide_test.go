package tui

import (
	"reflect"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// navState is whether the sidebar is hidden, the focus, and the controls on the main pane's title
// bar that show it again.
type navState struct {
	hidden   bool
	focus    focus
	controls []string
}

func (e *tuiEnv) navState() navState {
	return navState{hidden: e.m.navHidden, focus: e.m.focus, controls: e.shownControls("sidebar")}
}

// \ hides the sidebar and shows it again; while hidden, a button on the main pane's title bar
// shows it, and the main pane has the width.
func TestHideSidebar(t *testing.T) {
	e := goldenEnv(t)
	e.openNav("Overview")
	e.press("\\")
	if got, want := e.navState(), (navState{hidden: true, focus: focusMain, controls: []string{"show sidebar"}}); !reflect.DeepEqual(got, want) {
		t.Errorf("after \\, sidebar = %+v, want %+v", got, want)
	}
	if nw, mw, _ := e.m.layoutSizes(); nw != 0 || mw != e.m.width {
		t.Errorf("hidden, sidebar width %d and main %d, want 0 and %d", nw, mw, e.m.width)
	}
	// Tab has only the main pane to go to.
	e.press("tab")
	if got, want := e.navState(), (navState{hidden: true, focus: focusMain, controls: []string{"show sidebar"}}); !reflect.DeepEqual(got, want) {
		t.Errorf("after tab, sidebar = %+v, want %+v", got, want)
	}
	e.click("sidebar", "show sidebar")
	if got, want := e.navState(), (navState{hidden: false, focus: focusMain}); !reflect.DeepEqual(got, want) {
		t.Errorf("after the button, sidebar = %+v, want %+v", got, want)
	}
	e.press("\\", "\\")
	if got, want := e.navState(), (navState{hidden: false, focus: focusMain}); !reflect.DeepEqual(got, want) {
		t.Errorf("after \\ twice, sidebar = %+v, want %+v", got, want)
	}
}

// Going to the sidebar, as h does from the overview, shows it.
func TestGoingToTheSidebarShowsIt(t *testing.T) {
	e := goldenEnv(t)
	e.openNav("Overview")
	e.press("\\", "h")
	if got, want := e.navState(), (navState{hidden: false, focus: focusViews}); !reflect.DeepEqual(got, want) {
		t.Errorf("after \\ h, sidebar = %+v, want %+v", got, want)
	}
}

// A right click on the sidebar's title opens its menu, which hides it.
func TestHideSidebarFromItsMenu(t *testing.T) {
	e := goldenEnv(t)
	e.openNav("Overview")
	_, cmd := e.m.Update(tea.MouseClickMsg{X: 2, Y: 0, Button: tea.MouseRight})
	e.drain(cmd)
	if e.m.mode != modePicker {
		t.Fatalf("right click on the sidebar's title: mode %d, want the menu", e.m.mode)
	}
	var got []string
	for _, it := range e.m.picker.items {
		got = append(got, e.m.picker.title+": "+it.value+" "+it.note)
	}
	if want := []string{"Sidebar: hide sidebar \\"}; !reflect.DeepEqual(got, want) {
		t.Errorf("sidebar menu = %q, want %q", got, want)
	}
	e.pressRun("enter")
	if got, want := e.navState(), (navState{hidden: true, focus: focusMain, controls: []string{"show sidebar"}}); !reflect.DeepEqual(got, want) {
		t.Errorf("after hide sidebar, sidebar = %+v, want %+v", got, want)
	}
}
