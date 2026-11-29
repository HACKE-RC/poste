package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/htmlmail"
)

// A picture of 60 columns over a 600 pixel page: a cell is 10 by 20 pixels.
// A link is drawn at x 100-140, y 40-60, which is row 2, columns 10-13, and
// a line of text at y 100-120, row 5.
func pictureFixture(t *testing.T) Model {
	t.Setenv("TERM", "xterm-kitty")
	t.Setenv("TMUX", "")
	t.Setenv("POSTE_NO_IMAGES", "")
	m := fixture(t)
	m.prefs.HideEmailAddresses = false
	m.html.original, m.html.content = true, "\n\n"+strings.Repeat("picture\n", 20)
	m.updateBody()
	m.viewport.SetYOffset(0)
	m.html.picture = htmlmail.Snapshot{Columns: 60, PageWidth: 600, Row: 20,
		Links: []htmlmail.Link{{URL: "https://example.com/deal", Box: htmlmail.Box{X: 100, Y: 40, W: 40, H: 20}}},
		Runs:  []htmlmail.TextRun{{Text: "Hello world", Box: htmlmail.Box{X: 0, Y: 100, W: 110, H: 20}}},
	}
	m.html.pictureRows = 20
	return m
}

// screenAt is where cell (row, col) of the picture is on screen.
func screenAt(m Model, row, col int) (int, int) {
	return m.readerLeft() + 3 + col, m.readerBodyTop() + m.html.pictureLine + row
}

func TestPictureLinkTurnsPointerAndOpensOnClick(t *testing.T) {
	m := pictureFixture(t)
	x, y := screenAt(m, 2, 11)
	if got := m.pictureLinkAt(x, y); got != "https://example.com/deal" {
		t.Fatalf("link at the link's cell = %q", got)
	}
	if got := m.pictureLinkAt(screenAt(m, 2, 9)); got != "" {
		t.Fatalf("link beside it = %q", got)
	}
	// Moving onto the link makes a hand, moving off it the default arrow,
	// and moving within either sends nothing more.
	for _, step := range []struct {
		row, col int
		want     string
	}{{2, 11, "pointer"}, {2, 12, ""}, {4, 0, "default"}, {5, 0, ""}} {
		px, py := screenAt(m, step.row, step.col)
		cmd, _ := m.mouseEvent(mouseMsg{X: px, Y: py, Action: mouseMotion})
		want := ""
		if step.want != "" {
			want = "\x1b]22;" + step.want + "\x07"
		}
		if got := rawOutput(cmd); got != want {
			t.Fatalf("moving to %d,%d sent %q, want shape %q", step.row, step.col, got, step.want)
		}
	}
	// A motion onto a link is not filtered away as one that changes nothing.
	m.drawn = new(drawnCache)
	m.drawn.snap.Store(&drawnSnapshot{})
	ox, oy := screenAt(m, 4, 0)
	m.pointer, m.pointerIn = screenPoint{ox, oy}, true
	if FilterMotion(m, tea.MouseMotionMsg{X: x, Y: y}) == nil {
		t.Fatal("motion onto a picture link was dropped")
	}
	m.mouseEvent(mouseMsg{X: x, Y: y, Action: mousePress, Button: tea.MouseLeft})
	if !m.selection.active || !m.selection.picture || m.selection.link != "https://example.com/deal" {
		t.Fatalf("press on the link: %+v", m.selection)
	}
	cmd, _ := m.mouseEvent(mouseMsg{X: x, Y: y, Action: mouseRelease, Button: tea.MouseLeft})
	if cmd == nil || m.selection.active {
		t.Fatal("click on the link did not open it")
	}
}

func TestDragOnPictureCopiesItsText(t *testing.T) {
	m := pictureFixture(t)
	x, y := screenAt(m, 4, 0)
	m.mouseEvent(mouseMsg{X: x, Y: y, Action: mousePress, Button: tea.MouseLeft})
	ex, ey := screenAt(m, 5, 4) // "Hello" is columns 0-4
	cmd, _ := m.mouseEvent(mouseMsg{X: ex, Y: ey, Action: mouseMotion, Button: tea.MouseLeft})
	if out := rawOutput(cmd); !strings.Contains(out, "c=5,r=1") || strings.Count(out, "a=p") != 2 {
		t.Fatalf("drag over two rows did not tint them: %q", out)
	}
	if !strings.Contains(m.selectionView("plain"), "plain") {
		t.Fatal("picture drag restyled the reader's text")
	}
	if got := m.pictureText(m.selection.start, m.selection.end); got != "Hello" {
		t.Fatalf("dragged text = %q", got)
	}
	cmd, _ = m.mouseEvent(mouseMsg{X: ex, Y: ey, Action: mouseRelease, Button: tea.MouseLeft})
	if cmd == nil || m.selection.active {
		t.Fatal("release did not copy")
	}
}

// rawOutput is what a command writes straight to the terminal.
func rawOutput(cmd tea.Cmd) string {
	if cmd == nil {
		return ""
	}
	var out strings.Builder
	var walk func(tea.Msg)
	walk = func(msg tea.Msg) {
		switch v := msg.(type) {
		case tea.RawMsg:
			out.WriteString(v.Msg.(string))
		case tea.BatchMsg:
			for _, c := range v {
				if c != nil {
					walk(c())
				}
			}
		}
	}
	walk(cmd())
	return out.String()
}
