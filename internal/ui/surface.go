package ui

import (
	"image/color"
	"strings"
	"sync"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/hacke-rc/poste/internal/terminaltext"
)

const maxCachedSpaces = 512

var spacePool = strings.Repeat(" ", maxCachedSpaces)

func spaces(n int) string {
	if n <= 0 {
		return ""
	}
	if n <= maxCachedSpaces {
		return spacePool[:n]
	}
	return strings.Repeat(" ", n)
}

// placeholderMarks is a bitset of Kitty's row/column diacritics (all zero-width
// combining marks). Looking up a rune is O(1) with zero allocations.
var placeholderMarks [0x1E000 / 8]byte

func init() {
	for _, r := range placeholderNumbers {
		if r >= 0 && int(r) < len(placeholderMarks)*8 {
			placeholderMarks[r>>3] |= 1 << (r & 7)
		}
	}
}

func isPlaceholderMark(r rune) bool {
	return r >= 0 && int(r) < len(placeholderMarks)*8 && (placeholderMarks[r>>3]&(1<<(r&7))) != 0
}

// isSingleWidthChrome reports common 1-cell UI glyphs that carry no combining
// semantics of their own. Anything ambiguous falls back to ansi.StringWidth.
func isSingleWidthChrome(r rune) bool {
	if r >= 0x2500 && r <= 0x259F { // Box Drawing & Block Elements (─ │ ━ ▎ ▣ ▤)
		return true
	}
	switch r {
	case '\u00a0', '·', '…', '•', '●', '★', '☆', '↳', '▾', '›', '‹', '↗', '≡', '⌫', '“', '”', '’', '‘', '—', '–', '✓', '×':
		return true
	}
	return false
}

// cellWidth computes display cell width fast for ASCII, ANSI escape sequences,
// Kitty Unicode image placeholders, and single-width UI chrome, falling back to
// ansi.StringWidth for general Unicode (emoji, CJK, combining scripts, etc.).
func cellWidth(s string) int {
	n := len(s)
	w := 0
	for i := 0; i < n; {
		c := s[i]
		if c >= 0x20 && c < 0x7f {
			w++
			i++
			continue
		}
		if c == 0x1b {
			if i+1 >= n {
				return ansi.StringWidth(s)
			}
			switch s[i+1] {
			case '[':
				j := i + 2
				for j < n && s[j] >= 0x20 && s[j] < 0x40 {
					j++
				}
				if j >= n || s[j] < '@' || s[j] > '~' {
					return ansi.StringWidth(s)
				}
				i = j + 1
				continue
			case ']':
				end := strings.IndexAny(s[i+2:], "\a\x1b")
				if end < 0 {
					return ansi.StringWidth(s)
				}
				j := i + 2 + end
				if s[j] == '\a' {
					i = j + 1
					continue
				}
				if j+1 < n && s[j+1] == '\\' {
					i = j + 2
					continue
				}
				return ansi.StringWidth(s)
			case '_':
				end := strings.Index(s[i+2:], "\x1b\\")
				if end < 0 {
					return ansi.StringWidth(s)
				}
				i = i + 2 + end + 2
				continue
			default:
				return ansi.StringWidth(s)
			}
		}
		// Kitty Unicode placeholder cell: U+10EEEE (F4 8E BB AE) followed by
		// zero-width row/column/ID diacritics.
		if c == 0xF4 && i+3 < n && s[i+1] == 0x8E && s[i+2] == 0xBB && s[i+3] == 0xAE {
			w++
			i += 4
			for i < n && s[i] >= 0x80 {
				// Stop immediately if the next rune is another U+10EEEE cell.
				if s[i] == 0xF4 && i+3 < n && s[i+1] == 0x8E && s[i+2] == 0xBB && s[i+3] == 0xAE {
					break
				}
				r, size := utf8.DecodeRuneInString(s[i:])
				if !isPlaceholderMark(r) {
					break
				}
				i += size
			}
			continue
		}
		if c >= 0x80 {
			r, size := utf8.DecodeRuneInString(s[i:])
			if isSingleWidthChrome(r) {
				w++
				i += size
				continue
			}
		}
		return ansi.StringWidth(s)
	}
	return w
}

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
	cells := cellWidth(line)
	if cells > width {
		line = ansi.Truncate(line, width, "")
		cells = cellWidth(line)
	}
	line = reinstateBackground(line, bg)
	pad := max(0, width-cells)
	var b strings.Builder
	b.Grow(len(bg)*2 + len(line) + pad + 4)
	b.WriteString(bg)
	b.WriteString(line)
	b.WriteString(bg)
	b.WriteString(spaces(pad))
	b.WriteString("\x1b[0m")
	return b.String()
}

// reinstateBackground inserts bg immediately after every SGR sequence in line
// that resets the background color. Returns line unmodified with zero
// allocations when no SGR sequence resets the background.
func reinstateBackground(line, bg string) string {
	idx := strings.Index(line, "\x1b[")
	if idx < 0 {
		return line
	}
	var b strings.Builder
	copied := 0
	for i := idx; i < len(line); {
		if line[i] != 0x1b || i+1 >= len(line) || line[i+1] != '[' {
			next := strings.Index(line[i+1:], "\x1b[")
			if next < 0 {
				break
			}
			i += 1 + next
			continue
		}
		j := i + 2
		for j < len(line) && ((line[j] >= '0' && line[j] <= '9') || line[j] == ';' || line[j] == ':') {
			j++
		}
		if j < len(line) && line[j] == 'm' {
			if resetsBackgroundParams(line[i+2 : j]) {
				if b.Cap() == 0 {
					b.Grow(len(line) + len(bg)*4)
				}
				b.WriteString(line[copied : j+1])
				b.WriteString(bg)
				copied = j + 1
			}
			i = j + 1
		} else {
			i = j
		}
	}
	if copied == 0 {
		return line
	}
	b.WriteString(line[copied:])
	return b.String()
}

var surfacePrefixCache struct {
	sync.RWMutex
	values map[color.Color]string
}

// surfacePrefix is the SGR sequence that paints a background.
func surfacePrefix(background color.Color) string {
	surfacePrefixCache.RLock()
	if v, ok := surfacePrefixCache.values[background]; ok {
		surfacePrefixCache.RUnlock()
		return v
	}
	surfacePrefixCache.RUnlock()
	prefix, _, _ := strings.Cut(lipgloss.NewStyle().Background(background).Render("\x00"), "\x00")
	surfacePrefixCache.Lock()
	if surfacePrefixCache.values == nil {
		surfacePrefixCache.values = make(map[color.Color]string, 16)
	}
	surfacePrefixCache.values[background] = prefix
	surfacePrefixCache.Unlock()
	return prefix
}

func resetsBackground(code string) bool {
	if len(code) < 3 || code[0] != 0x1b || code[1] != '[' || code[len(code)-1] != 'm' {
		return false
	}
	return resetsBackgroundParams(code[2 : len(code)-1])
}

// resetsBackgroundParams parses SGR parameters (between "\x1b[" and "m")
// in-place without allocating slices or strings.
func resetsBackgroundParams(params string) bool {
	if len(params) == 0 {
		return true
	}
	reset := false
	for i := 0; i <= len(params); {
		end := i
		colon := -1
		for end < len(params) && params[end] != ';' {
			if params[end] == ':' && colon < 0 {
				colon = end
			}
			end++
		}
		numEnd := end
		if colon >= 0 {
			numEnd = colon
		}
		n := 0
		for k := i; k < numEnd; k++ {
			c := params[k]
			if c >= '0' && c <= '9' {
				n = n*10 + int(c-'0')
			}
		}
		switch n {
		case 0, 49:
			reset = true
		case 40, 41, 42, 43, 44, 45, 46, 47, 100, 101, 102, 103, 104, 105, 106, 107:
			reset = false
		case 38, 48, 58:
			if n == 48 {
				reset = false
			}
			if colon >= 0 {
				i = end + 1
				continue
			}
			if end < len(params) {
				// Peek at the next semicolon-delimited parameter (mode: "2" or "5").
				nextStart := end + 1
				nextEnd := nextStart
				for nextEnd < len(params) && params[nextEnd] != ';' {
					nextEnd++
				}
				skip := 0
				if nextEnd-nextStart == 1 {
					switch params[nextStart] {
					case '2':
						skip = 4
					case '5':
						skip = 2
					}
				}
				if skip > 0 {
					pos := end
					for s := 0; s < skip && pos < len(params); s++ {
						pos++
						for pos < len(params) && params[pos] != ';' {
							pos++
						}
					}
					i = pos + 1
					continue
				}
			}
		}
		i = end + 1
	}
	return reset
}

// Keep nested foreground styles from punching holes in a selected row or bar.
func fillSurface(text string, background color.Color, width int) string {
	prefix := surfacePrefix(background)
	text = reinstateBackground(text, prefix)
	pad := max(0, width-cellWidth(text))
	var b strings.Builder
	b.Grow(len(prefix) + len(text) + pad + 4)
	b.WriteString(prefix)
	b.WriteString(text)
	b.WriteString(spaces(pad))
	b.WriteString("\x1b[0m")
	return b.String()
}

// padBlock lays lines into an exact width x height rectangle, with padLeft
// spaces on the left of each line and right-padding (or truncation) to width.
// If widths is non-nil and has an entry for a row (>= 0), it avoids re-measuring.
func padBlock(lines []string, widths []int, padLeft, width, height int) string {
	if width <= 0 || height <= 0 {
		return ""
	}
	if len(lines) > height {
		lines = lines[:height]
	}
	inner := max(0, width-padLeft)
	left := spaces(padLeft)
	var b strings.Builder
	est := height * (width + 16)
	for _, l := range lines {
		est += len(l)
	}
	b.Grow(est)
	for i := 0; i < height; i++ {
		if i > 0 {
			b.WriteByte('\n')
		}
		if i >= len(lines) {
			b.WriteString(spaces(width))
			continue
		}
		line := lines[i]
		w := -1
		if i < len(widths) {
			w = widths[i]
		}
		if w < 0 {
			w = cellWidth(line)
		}
		if w > inner {
			line = ansi.Truncate(line, inner, "")
			w = cellWidth(line)
		}
		b.WriteString(left)
		b.WriteString(line)
		if pad := inner - w; pad > 0 {
			b.WriteString(spaces(pad))
		}
	}
	return b.String()
}

// padBlockBorderRight lays lines into an exact width x height rectangle with a
// single-column vertical border on the right edge (total width = innerWidth + 1).
func padBlockBorderRight(lines []string, innerWidth, height int, border string) string {
	if innerWidth < 0 || height <= 0 {
		return ""
	}
	if len(lines) > height {
		lines = lines[:height]
	}
	var b strings.Builder
	b.Grow(height * (innerWidth + len(border) + 16))
	for i := 0; i < height; i++ {
		if i > 0 {
			b.WriteByte('\n')
		}
		if i >= len(lines) {
			b.WriteString(spaces(innerWidth))
			b.WriteString(border)
			continue
		}
		line := lines[i]
		w := cellWidth(line)
		if w > innerWidth {
			line = ansi.Truncate(line, innerWidth, "")
			w = cellWidth(line)
		}
		b.WriteString(line)
		if pad := innerWidth - w; pad > 0 {
			b.WriteString(spaces(pad))
		}
		b.WriteString(border)
	}
	return b.String()
}

// cutPlaceholderRow slices a Kitty Unicode placeholder row (starting with its
// 24-bit foreground color and ending with \x1b[39m) to cells [left, right)
// without running UAX #29 grapheme segmentation.
func cutPlaceholderRow(line string, left, right int) (string, int, bool) {
	if !strings.HasPrefix(line, "\x1b[38;2;") || !strings.HasSuffix(line, "\x1b[39m") {
		return "", 0, false
	}
	mIdx := strings.IndexByte(line, 'm')
	if mIdx < 0 || mIdx+1 >= len(line)-5 {
		return "", 0, false
	}
	prefix := line[:mIdx+1]
	body := line[mIdx+1 : len(line)-5]
	// Must begin with U+10EEEE (F4 8E BB AE).
	if len(body) < 4 || body[0] != 0xF4 || body[1] != 0x8E || body[2] != 0xBB || body[3] != 0xAE {
		return "", 0, false
	}
	if right <= left {
		return "", 0, true
	}
	cell := 0
	startByte, endByte := -1, len(body)
	for i := 0; i < len(body); {
		if body[i] == 0xF4 && i+3 < len(body) && body[i+1] == 0x8E && body[i+2] == 0xBB && body[i+3] == 0xAE {
			if cell == left {
				startByte = i
			}
			if cell == right {
				endByte = i
				break
			}
			cell++
			i += 4
			continue
		}
		// Advance past combining diacritic bytes.
		c := body[i]
		if c < 0x80 {
			return "", 0, false
		}
		if c < 0xE0 {
			i += 2
		} else if c < 0xF0 {
			i += 3
		} else {
			i += 4
		}
	}
	if startByte < 0 {
		return "", 0, true
	}
	width := cell - left
	if endByte < len(body) {
		width = right - left
	}
	var b strings.Builder
	b.Grow(len(prefix) + (endByte - startByte) + 5)
	b.WriteString(prefix)
	b.WriteString(body[startByte:endByte])
	b.WriteString("\x1b[39m")
	return b.String(), width, true
}

// joinHorizontalExact concatenates blocks that already have exact height rows
// and fixed widths, avoiding lipgloss.JoinHorizontal's full-screen width scans.
func joinHorizontalExact(height int, blocks ...string) string {
	if len(blocks) == 0 {
		return ""
	}
	if len(blocks) == 1 {
		return blocks[0]
	}
	cols := make([][]string, len(blocks))
	totalLen := height
	for i, blk := range blocks {
		cols[i] = strings.Split(blk, "\n")
		totalLen += len(blk)
	}
	var b strings.Builder
	b.Grow(totalLen)
	for y := 0; y < height; y++ {
		if y > 0 {
			b.WriteByte('\n')
		}
		for _, lines := range cols {
			if y < len(lines) {
				b.WriteString(lines[y])
			}
		}
	}
	return b.String()
}
