package ui

import (
	"image/color"
	"poste/internal/terminaltext"
	"regexp"
	"strconv"
	"strings"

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
	for i, line := range lines {
		line = ansi.Truncate(line, width, "")
		padding := strings.Repeat(" ", max(0, width-ansi.StringWidth(line)))
		line = sgrPattern.ReplaceAllStringFunc(line, func(code string) string {
			if resetsBackground(code) {
				return code + bg
			}
			return code
		})
		lines[i] = bg + line + bg + padding + "\x1b[0m"
	}
	// A tall heading and the row above it repaint together.
	for i := len(lines) - 1; i > 0; i-- {
		lines[i-1] = terminaltext.DependBelow(lines[i-1], lines[i])
		lines[i] = terminaltext.Depend(lines[i], lines[i-1])
	}
	return strings.Join(lines, "\n")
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
