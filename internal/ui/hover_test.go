package ui

import (
	"regexp"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// Moving the pointer over something clickable tints it; the selected row is
// left as it is, and a move within the same zone is dropped before Update.
func TestHoverTintsWhatAClickWouldHit(t *testing.T) {
	t.Setenv("POSTE_NO_IMAGES", "1")
	m := fixture(t)
	m.width, m.height = 120, 34
	tint := surfacePrefix(lipgloss.Blend1D(5, themeStyles().ink, themeStyles().selectedBG)[3])

	frame := m.frame()
	lines := strings.Split(ansi.Strip(frame), "\n")
	row, x := -1, -1
	for y, line := range lines {
		if i := strings.Index(line, m.messages[1].Subject[:12]); i >= 0 && row < 0 {
			row, x = y, ansi.StringWidth(line[:i])
		}
	}
	if row < 0 || strings.Contains(frame, tint) {
		t.Fatalf("setup: row %d, tint already drawn %v", row, strings.Contains(frame, tint))
	}

	move := func(m Model, x, y int) (Model, bool) {
		msg := FilterMotion(m, tea.MouseMotionMsg{X: x, Y: y})
		if msg == nil {
			return m, false
		}
		n, _ := m.Update(msg)
		return n.(Model), true
	}
	var passed bool
	if m, passed = move(m, x, row); !passed {
		t.Fatal("the first move onto a row was dropped")
	}
	hovered := strings.Split(m.frame(), "\n")
	// The colour the terminal ends up with under the subject's text.
	subject := m.messages[1].Subject[:12]
	before := hovered[row][:strings.Index(hovered[row], subject)]
	bgs := regexp.MustCompile(`48;2;\d+;\d+;\d+`).FindAllString(before, -1)
	if want := sgrColor(lipgloss.Blend1D(5, themeStyles().ink, themeStyles().selectedBG)[3]); len(bgs) == 0 || bgs[len(bgs)-1] != want {
		t.Fatalf("the hovered row's text is on %v, want %s: %q", bgs, want, hovered[row])
	}
	for y, line := range hovered {
		if y != row && y != row-1 && strings.Contains(line, tint) {
			t.Fatalf("row %d is tinted too: %q", y, ansi.Strip(line))
		}
	}
	if ansi.Strip(strings.Join(hovered, "\n")) != ansi.Strip(frame) {
		t.Fatal("the hover changed the text on screen")
	}
	if _, passed = move(m, x+3, row); passed {
		t.Fatal("a move within the same row reached Update")
	}

	// The selected message keeps its own highlight.
	selected := -1
	for y, line := range lines {
		if i := strings.Index(line, m.messages[m.cursor].Subject[:12]); i >= 0 && ansi.StringWidth(line[:i]) == x {
			selected = y
			break
		}
	}
	if m, passed = move(m, x, selected); !passed {
		t.Fatal("moving to another row was dropped")
	}
	if strings.Contains(m.frame(), tint) {
		t.Fatal("the selected row was tinted")
	}

	// Leaving the window clears it.
	m, _ = move(m, x, row)
	n, _ := m.Update(tea.BlurMsg{})
	if m = n.(Model); strings.Contains(m.frame(), tint) {
		t.Fatal("the tint stayed after the window lost focus")
	}
}
