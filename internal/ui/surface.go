package ui

import (
	"crypto/sha256"
	"fmt"
	"poste/internal/terminaltext"
	"regexp"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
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
	profile := lipgloss.ColorProfile()
	bg := ""
	if profile != termenv.Ascii {
		bg = "\x1b[" + profile.Color(string(themeStyles().ink)).Sequence(true) + "m"
	}
	for i, line := range lines {
		// A changed row above a tall heading erases its upper half. Make the
		// lower row depend on that row so Bubble Tea repaints the full glyph.
		dependency := ""
		if i > 0 && terminaltext.HasLarge(line) {
			dependency = fmt.Sprintf("\x1b]777;poste-redraw;%x\a", sha256.Sum256([]byte(lines[i-1])))
		}
		// Anchor changed rows even when the terminal and the text layout disagree
		// about character widths. Erasing with the canvas background covers the
		// physical cells that grapheme-based padding can miss (notably in Hindi).
		position := dependency + "\x1b[" + strconv.Itoa(i+1) + ";1H\x1b[2K"
		line = ansi.Truncate(line, width, "")
		padding := strings.Repeat(" ", max(0, width-ansi.StringWidth(line)))
		if bg == "" {
			lines[i] = position + line + padding
			continue
		}
		line = sgrPattern.ReplaceAllStringFunc(line, func(code string) string {
			if resetsBackground(code) {
				return code + bg
			}
			return code
		})
		lines[i] = bg + position + line + bg + padding + "\x1b[0m"
	}
	return strings.Join(lines, "\n")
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
func fillSurface(text string, background lipgloss.Color, width int) string {
	style := lipgloss.NewStyle().Background(background)
	prefix := strings.SplitN(style.Render("\x00"), "\x00", 2)[0]
	text = sgrPattern.ReplaceAllStringFunc(text, func(code string) string {
		if resetsBackground(code) {
			return code + prefix
		}
		return code
	})
	return prefix + text + strings.Repeat(" ", max(0, width-ansi.StringWidth(text))) + "\x1b[0m"
}
