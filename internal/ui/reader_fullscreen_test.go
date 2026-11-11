package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestFullscreenReaderPreservesInboxAndScroll(t *testing.T) {
	t.Setenv("POSTE_NO_IMAGES", "1")
	m := fixture(t)
	m.letter.Attachments = nil // A message without files uses the entire width.
	m.letter.HTML = ""
	m.letter.Body = strings.Repeat("A line to read.\n", 100)
	m.updateBody()
	m.viewport.SetYOffset(10)
	uid, cursor, folder, focus := m.letter.UID, m.cursor, m.folder, m.focus
	m, _ = key(m, "F")
	if !m.readerFullscreen || m.focus != paneReader || m.readerWidth() != m.width || m.viewport.Width != m.width-6 {
		t.Fatal("reader did not expand to terminal width")
	}
	frame := ansi.Strip(m.View())
	if strings.Contains(frame, "MAILBOXES") || strings.Contains(frame, "/ Search") || !strings.Contains(frame, "F split") {
		t.Fatal("fullscreen retained list UI or lost exit hint")
	}
	if m.viewport.YOffset != 10 {
		t.Fatal("expanding reset scroll")
	}
	m, _ = key(m, "j")
	if m.viewport.YOffset != 11 || m.cursor != cursor {
		t.Fatal("j navigated hidden inbox")
	}
	m, _ = key(m, "esc")
	if m.readerFullscreen || m.focus != focus || m.letter.UID != uid || m.cursor != cursor || m.folder != folder || m.viewport.YOffset != 11 {
		t.Fatal("return to split view lost position")
	}
}

func TestFullscreenMouseUsesExpandedReaderCoordinates(t *testing.T) {
	t.Setenv("POSTE_NO_IMAGES", "1")
	m := fixture(t)
	m.letter.HTML = ""
	m.letter.Body = "https://example.com/fullscreen\n" + strings.Repeat("More body text.\n", 100)
	m.updateBody()
	m, _ = key(m, "F")
	p := screenPoint{3, m.readerBodyTop()}
	m.mouse(tea.MouseMsg{X: p.x, Y: p.y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if m.selection.link != "https://example.com/fullscreen" {
		t.Fatal("link hit testing kept split coordinates")
	}
	m.selection = readerSelection{}
	m.mouse(tea.MouseMsg{X: 5, Y: m.readerBodyTop(), Button: tea.MouseButtonWheelDown})
	if m.viewport.YOffset != 3 {
		t.Fatal("wheel did not scroll fullscreen reader")
	}
	m.mouse(tea.MouseMsg{X: 5, Y: mailTopPadding + m.contentHeight() - 1, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if m.menu.kind != menuNone {
		t.Fatal("invisible account switcher intercepted body click")
	}
	m, _ = key(m, "/")
	if !m.readerFullscreen || !m.readerFind.editing || m.searching {
		t.Fatal("slash did not search inside the fullscreen email")
	}
}

func TestFullscreenConversationSurvivesEscapeAndResize(t *testing.T) {
	t.Setenv("POSTE_NO_IMAGES", "1")
	m := fixture(t)
	cmd := m.openThread()
	next, _ := m.Update(cmd())
	m = next.(Model)
	active := m.thread.active
	m, _ = key(m, "F")
	next, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 26})
	m = next.(Model)
	if m.viewport.Width != 80-m.attachmentSidebarWidth()-6 {
		t.Fatal("fullscreen resize kept split width")
	}
	m, _ = key(m, "esc")
	if m.readerFullscreen || !m.thread.open || m.thread.active != active {
		t.Fatal("Esc closed conversation instead of restoring split view")
	}
}
