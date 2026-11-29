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
	ex, ey := screenAt(m, 5, 4) // "Hello" is columns 0-4 on row 5; row 4 is blank
	cmd, _ := m.mouseEvent(mouseMsg{X: ex, Y: ey, Action: mouseMotion, Button: tea.MouseLeft})
	out := rawOutput(cmd)
	if !strings.Contains(out, "a=T,f=32,o=z") || !strings.Contains(out, "c=5,r=1") {
		t.Fatalf("drag did not emit tight pixel-accurate overlay over row 5 only: %q", out)
	}
	// Repeating motion without changing selected boxes emits nothing.
	dup, _ := m.mouseEvent(mouseMsg{X: ex, Y: ey, Action: mouseMotion, Button: tea.MouseLeft})
	if got := rawOutput(dup); got != "" {
		t.Fatalf("unchanged motion emitted duplicate overlay: %q", got)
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
	if !strings.Contains(rawOutput(cmd), clearPictureHighlight()) {
		t.Fatal("release did not clear picture highlight")
	}
}

func TestPictureTallHeadingHighlightAndOverlayCleanup(t *testing.T) {
	m := pictureFixture(t)
	m.html.picture.Runs = []htmlmail.TextRun{
		{Text: "See what's new", Box: htmlmail.Box{X: 200, Y: 200, W: 200, H: 40}},
		{Text: "on Instagram", Box: htmlmail.Box{X: 210, Y: 244, W: 180, H: 40}},
	}
	m.html.pictureRows = 20
	sx, sy := screenAt(m, 10, 20)
	ex, ey := screenAt(m, 11, 33)
	m.mouseEvent(mouseMsg{X: sx, Y: sy, Action: mousePress, Button: tea.MouseLeft})
	cmd, _ := m.mouseEvent(mouseMsg{X: ex, Y: ey, Action: mouseMotion, Button: tea.MouseLeft})
	out := rawOutput(cmd)
	// Tight overlay spans only the heading width (~14 cols), NOT the full 60-col width,
	// and spans both rows (r=2) of the 40px heading in a single placement.
	if !strings.Contains(out, "r=2,z=1") || strings.Contains(out, "c=60,") {
		t.Fatalf("tall heading overlay had wrong bounds: %q", out)
	}
	if got := m.pictureText(m.selection.start, m.selection.end); got != "See what's" {
		t.Fatalf("tall heading dragged text = %q, want %q", got, "See what's")
	}
	// Pressing Esc cancels selection and syncGraphics clears the orphaned overlay.
	next, escCmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	if m.selection.active {
		t.Fatal("Esc did not cancel active picture selection")
	}
	if !strings.Contains(rawOutput(escCmd), clearPictureHighlight()) {
		t.Fatalf("Esc left orphaned Kitty selection overlay: %q", rawOutput(escCmd))
	}
}

func TestPictureDoubleAndTripleClickSelectWordAndLine(t *testing.T) {
	m := pictureFixture(t)
	x, y := screenAt(m, 5, 7) // inside "world"
	// Click 1
	m.mouseEvent(mouseMsg{X: x, Y: y, Action: mousePress, Button: tea.MouseLeft})
	m.mouseEvent(mouseMsg{X: x, Y: y, Action: mouseRelease, Button: tea.MouseLeft})
	// Click 2 -> selects word "world"
	cmd, _ := m.mouseEvent(mouseMsg{X: x, Y: y, Action: mousePress, Button: tea.MouseLeft})
	if !m.selection.active || !m.selection.fixed || m.selection.pictureSel.Text != "world" {
		t.Fatalf("double-click selection = %+v", m.selection.pictureSel)
	}
	if out := rawOutput(cmd); !strings.Contains(out, "a=T,f=32,o=z") {
		t.Fatalf("double-click did not paint overlay: %q", out)
	}
	m.mouseEvent(mouseMsg{X: x, Y: y, Action: mouseRelease, Button: tea.MouseLeft})
	// Click 3 -> selects line "Hello world"
	cmd, _ = m.mouseEvent(mouseMsg{X: x, Y: y, Action: mousePress, Button: tea.MouseLeft})
	if !m.selection.active || !m.selection.fixed || m.selection.pictureSel.Text != "Hello world" {
		t.Fatalf("triple-click selection = %+v", m.selection.pictureSel)
	}
	if out := rawOutput(cmd); !strings.Contains(out, "a=T,f=32,o=z") {
		t.Fatalf("triple-click did not paint overlay: %q", out)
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
