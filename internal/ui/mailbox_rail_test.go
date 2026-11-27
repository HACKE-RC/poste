package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestMailboxRailToggleReclaimsWidthAndFocus(t *testing.T) {
	t.Setenv("POSTE_NO_IMAGES", "1")
	m := fixture(t)
	m.width, m.height = 150, 36
	m.focus = paneFolders
	visibleListWidth := m.listWidth()
	if !m.mailboxRailVisible() || !strings.Contains(ansi.Strip(m.frame()), "MAILBOXES") {
		t.Fatal("wide layout did not begin with a mailbox panel")
	}

	m, _ = key(m, "ctrl+b")
	frame := ansi.Strip(m.frame())
	if m.mailboxRailVisible() || !m.mailboxRailHidden || m.focus != paneList {
		t.Fatal("mailbox panel did not hide or release its focus")
	}
	if strings.Contains(frame, "MAILBOXES") || !strings.Contains(frame, "Inbox") || !strings.Contains(frame, m.email) {
		t.Fatal("hidden layout lost its mailbox title or account control")
	}
	if m.readerLeft() != m.listWidth() || m.readerWidth()+m.listWidth() != m.width || m.listWidth() <= visibleListWidth {
		t.Fatal("message list and reader did not reclaim the panel width")
	}
	for _, row := range strings.Split(frame, "\n") {
		if ansi.StringWidth(row) != m.width {
			t.Fatal("hidden layout did not fill the terminal width")
		}
	}

	m, _ = key(m, "tab")
	if m.focus != paneReader {
		t.Fatal("Tab did not move from list to reader")
	}
	m, _ = key(m, "tab")
	if m.focus != paneList {
		t.Fatal("hidden mailbox panel remained in the focus cycle")
	}
	m, _ = key(m, "ctrl+b")
	if !m.mailboxRailVisible() || !strings.Contains(ansi.Strip(m.frame()), "MAILBOXES") {
		t.Fatal("mailbox panel did not return")
	}
}

func TestHiddenMailboxRailStaysHiddenAfterResize(t *testing.T) {
	m := fixture(t)
	m.width = 90
	m, _ = key(m, "ctrl+b")
	m.width = 150
	if m.mailboxRailVisible() {
		t.Fatal("explicitly hidden panel reappeared after resize")
	}
}
