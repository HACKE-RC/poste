package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// Every pane divider runs into the rule above the footer through a ┴, in
// each layout: with and without the mailbox rail, and with the reader full
// screen beside its attachments.
func TestPaneDividersJoinTheFooterRule(t *testing.T) {
	for _, tc := range []struct {
		name       string
		width      int
		fullscreen bool
		joins      int
	}{{"rail", 120, false, 2}, {"narrow", 80, false, 1}, {"fullscreen", 120, true, 1}} {
		m := fixture(t)
		m.resize(tea.WindowSizeMsg{Width: tc.width, Height: 30})
		m.readerFullscreen = tc.fullscreen
		lines := strings.Split(ansi.Strip(m.frame()), "\n")
		above, rule := []rune(lines[len(lines)-4]), []rune(lines[len(lines)-3])
		joins := 0
		for x, r := range rule {
			if r == '┴' {
				joins++
				if x >= len(above) || above[x] != '│' {
					t.Errorf("%s: ┴ at %d has no divider above it:\n%s\n%s", tc.name, x, string(above), string(rule))
				}
			}
		}
		if joins != tc.joins {
			t.Errorf("%s: %d joins, want %d:\n%s\n%s", tc.name, joins, tc.joins, string(above), string(rule))
		}
	}
}
