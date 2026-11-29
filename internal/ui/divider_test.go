package ui

import (
	"strings"
	"testing"

	"github.com/hacke-rc/poste/internal/account"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// Dragging the border between the list and the reader moves it with the
// pointer, within the setting's 25–50% range, and saves the width.
func TestDraggingTheListBorderResizesIt(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("POSTE_NO_IMAGES", "1")
	m := fixture(t)
	m.width, m.height = 160, 34
	border := m.readerLeft() - 1
	if line := strings.Split(ansi.Strip(m.frame()), "\n")[mailTopPadding+5]; []rune(ansi.Cut(line, border, border+1))[0] != '│' {
		t.Fatalf("setup: no border at %d: %q", border, line)
	}
	mouse := func(m Model, x int, action mouseAction) Model {
		n, _ := m.Update(mouseMsg{X: x, Y: mailTopPadding + 5, Button: tea.MouseLeft, Action: action})
		return n.(Model)
	}
	m = mouse(m, border, mousePress)
	m = mouse(m, border+15, mouseMotion)
	if got := m.readerLeft() - 1; got < border+13 || got > border+17 || !m.resizing {
		t.Fatalf("the border is at %d after dragging to %d", got, border+15)
	}
	m = mouse(m, 159, mouseMotion) // past the limit
	m = mouse(m, 159, mouseRelease)
	if m.resizing || m.prefs.ListWidth != 50 {
		t.Fatalf("after release: resizing %v, width %d%%", m.resizing, m.prefs.ListWidth)
	}
	if saved, err := account.LoadPreferences(); err != nil || saved.ListWidth != 50 {
		t.Fatalf("saved width %d (%v)", saved.ListWidth, err)
	}
	// A press anywhere else does not start a drag.
	m = mouse(m, m.readerLeft()+10, mousePress)
	m = mouse(m, 30, mouseMotion)
	if m.resizing || m.prefs.ListWidth != 50 {
		t.Fatal("a drag in the reader moved the border")
	}
}
