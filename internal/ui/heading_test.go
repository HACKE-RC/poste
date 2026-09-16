package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/terminaltext"
)

func TestLargeSubjectGeometrySelectionAndRedraw(t *testing.T) {
	terminaltext.Enable(true)
	defer terminaltext.Enable(false)
	m := fixture(t)
	m.width, m.height = 160, 36
	m.letter.Subject = "Weekly updates"
	m.letter.Starred = false
	m.updateBody()
	if !m.largeSubject() || m.subjectHeight() != 2 {
		t.Fatal("heading is not two rows")
	}
	if m.viewport.Height+m.readerBodyTop() != mailTopPadding+m.contentHeight() {
		t.Fatal("body geometry mismatch")
	}
	x := m.width - m.readerWidth() + 3
	for _, y := range []int{mailTopPadding, mailTopPadding + 1} {
		m.readerMouse(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
		m.readerMouse(tea.MouseMsg{X: x + 25, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionMotion})
		if m.selection.text() != m.letter.Subject {
			t.Fatalf("title selection: %q", m.selection.text())
		}
	}
	m.selection = readerSelection{}
	before := strings.Split(m.View(), "\n")
	m.query = "different search" // Changes the row above the tall title only.
	after := strings.Split(m.View(), "\n")
	if before[mailTopPadding+1] == after[mailTopPadding+1] {
		t.Fatal("upper row change will erase the title without repainting it")
	}
	m.letter.Subject = strings.Repeat("A long conversation subject ", 20)
	m.letter.Starred = true
	m.updateBody()
	if m.subjectHeight() != 4 || !strings.HasSuffix(terminaltext.Plain(m.subjectHeading()), "…") {
		t.Fatal("long subject must use at most two enlarged lines and an ellipsis")
	}
	if m.viewport.Height+m.readerBodyTop() != mailTopPadding+m.contentHeight() {
		t.Fatal("wrapped subject displaced the body")
	}
	m.width = 80
	m.updateBody()
	if m.largeSubject() || terminaltext.HasLarge(m.View()) {
		t.Fatal("narrow terminal must use normal heading")
	}
}

func TestEmojiSubjectKeepsLargeTextHeading(t *testing.T) {
	terminaltext.Enable(true)
	defer terminaltext.Enable(false)
	m := fixture(t)
	m.width, m.height = 160, 36
	m.letter.Subject = "⚡Discover the Performance Hidden in Your ASUS & ROG Laptop"
	m.updateBody()

	if !m.largeSubject() || !terminaltext.HasLarge(m.subjectHeading()) {
		t.Fatal("text around the emoji did not retain Kitty text sizing")
	}
	if got := strings.Join(strings.Fields(terminaltext.Plain(m.subjectHeading())), " "); got != m.letter.Subject {
		t.Fatalf("emoji subject changed during fallback: %q", got)
	}
	emojiHeight := m.subjectHeight()
	m.letter.Subject = strings.TrimPrefix(m.letter.Subject, "⚡")
	if emojiHeight <= 1 || emojiHeight != m.subjectHeight() {
		t.Fatalf("emoji changed enlarged title geometry: emoji=%d plain=%d", emojiHeight, m.subjectHeight())
	}
}

func TestReaderTimestampIsRightAligned(t *testing.T) {
	m := fixture(t)
	const width = 72
	line := m.readerMetaLine("a-very-long-address-for-layout@example.com", m.letter.Date, width)
	plain := terminaltext.Plain(line)
	stamp := m.letter.Date.Local().Format("Jan 2, 15:04 MST")
	if terminaltext.Width(line) != width {
		t.Fatalf("metadata width=%d want %d", terminaltext.Width(line), width)
	}
	if !strings.HasSuffix(plain, stamp) {
		t.Fatalf("timestamp is not anchored right: %q", plain)
	}
	if !strings.HasPrefix(plain, "a-very-long") {
		t.Fatalf("address disappeared: %q", plain)
	}
}

func TestReaderUsesLowercaseRecipientLabel(t *testing.T) {
	m := fixture(t)
	m.width, m.height = 100, 30
	view := terminaltext.Plain(m.reader(m.readerWidth(), m.contentHeight()))
	if !strings.Contains(view, "to "+m.letter.To) || strings.Contains(view, "To "+m.letter.To) {
		t.Fatal("reader recipient label is not lowercase")
	}
}

func TestMessageSearchHeaderClick(t *testing.T) {
	m := fixture(t)
	m.width = 140
	if !strings.Contains(terminaltext.Plain(m.messageList(m.listWidth(), m.contentHeight())), "/ Search") {
		t.Fatal("search header missing")
	}
	next, cmd := m.Update(tea.MouseMsg{X: 26, Y: mailTopPadding, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if !next.(Model).searching || cmd == nil {
		t.Fatal("search header is not clickable")
	}
}
