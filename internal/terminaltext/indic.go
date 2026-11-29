// Package terminaltext keeps Devanagari shaping groups intact through terminal
// layout. Layout sees their reserved cells; the output writer emits Kitty OSC 66.
package terminaltext

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"github.com/rivo/uniseg"
)

var markerEndBytes = []byte(markerEnd)

// Poste's private markers are APC sequences: Bubble Tea's cell renderer drops
// unknown OSC sequences but carries terminated APC sequences to the terminal
// with the next cell. The output writer turns them into Kitty OSC 66.
// A per-process random nonce prevents untrusted text from forging markers.
const markerEnd = "\x1b\\"

var markerNonce = func() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}()

var (
	marker       = "\x1b_poste-indic-" + markerNonce + ";"
	redrawMarker = "\x1b_poste-redraw-" + markerNonce + ";"
)

var enabled, scaled atomic.Bool

// Enable turns Kitty text sizing on or off: Devanagari groups get the cells
// they need, and large headings are drawn with OSC 66's scale.
func Enable(value bool) {
	enabled.Store(value)
	scaled.Store(value)
}

// EnableUnscaled reserves cells for Devanagari groups but keeps headings at
// normal size, for a terminal that shapes each group in its cells itself but
// cannot draw scaled text.
func EnableUnscaled() {
	enabled.Store(true)
	scaled.Store(false)
}

func Enabled() bool { return enabled.Load() }

// Scaled reports whether large headings may be drawn with OSC 66's scale.
func Scaled() bool { return scaled.Load() }

func indic(r rune) bool {
	return unicode.In(r, unicode.Devanagari) || r == '\u200c' || r == '\u200d'
}

func runEnd(s string) int {
	n := 0
	for n < len(s) {
		r, size := utf8.DecodeRuneInString(s[n:])
		if !indic(r) {
			break
		}
		n += size
	}
	return n
}

func hasIndicBytes(s string) bool {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case 0xE0:
			if i+1 < len(s) && (s[i+1] == 0xA4 || s[i+1] == 0xA5) {
				return true
			}
		case 0xE2:
			if i+2 < len(s) && s[i+1] == 0x80 && (s[i+2] == 0x8C || s[i+2] == 0x8D) {
				return true
			}
		}
	}
	return false
}

// Prepare reserves one extra cell per shaped group. The private OSC marker is
// zero-width to layout libraries; NBSP keeps the reserved cell with its word.
// Repeated wrapping is safe: already-prepared groups are left unchanged.
func Prepare(s string) string {
	if !Enabled() || !hasIndicBytes(s) {
		return s
	}
	var b strings.Builder
	for len(s) > 0 {
		end := runEnd(s)
		if end > 0 {
			word := s[:end]
			s = s[end:]
			if strings.HasPrefix(s, marker) {
				b.WriteString(word)
				continue
			}
			for _, group := range groups(word) {
				w := min(7, max(1, kittyCells(group)+1))
				w = max(w, spacingCells(group), ansi.StringWidth(group))
				if w > 7 {
					b.WriteString(group)
					continue
				}
				pad := w - ansi.StringWidth(group)
				b.WriteString(group)
				fmt.Fprintf(&b, "%s%d;%d%s", marker, w, pad, markerEnd)
				b.WriteString(strings.Repeat("\u00a0", pad))
			}
			continue
		}
		seq, _, n, _ := ansi.DecodeSequence(s, 0, nil)
		if n == 0 {
			break
		}
		b.WriteString(seq)
		s = s[n:]
	}
	return b.String()
}

func groups(word string) []string {
	// Never split a conjunct at a virama or its joining character.
	var syllables []string
	g := uniseg.NewGraphemes(word)
	for g.Next() {
		text := g.Str()
		if len(syllables) > 0 && strings.HasSuffix(strings.TrimRight(syllables[len(syllables)-1], "\u200c\u200d"), "\u094d") {
			syllables[len(syllables)-1] += text
		} else {
			syllables = append(syllables, text)
		}
	}
	var out []string
	current := ""
	for _, syllable := range syllables {
		candidate := current + syllable
		if current != "" && (kittyCells(candidate) > 6 || spacingCells(candidate) > 7) {
			out = append(out, current)
			current = ""
		}
		current += syllable
	}
	if current != "" {
		out = append(out, current)
	}
	return out
}

// Decode returns one display group or ANSI sequence. Plain contains the original
// text of a shaped group, so clipboard data never contains layout padding.
func Decode(s string) (seq string, width, n int, plain string) {
	if seq, width, n, plain = decodeHeading(s); n > 0 {
		return
	}
	if seq, width, n, plain = decodeNativeHeading(s); n > 0 {
		return
	}
	if end := runEnd(s); end > 0 {
		if width, n = decodeShaped(s, end); n > 0 {
			return s[:n], width, n, s[:end]
		}
	}
	seq, width, n, _ = ansi.DecodeSequenceWc(s, 0, nil)
	// A zero-column mark or joiner is still source text. Do not use display
	// width to discard accents, vowel signs, variation selectors or joiners
	// when recovering a value for copying or extraction. ANSI sequences and
	// other terminal controls continue to have no plain-text representation.
	zeroWidthText := seq != ""
	for _, r := range seq {
		if !unicode.IsMark(r) && r != '\u200c' && r != '\u200d' {
			zeroWidthText = false
			break
		}
	}
	if width > 0 || zeroWidthText {
		plain = seq
	}
	return
}

// decodeShaped measures the group Prepare builds from a Devanagari run of end
// bytes: the run, its marker and the reserved padding. n is 0 when s does not
// start with such a complete group.
func decodeShaped(s string, end int) (width, n int) {
	rest, found := strings.CutPrefix(s[end:], marker)
	if !found {
		return 0, 0
	}
	stop := strings.Index(rest, markerEnd)
	if stop < 0 {
		return 0, 0
	}
	fields := strings.Split(rest[:stop], ";")
	if len(fields) != 2 {
		return 0, 0
	}
	width, widthErr := strconv.Atoi(fields[0])
	pad, padErr := strconv.Atoi(fields[1])
	if widthErr != nil || padErr != nil || width < 1 || width > 7 || pad < 0 || pad > 7 {
		return 0, 0
	}
	padding := strings.Repeat("\u00a0", pad)
	n = end + len(marker) + stop + len(markerEnd)
	if !strings.HasPrefix(s[n:], padding) {
		return 0, 0
	}
	return width, n + len(padding)
}

func Plain(s string) string {
	var b strings.Builder
	for len(s) > 0 {
		seq, _, n, plain := Decode(s)
		if n == 0 {
			break
		}
		if plain != "" {
			b.WriteString(plain)
		} else if seq == "\n" || seq == "\t" {
			b.WriteString(seq)
		}
		s = s[n:]
	}
	return b.String()
}

// Unstyled removes styles while retaining internal shaping metadata for a
// selection highlight. The original text is recovered with Plain when copied.
func Unstyled(s string) string {
	var b strings.Builder
	for len(s) > 0 {
		seq, _, n, plain := Decode(s)
		if n == 0 {
			break
		}
		if plain != "" || seq == "\n" {
			b.WriteString(seq)
		}
		s = s[n:]
	}
	return b.String()
}

// Writer transforms after Bubble Tea's width checks, so OSC 66's embedded text
// cannot disappear from its line measurements. Split writes are buffered safely.
type Writer struct {
	dst     io.Writer
	mu      sync.Mutex
	pending string
}

func NewWriter(dst io.Writer) *Writer { return &Writer{dst: dst} }

func (w *Writer) Read(p []byte) (int, error) {
	if r, ok := w.dst.(io.Reader); ok {
		return r.Read(p)
	}
	return 0, io.EOF
}

func (w *Writer) Close() error { return w.Flush() }

func (w *Writer) Fd() uintptr {
	if f, ok := w.dst.(interface{ Fd() uintptr }); ok {
		return f.Fd()
	}
	return ^uintptr(0)
}

func (w *Writer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.pending == "" {
		if plain := scanPlainBytes(p); plain == len(p) {
			if _, err := w.dst.Write(p); err != nil {
				return 0, err
			}
			return len(p), nil
		}
	}
	s := w.pending + string(p)
	if strings.Contains(s, redrawMarker) {
		s = stripRedrawTags(s)
	}
	w.pending = s
	var out strings.Builder
	out.Grow(len(w.pending))
	for len(w.pending) > 0 {
		if plain := scanPlainString(w.pending); plain > 0 {
			out.WriteString(w.pending[:plain])
			w.pending = w.pending[plain:]
			continue
		}
		n := translateNext(&out, w.pending)
		if n == 0 {
			break
		}
		w.pending = w.pending[n:]
	}
	if out.Len() > 0 {
		if _, err := io.WriteString(w.dst, out.String()); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

// stripRedrawTags removes complete poste-redraw APC sequences without regexp overhead.
func stripRedrawTags(s string) string {
	idx := strings.Index(s, redrawMarker)
	if idx < 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for idx >= 0 {
		b.WriteString(s[:idx])
		rest := s[idx+len(redrawMarker):]
		j := 0
		for j < len(rest) && ((rest[j] >= '0' && rest[j] <= '9') || (rest[j] >= 'a' && rest[j] <= 'f')) {
			j++
		}
		if j+1 < len(rest) && rest[j] == 0x1b && rest[j+1] == '\\' {
			s = rest[j+2:]
		} else {
			// Incomplete or malformed tag; leave it intact for split-write buffering.
			b.WriteString(redrawMarker)
			s = rest
		}
		idx = strings.Index(s, redrawMarker)
	}
	b.WriteString(s)
	return b.String()
}

// scanPlainBytes returns the length of the leading prefix of p that contains
// no poste markers, no Devanagari/ZWNJ/ZWJ runs, no incomplete escape sequences
// of interest, and no trailing incomplete UTF-8 rune.
func scanPlainBytes(p []byte) int {
	n := len(p)
	for i := 0; i < n; {
		c := p[i]
		if c < 0x80 {
			if c != 0x1b {
				i++
				continue
			}
			if i+1 >= n {
				return i
			}
			switch p[i+1] {
			case '[':
				// CSI sequence: skip until final byte 0x40..0x7E.
				j := i + 2
				for j < n && p[j] >= 0x20 && p[j] < 0x40 {
					j++
				}
				if j >= n {
					return i
				}
				i = j + 1
				continue
			case '_':
				if i+2 >= n {
					return i
				}
				if p[i+2] == 'p' {
					// Potential \x1b_poste-... marker.
					return i
				}
				// Non-poste APC (e.g. Kitty graphics \x1b_G...): jump to ST (\x1b\\).
				end := bytes.Index(p[i+2:], markerEndBytes)
				if end < 0 {
					return i
				}
				i = i + 2 + end + len(markerEndBytes)
				continue
			case ']':
				// OSC sequence (may contain Devanagari URLs): jump to BEL or ST.
				j := i + 2
				found := false
				for j < n {
					if p[j] == '\a' {
						i = j + 1
						found = true
						break
					}
					if p[j] == 0x1b {
						if j+1 >= n {
							return i
						}
						if p[j+1] == '\\' {
							i = j + 2
							found = true
							break
						}
					}
					j++
				}
				if !found {
					return i
				}
				continue
			default:
				i += 2
				continue
			}
		}
		// Non-ASCII UTF-8 byte.
		if c == 0xE0 {
			if i+1 >= n || p[i+1] == 0xA4 || p[i+1] == 0xA5 {
				return i
			}
		} else if c == 0xE2 {
			if i+2 >= n || (p[i+1] == 0x80 && (p[i+2] == 0x8C || p[i+2] == 0x8D)) {
				return i
			}
		}
		if n-i < 4 && !utf8.FullRune(p[i:]) {
			return i
		}
		// Advance past this UTF-8 rune.
		switch {
		case c < 0xC0:
			i++
		case c < 0xE0:
			i += 2
		case c < 0xF0:
			i += 3
		default:
			i += 4
		}
		if i > n {
			return n
		}
	}
	return n
}

func scanPlainString(s string) int {
	n := len(s)
	for i := 0; i < n; {
		c := s[i]
		if c < 0x80 {
			if c != 0x1b {
				i++
				continue
			}
			if i+1 >= n {
				return i
			}
			switch s[i+1] {
			case '[':
				j := i + 2
				for j < n && s[j] >= 0x20 && s[j] < 0x40 {
					j++
				}
				if j >= n {
					return i
				}
				i = j + 1
				continue
			case '_':
				if i+2 >= n {
					return i
				}
				if s[i+2] == 'p' {
					return i
				}
				end := strings.Index(s[i+2:], markerEnd)
				if end < 0 {
					return i
				}
				i = i + 2 + end + len(markerEnd)
				continue
			case ']':
				end := strings.IndexAny(s[i+2:], "\a\x1b")
				if end < 0 {
					return i
				}
				j := i + 2 + end
				if s[j] == '\a' {
					i = j + 1
					continue
				}
				if j+1 >= n {
					return i
				}
				if s[j+1] == '\\' {
					i = j + 2
					continue
				}
				return i
			default:
				i += 2
				continue
			}
		}
		if c == 0xE0 {
			if i+1 >= n || s[i+1] == 0xA4 || s[i+1] == 0xA5 {
				return i
			}
		} else if c == 0xE2 {
			if i+2 >= n || (s[i+1] == 0x80 && (s[i+2] == 0x8C || s[i+2] == 0x8D)) {
				return i
			}
		}
		if n-i < 4 && !utf8.FullRuneInString(s[i:]) {
			return i
		}
		switch {
		case c < 0xC0:
			i++
		case c < 0xE0:
			i += 2
		case c < 0xF0:
			i += 3
		default:
			i += 4
		}
		if i > n {
			return n
		}
	}
	return n
}

func (w *Writer) Flush() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, err := io.WriteString(w.dst, w.pending)
	w.pending = ""
	return err
}

// translateNext writes the terminal form of the first unit of s and returns
// how many bytes it consumed. Zero means s may be the start of a longer unit,
// so nothing can be emitted until more input arrives.
func translateNext(out *strings.Builder, s string) int {
	if strings.HasPrefix(s, headingMarker) {
		_, width, n, plain := decodeHeading(s)
		if n > 0 {
			fmt.Fprintf(out, "\x1b[1A\x1b]66;s=2:n=3:d=4:v=2:w=%d;%s\a\x1b[1B", width/2, plain)
		}
		if n == 0 {
			return skipBrokenHeading(s, headingMarker)
		}
		return n
	}
	if strings.HasPrefix(s, headingNativeMarker) {
		_, _, n, plain := decodeNativeHeading(s)
		if n > 0 {
			// Large headings are laid out on a two-row band with the cursor on
			// its lower row. Paint native-size emoji on the upper row so their
			// cap height aligns with the surrounding enlarged text.
			fmt.Fprintf(out, "\x1b[1A%s\x1b[1B", plain)
		}
		if n == 0 {
			return skipBrokenHeading(s, headingNativeMarker)
		}
		return n
	}
	end := runEnd(s)
	if end > 0 && shapingIncomplete(s[end:]) {
		return 0
	}
	if !utf8.FullRuneInString(s) {
		return 0
	}
	seq, width, n, plain := Decode(s)
	if n == 0 {
		return 0
	}
	if end > 0 && strings.Contains(seq, marker) {
		fmt.Fprintf(out, "\x1b]66;w=%d;%s\a", width, plain)
		return n
	}
	// A split ANSI sequence must be completed before it is examined again.
	if _, _, _, state := ansi.DecodeSequence(s, 0, nil); state != ansi.NormalState {
		return 0
	}
	if !strings.HasPrefix(seq, redrawMarker) {
		out.WriteString(seq)
	}
	return n
}

// skipBrokenHeading is how much of s, a heading marker that did not decode,
// to drop: none while the rest of it may still arrive, else the marker
// itself. Its padding is then written as the blanks it is. Waiting on a
// marker that can never decode would hold back every later frame, and the
// terminal would show none of them.
func skipBrokenHeading(s, marker string) int {
	stop := strings.Index(s, markerEnd)
	if stop < 0 {
		if len(s) < 512 {
			return 0
		}
		return len(marker)
	}
	n := stop + len(markerEnd)
	fields := strings.Split(s[len(marker):stop], ";")
	if len(fields) == 2 {
		if w, err := strconv.Atoi(fields[0]); err == nil && w > 0 && w <= 14 {
			rest := s[n:]
			for k := 0; k < w && strings.HasPrefix(rest, "\u00a0"); k++ {
				rest = rest[len("\u00a0"):]
			}
			// The padding, or a redraw tag between its blanks, has not all
			// arrived; the writer strips a tag once it is whole.
			if strings.HasPrefix("\u00a0", rest) || strings.HasPrefix(redrawMarker, rest) ||
				strings.HasPrefix(rest, redrawMarker) && !strings.Contains(rest, markerEnd) {
				return 0
			}
		}
	}
	return n
}

// shapingIncomplete reports whether rest, the input after a Devanagari run,
// could still grow into that run's shaping marker and padding: the run may
// continue, the marker may be cut short, or its padding may not have arrived.
func shapingIncomplete(rest string) bool {
	if !utf8.FullRuneInString(rest) || strings.HasPrefix(marker, rest) {
		return true
	}
	if !strings.HasPrefix(rest, marker) {
		return false
	}
	stop := strings.Index(rest, markerEnd)
	if stop < 0 {
		return true
	}
	fields := strings.Split(rest[len(marker):stop], ";")
	if len(fields) != 2 {
		return false
	}
	pad, err := strconv.Atoi(fields[1])
	return err == nil && pad >= 0 && pad <= 7 && len(rest) < stop+len(markerEnd)+pad*len("\u00a0")
}

func isPlainASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] >= 0x7f {
			return false
		}
	}
	return true
}

func Width(s string) int {
	if isPlainASCII(s) {
		return len(s)
	}
	x := 0
	for len(s) > 0 {
		_, w, n, _ := Decode(s)
		if n == 0 {
			break
		}
		x += w
		s = s[n:]
	}
	return x
}

// Wrap keeps shaped groups atomic when a long word needs a hard line break.
// The usual word wrapper chooses spaces first; only its oversized lines need
// this cell-aware pass instead of splitting Devanagari graphemes and padding.
func Wrap(s string, width int) string {
	width = max(1, width)
	s = Prepare(s)
	if len(s) <= width && isPlainASCII(s) {
		return s
	}
	s = ansi.Wordwrap(s, width, "")
	if !strings.Contains(s, marker) && !HasLarge(s) {
		return ansi.Hardwrap(s, width, true)
	}
	var b strings.Builder
	x := 0
	for len(s) > 0 {
		seq, w, n, _ := Decode(s)
		if n == 0 {
			break
		}
		s = s[n:]
		if seq == "\n" {
			b.WriteString(seq)
			x = 0
			continue
		}
		if w > 0 && x > 0 && x+w > width {
			b.WriteByte('\n')
			x = 0
		}
		if x == 0 && seq == " " {
			continue
		}
		b.WriteString(seq)
		x += w
	}
	return b.String()
}

// Truncate keeps a shaping group whole even at the right edge of a pane.
func Truncate(s string, width int, tail string) string {
	if isPlainASCII(s) {
		if len(s) <= width {
			return s
		}
		tw := Width(tail)
		if tw > width {
			return s[:max(0, width)]
		}
		return s[:max(0, width-tw)] + tail
	}
	if Width(s) <= width {
		return s
	}
	limit := max(0, width-Width(tail))
	var b strings.Builder
	x := 0
	cut := false
	for len(s) > 0 {
		seq, w, n, _ := Decode(s)
		if n == 0 {
			break
		}
		s = s[n:]
		if w == 0 {
			b.WriteString(seq)
			continue
		}
		if !cut && x+w <= limit {
			b.WriteString(seq)
			x += w
			continue
		}
		if !cut && Width(tail) <= width {
			b.WriteString(tail)
		}
		cut = true
	}
	return b.String()
}

// kittyCells is how many cells Kitty gives a Devanagari run without OSC 66:
// one per letter, none for vowel signs, viramas and joiners.
func kittyCells(run string) int {
	n := 0
	for _, r := range run {
		if !unicode.Is(unicode.M, r) && r != '\u200c' && r != '\u200d' {
			n++
		}
	}
	return n
}

// spacingCells counts the letters and the vowel signs that take space of
// their own. Shaped groups get at least this many cells.
func spacingCells(run string) int {
	n := 0
	for _, r := range run {
		if !unicode.In(r, unicode.Mn, unicode.Me) && r != '\u200c' && r != '\u200d' {
			n++
		}
	}
	return n
}
