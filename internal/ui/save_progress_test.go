package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/x/ansi"
)

func TestPendingSaveShowsAnimatedBarUntilCompleted(t *testing.T) {
	m := fixture(t)
	m, save := key(m, "s")
	if save == nil || !m.savingMail() {
		t.Fatal("star did not start a pending save")
	}
	m.width, m.height = 140, 35
	view := func() string { return ansi.Strip(m.messageList(m.listWidth(), m.contentHeight())) }
	first := view()
	if strings.Contains(first, "Saving") || !strings.Contains(first, "━━━") {
		t.Fatalf("pending save did not use the progress bar: %q", first)
	}
	next, _ := m.Update(spinner.TickMsg{})
	m = next.(Model)
	if first == view() {
		t.Fatal("progress bar did not move on an animation tick")
	}
	next, _ = m.Update(save())
	m = next.(Model)
	if m.savingMail() || !strings.Contains(view(), "  ━━━─") {
		t.Fatal("progress bar did not return to the focus marker after completion")
	}
}
