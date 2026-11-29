package ui

import (
	"github.com/hacke-rc/poste/internal/terminaltext"
	"image/color"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

var sgrPattern = regexp.MustCompile("\x1b\\[([0-9;:]*)m")

// Paint every cell, including padding and borders. Nested Lip Gloss styles reset
// SGR at text boundaries; reinstate the canvas there instead of exposing the
// terminal's transparent default background. Explicit selection colors survive.
func paintFrame(content string, width, height int) string {
	if width <= 0 || height <= 0 {
		return ""
	}
	lines := strings.Split(content, "\n")
	if len(lines) > height {
		lines = lines[:height]
	}
	for len(lines) < height {
		lines = append(lines, "")
	}
	bg := surfacePrefix(themeStyles().ink)
	painted.Lock()
	reuse := painted.width == width && painted.bg == bg
	previous, current := painted.lines, make(map[string]string, len(lines))
	for i, line := range lines {
		if reuse {
			if done, ok := previous[line]; ok {
				current[line], lines[i] = done, done
				continue
			}
		}
		lines[i] = paintLine(line, width, bg)
		current[line] = lines[i]
	}
	painted.width, painted.bg, painted.lines = width, bg, current
	painted.Unlock()
	// A tall heading and the row above it repaint together.
	for i := len(lines) - 1; i > 0; i-- {
		lines[i-1] = terminaltext.DependBelow(lines[i-1], lines[i])
		lines[i] = terminaltext.Depend(lines[i], lines[i-1])
	}
	return strings.Join(lines, "\n")
}

// painted keeps the previous frame's painted rows. Measuring a row's width
// segments every grapheme, which is costly for rows of Kitty image placeholders,
// and scrolling mostly moves rows that were already painted.
var painted struct {
	sync.Mutex
	width int
	bg    string
	lines map[string]string
}

func paintLine(line string, width int, bg string) string {
	cells := ansi.StringWidth(line)
	if cells > width {
		line = ansi.Truncate(line, width, "")
		cells = ansi.StringWidth(line)
	}
	line = sgrPattern.ReplaceAllStringFunc(line, func(code string) string {
		if resetsBackground(code) {
			return code + bg
		}
		return code
	})
	return bg + line + bg + strings.Repeat(" ", max(0, width-cells)) + "\x1b[0m"
}

// surfacePrefix is the SGR sequence that paints a background.
func surfacePrefix(background color.Color) string {
	prefix, _, _ := strings.Cut(lipgloss.NewStyle().Background(background).Render("\x00"), "\x00")
	return prefix
}

func resetsBackground(code string) bool {
	parts := strings.Split(code[2:len(code)-1], ";")
	reset := false
	for i := 0; i < len(parts); i++ {
		value := strings.Split(parts[i], ":")[0]
		n, _ := strconv.Atoi(value)
		switch n {
		case 0, 49:
			reset = true
		case 40, 41, 42, 43, 44, 45, 46, 47, 100, 101, 102, 103, 104, 105, 106, 107:
			reset = false
		case 38, 48, 58:
			if n == 48 {
				reset = false
			}
			if strings.Contains(parts[i], ":") {
				continue
			}
			if i+1 < len(parts) {
				switch parts[i+1] {
				case "2":
					i += 4
				case "5":
					i += 2
				}
			}
		}
	}
	return reset
}

// Keep nested foreground styles from punching holes in a selected row or bar.
func fillSurface(text string, background color.Color, width int) string {
	prefix := surfacePrefix(background)
	text = sgrPattern.ReplaceAllStringFunc(text, func(code string) string {
		if resetsBackground(code) {
			return code + prefix
		}
		return code
	})
	return prefix + text + strings.Repeat(" ", max(0, width-ansi.StringWidth(text))) + "\x1b[0m"
}
