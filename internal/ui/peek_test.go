package ui

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// Resting the pointer on another message shows a card with its sender and
// first lines, without opening it; a key hides it, and the message already
// in the reader gets none.
func TestRestingOnAMessageShowsAPreviewCard(t *testing.T) {
	t.Setenv("POSTE_NO_IMAGES", "1")
	m := fixture(t)
	m.width, m.height = 120, 34
	rowOf := func(subject string) (int, int) {
		for y, line := range strings.Split(ansi.Strip(m.frame()), "\n") {
			if i := strings.Index(line, subject); i >= 0 {
				return ansi.StringWidth(line[:i]), y
			}
		}
		t.Fatalf("%q is not in the list", subject)
		return 0, 0
	}
	rest := func(x, y int) tea.Cmd {
		n, cmd := m.Update(mouseMsg{X: x, Y: y, Action: mouseMotion, Button: tea.MouseNone})
		m = n.(Model)
		return cmd
	}
	target := m.messages[1]
	want, err := m.service.Read(context.Background(), "INBOX", target)
	if err != nil {
		t.Fatal(err)
	}
	first := strings.Fields(peekText(&want, 40)[0])[0]

	x, y := rowOf(target.Subject[:12])
	if rest(x, y) == nil {
		t.Fatal("resting on a message did not start the wait for a card")
	}
	if strings.Contains(ansi.Strip(m.frame()), "╭") {
		t.Fatal("the card showed before the pointer rested")
	}
	n, load := m.Update(peekDue{m.peek.token})
	m = runCmds(n.(Model), load)
	frame := ansi.Strip(m.frame())
	if !strings.Contains(frame, "╭") || !strings.Contains(frame, first) {
		t.Fatalf("no card with %q:\n%s", first, frame)
	}
	if m.letter.UID == target.UID || !m.messages[1].Unread && target.Unread {
		t.Fatal("the preview opened the message or marked it read")
	}

	m, _ = key(m, "j")
	if strings.Contains(ansi.Strip(m.frame()), "╭") {
		t.Fatal("a key press left the card up")
	}

	x, y = rowOf(m.messages[m.cursor].Subject[:12])
	if rest(x, y) != nil {
		t.Fatal("the message in the reader got a card")
	}
}
