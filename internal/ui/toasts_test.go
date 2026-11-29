package ui

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/hacke-rc/poste/internal/terminaltext"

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
		if _, ok := msg.(statusFade); ok {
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

// A mail change appears in a toast at the bottom right, which a click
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
	for y, line := range lines {
		if i := strings.Index(line, "✓ Archived · z undo"); i >= 0 {
			row, x = y, ansi.StringWidth(line[:i])
		}
	}
	if row < 34/2 || x < 120/2 {
		t.Fatalf("no toast at the bottom right:\n%s", strings.Join(lines, "\n"))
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

	// The newest toast sits on top of the stack.
	m.toast("Older toast", toastDone)
	m.toast("Newer toast", toastDone)
	for i := range m.toasts {
		m.toasts[i].born = time.Now().Add(-time.Second)
	}
	frame := ansi.Strip(m.frame())
	older, newer := strings.Index(frame, "Older toast"), strings.Index(frame, "Newer toast")
	if older < 0 || newer < 0 || newer > older {
		t.Fatalf("want the newer toast above the older one:\n%s", frame)
	}
}

// A toast over a Kitty heading keeps each heading chunk whole or turns it
// into blanks, so the row keeps its width and every marker still reaches
// the terminal as a heading; a cut marker froze the screen.
func TestToastOverAHeadingKeepsItsMarkersWhole(t *testing.T) {
	line := "   " + terminaltext.Large("Security alert for your account") + strings.Repeat(" ", 20)
	width := terminaltext.Width(line)
	for x := 3; x+12 <= width; x++ {
		got := overlayCells(line, x, "│ ✓ Undone │")
		if w := terminaltext.Width(got); w != width {
			t.Fatalf("x=%d: row is %d cells, want %d", x, w, width)
		}
		for rest := got; rest != ""; {
			seq, w, n, _ := terminaltext.Decode(rest)
			if strings.Contains(seq, "poste-heading") && w == 0 {
				t.Fatalf("x=%d: the toast broke a heading marker: %q", x, got)
			}
			rest = rest[n:]
		}
		var out bytes.Buffer
		writer := terminaltext.NewWriter(&out)
		writer.Write([]byte(got + "\r\nafter"))
		if s := out.String(); strings.Contains(s, "poste-heading") || !strings.Contains(s, "✓ Undone") || !strings.HasSuffix(s, "after") {
			t.Fatalf("x=%d: the terminal got %q", x, s)
		}
	}
}
