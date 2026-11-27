package ui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// run feeds a command's messages, and theirs, back through Update, skipping
// the toast frames that would otherwise tick forever.
func runCmds(m Model, cmd tea.Cmd) Model {
	queue := []tea.Cmd{cmd}
	for len(queue) > 0 && len(queue) < 50 {
		c := queue[0]
		queue = queue[1:]
		if c == nil {
			continue
		}
		msg := c()
		if batch, ok := msg.(tea.BatchMsg); ok {
			queue = append(queue, batch...)
			continue
		}
		if _, ok := msg.(toastFrame); ok {
			continue
		}
		n, next := m.Update(msg)
		m = n.(Model)
		queue = append(queue, next)
	}
	return m
}

// A mail change appears in a toast at the top right, which a click
// dismisses; opening a message, which marks it read, shows none.
func TestToastsAnnounceChangesOverTheScreen(t *testing.T) {
	t.Setenv("POSTE_NO_IMAGES", "1")
	m := fixture(t)
	m.width, m.height = 120, 34
	m, cmd := key(m, "enter")
	m = runCmds(m, cmd)
	if len(m.toasts) != 0 {
		t.Fatalf("opening a message showed %q", m.toasts[0].text)
	}
	m.focus = paneList
	m, cmd = key(m, "e")
	m = runCmds(m, cmd)
	if len(m.toasts) != 1 || m.toasts[0].text != "Archived · z undo" {
		t.Fatalf("archiving showed toasts %+v", m.toasts)
	}
	m.toasts[0].born = time.Now().Add(-time.Second) // fully slid in
	lines := strings.Split(ansi.Strip(m.frame()), "\n")
	row, x := -1, -1
	for y, line := range lines[:6] {
		if i := strings.Index(line, "✓ Archived · z undo"); i >= 0 {
			row, x = y, ansi.StringWidth(line[:i])
		}
	}
	if row < 0 || x < 120/2 {
		t.Fatalf("no toast at the top right:\n%s", strings.Join(lines[:6], "\n"))
	}
	if m.status != "" {
		t.Fatalf("the footer repeated the toast: %q", m.status)
	}
	n, _ := m.Update(mouseMsg{X: x, Y: row, Button: tea.MouseLeft, Action: mousePress})
	m = n.(Model)
	if len(m.toasts) != 0 {
		t.Fatal("clicking the toast did not dismiss it")
	}

	m.toast("Message sent", toastDone)
	m.toasts[0].born = time.Now().Add(-time.Minute)
	n, _ = m.Update(toastFrame{})
	m = n.(Model)
	if len(m.toasts) != 0 || strings.Contains(ansi.Strip(m.frame()), "Message sent") {
		t.Fatal("an old toast stayed on screen")
	}
}
