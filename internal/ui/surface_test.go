package ui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func TestPaintFrameCoversNestedResetsAndPadding(t *testing.T) {
	previous := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(previous) })
	bg := "\x1b[48;2;24;27;32m"
	frame := paintFrame("\x1b[1mInbox\x1b[0m  12\n\x1b[48;2;41;51;47mSelected\x1b[49m", 20, 4)
	lines := strings.Split(frame, "\n")
	if len(lines) != 4 {
		t.Fatal("wrong canvas height")
	}
	for _, line := range lines {
		if ansi.StringWidth(line) != 20 || !strings.HasPrefix(line, bg) {
			t.Fatalf("unpainted row: %q", line)
		}
	}
	if !strings.Contains(frame, "\x1b[0m"+bg+"  12") {
		t.Fatal("style reset exposed terminal background")
	}
	if !strings.Contains(frame, "\x1b[48;2;41;51;47mSelected") {
		t.Fatal("selection lost its background")
	}
}
func TestBackgroundResetsRespectColorArguments(t *testing.T) {
	for _, tc := range []struct {
		code string
		want bool
	}{{"\x1b[0m", true}, {"\x1b[m", true}, {"\x1b[49m", true}, {"\x1b[39m", false}, {"\x1b[38;2;0;49;0m", false}, {"\x1b[0;48;2;0;49;0m", false}, {"\x1b[48;2;0;49;0;0m", true}, {"\x1b[38:2:0:0:0m", false}} {
		if got := resetsBackground(tc.code); got != tc.want {
			t.Fatalf("%q got %v", tc.code, got)
		}
	}
}
func TestAllPaneRowsPaintedAfterResize(t *testing.T) {
	previous := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(previous) })
	for _, width := range []int{65, 80, 109, 110, 140} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			m := fixture(t)
			m.width = width
			m.height = 30
			m.updateBody()
			frame := m.View()
			for _, line := range strings.Split(frame, "\n") {
				if !strings.HasPrefix(line, "\x1b[48;2;24;27;32m") || ansi.StringWidth(line) != width {
					t.Fatal("transparent or short resized row")
				}
			}
		})
	}
}
