package ui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestPaintFrameCoversNestedResetsAndPadding(t *testing.T) {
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
	for _, width := range []int{65, 80, 109, 110, 140} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			m := fixture(t)
			m.width = width
			m.height = 30
			m.updateBody()
			frame := m.frame()
			for _, line := range strings.Split(frame, "\n") {
				if !strings.HasPrefix(line, "\x1b[48;2;24;27;32m") || ansi.StringWidth(line) != width {
					t.Fatal("transparent or short resized row")
				}
			}
		})
	}
}

func TestCellWidthMatchesAnsiStringWidth(t *testing.T) {
	// Every Kitty row/column diacritic combined with U+10EEEE.
	var allMarks strings.Builder
	allMarks.WriteString("\x1b[38;2;1;2;3m")
	for i := range len(placeholderNumbers) - 1 {
		allMarks.WriteRune(placeholderCell)
		allMarks.WriteRune(placeholderNumbers[i])
		allMarks.WriteRune(placeholderNumbers[i%40])
		allMarks.WriteRune(placeholderNumbers[0])
	}
	allMarks.WriteString("\x1b[39m")

	samples := []string{
		"",
		"plain ASCII text 123",
		"\x1b[1;38;2;200;180;150mStyled\x1b[0m text",
		"\x1b]8;;https://example.com/path\x1b\\Click here\x1b]8;;\x1b\\",
		"  ▣  Inbox   ●  ★  ↳  ─│━▎…·›‹",
		allMarks.String(),
		"a\u0301 combining accent",
		"कृपया अपना अनुभव साझा करें",
		"Hello 世界 🚀 ★\ufe0f",
	}
	for _, s := range samples {
		if got, want := cellWidth(s), ansi.StringWidth(s); got != want {
			t.Errorf("cellWidth(%q) = %d, want %d", s, got, want)
		}
	}
}

func TestCutPlaceholderRowMatchesAnsiCut(t *testing.T) {
	lines := buildPlaceholderLines(graphicsID+3, 40, 2)
	row := lines[1]
	for _, span := range [][2]int{{0, 40}, {0, 25}, {5, 30}, {10, 10}, {35, 50}, {45, 60}} {
		got, gotW, ok := cutPlaceholderRow(row, span[0], span[1])
		if !ok {
			t.Fatalf("cutPlaceholderRow rejected valid placeholder row for %v", span)
		}
		want := ansi.Cut(row, span[0], span[1])
		if ansi.Strip(got) != ansi.Strip(want) || gotW != ansi.StringWidth(want) {
			t.Fatalf("span %v: got width %d, want %d (plain match=%v)", span, gotW, ansi.StringWidth(want), ansi.Strip(got) == ansi.Strip(want))
		}
	}
}
