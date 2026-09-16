package terminaltext

import (
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/rivo/uniseg"
)

const (
	headingMarker       = "\x1b]777;poste-heading;"
	headingNativeMarker = "\x1b]777;poste-heading-native;"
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
		fmt.Fprintf(&out, "%s%d;%s\a%s", headingMarker, width,
			base64.RawStdEncoding.EncodeToString([]byte(chunk)), strings.Repeat("\u00a0", width))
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
			fmt.Fprintf(&out, "%s%d;%s\a%s", headingNativeMarker, w,
				base64.RawStdEncoding.EncodeToString([]byte(plain)), strings.Repeat("\u00a0", w))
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
	stop := strings.IndexByte(s, '\a')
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
	padding := strings.Repeat("\u00a0", w)
	if !strings.HasPrefix(s[stop+1:], padding) {
		return
	}
	n = stop + 1 + len(padding)
	return s[:n], w, n, string(text)
}

func HasLarge(s string) bool { return strings.Contains(s, headingMarker) }
