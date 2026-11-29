package terminaltext

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/rivo/uniseg"
)

var (
	headingMarker       = "\x1b_poste-heading-" + markerNonce + ";"
	headingNativeMarker = "\x1b_poste-heading-native-" + markerNonce + ";"
)

// headingChunkCanScale reports whether Kitty's text-sizing protocol can safely
// render a grapheme. Color emoji stay at native size because Kitty may replace
// them with placeholder cells when they are embedded in a scaled OSC 66 span.
func headingChunkCanScale(text string) bool {
	for _, r := range text {
		if unicode.Is(unicode.So, r) || r == '\ufe0f' || r == '\u20e3' || r >= '\U0001f3fb' && r <= '\U0001f3ff' {
			return false
		}
	}
	return true
}

func HasScalableHeadingText(text string) bool {
	graphemes := uniseg.NewGraphemes(text)
	for graphemes.Next() {
		group := graphemes.Str()
		if strings.TrimSpace(group) != "" && headingChunkCanScale(group) {
			return true
		}
	}
	return false
}

// Large prepares a 1.5x heading. Each line must be drawn on the SECOND row of
// a two-row band: the writer moves up to paint after both rows have been cleared.
// Visible placeholders keep layout and selection in physical terminal cells.
func Large(text string) string {
	var out strings.Builder
	chunk, cells := "", 0
	flush := func() {
		if cells == 0 {
			return
		}
		width := 2 * ((cells*3 + 3) / 4)
		fmt.Fprintf(&out, "%s%d;%s%s%s", headingMarker, width,
			base64.RawStdEncoding.EncodeToString([]byte(chunk)), markerEnd, strings.Repeat("\u00a0", width))
		chunk, cells = "", 0
	}
	for s := Prepare(text); len(s) > 0; {
		_, w, n, plain := Decode(s)
		if n == 0 {
			break
		}
		s = s[n:]
		if w == 0 {
			continue
		}
		if plain == " " {
			flush()
			out.WriteByte(' ')
			continue
		}
		if !headingChunkCanScale(plain) {
			flush()
			fmt.Fprintf(&out, "%s%d;%s%s%s", headingNativeMarker, w,
				base64.RawStdEncoding.EncodeToString([]byte(plain)), markerEnd, strings.Repeat("\u00a0", w))
			continue
		}
		if cells+w > 4 {
			flush()
		}
		chunk += plain
		cells += w
		if cells >= 4 {
			flush()
		}
	}
	flush()
	return out.String()
}

func decodeHeading(s string) (seq string, width, n int, plain string) {
	return decodeHeadingMarker(s, headingMarker, 2, 14)
}

func decodeNativeHeading(s string) (seq string, width, n int, plain string) {
	return decodeHeadingMarker(s, headingNativeMarker, 1, 14)
}

func decodeHeadingMarker(s, marker string, minWidth, maxWidth int) (seq string, width, n int, plain string) {
	if !strings.HasPrefix(s, marker) {
		return
	}
	stop := strings.Index(s, markerEnd)
	if stop < 0 {
		return
	}
	fields := strings.Split(s[len(marker):stop], ";")
	if len(fields) != 2 {
		return
	}
	w, err := strconv.Atoi(fields[0])
	if err != nil || w < minWidth || w > maxWidth {
		return
	}
	if marker == headingMarker && w%2 != 0 {
		return
	}
	text, err := base64.RawStdEncoding.DecodeString(fields[1])
	if err != nil {
		return
	}
	decoded := string(text)
	for _, r := range decoded {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return
		}
	}
	padding := strings.Repeat("\u00a0", w)
	if !strings.HasPrefix(s[stop+len(markerEnd):], padding) {
		return
	}
	n = stop + len(markerEnd) + len(padding)
	return s[:n], w, n, decoded
}

func HasLarge(s string) bool { return strings.Contains(s, headingMarker) }

// Depend ties the cells of a large heading and the row above it to each
// other. A heading is painted from its lower row up into the row above, so
// drawing that row erases the heading, and a changed heading leaves its old
// upper half in a row whose own cells did not change. Bubble Tea redraws only
// cells that changed: tagging every blank cell of the row above with a hash
// of the heading, and every heading cell with a hash of the row above, makes
// either change repaint both rows. The output writer removes the tags.
func Depend(line, above string) string {
	if !HasLarge(line) {
		return line
	}
	return tagBlanks(line, above, "\u00a0")
}

// DependBelow tags the blank cells of the row above a large heading.
func DependBelow(line, below string) string {
	if !HasLarge(below) || HasLarge(line) {
		return line
	}
	return tagBlanks(line, below, " ", "\u00a0")
}

func tagBlanks(line, other string, blanks ...string) string {
	tag := fmt.Sprintf("%s%x%s", redrawMarker, sha256.Sum256([]byte(other)), markerEnd)
	pairs := make([]string, 0, 2*len(blanks))
	for _, blank := range blanks {
		pairs = append(pairs, blank, tag+blank)
	}
	return strings.NewReplacer(pairs...).Replace(line)
}
