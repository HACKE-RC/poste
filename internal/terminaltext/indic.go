// Package terminaltext keeps Devanagari shaping groups intact through terminal
// layout. Layout sees their reserved cells; the output writer emits Kitty OSC 66.
package terminaltext

import (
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

const marker = "\x1b]777;poste-indic;"

var enabled atomic.Bool

func Enable(value bool) { enabled.Store(value) }
func Enabled() bool     { return enabled.Load() }
func indic(r rune) bool { return unicode.In(r, unicode.Devanagari) || r == '\u200c' || r == '\u200d' }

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

// Prepare reserves one extra cell per shaped group. The private OSC marker is
// zero-width to layout libraries; NBSP keeps the reserved cell with its word.
// Repeated wrapping is safe: already-prepared groups are left unchanged.
func Prepare(s string) string {
	if !Enabled() {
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
				w := min(7, max(1, ansi.StringWidthWc(group)+1))
				w = max(w, ansi.StringWidth(group))
				if w > 7 {
					b.WriteString(group)
					continue
				}
				pad := w - ansi.StringWidth(group)
				b.WriteString(group)
				fmt.Fprintf(&b, "%s%d;%d\a", marker, w, pad)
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
		if current != "" && (ansi.StringWidthWc(candidate) > 6 || ansi.StringWidth(candidate) > 7) {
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
	end := runEnd(s)
	if end > 0 && strings.HasPrefix(s[end:], marker) {
		rest := s[end+len(marker):]
		if stop := strings.IndexByte(rest, '\a'); stop >= 0 {
			fields := strings.Split(rest[:stop], ";")
			if len(fields) == 2 {
				w, e1 := strconv.Atoi(fields[0])
				pad, e2 := strconv.Atoi(fields[1])
				if e1 == nil && e2 == nil && w >= 1 && w <= 7 && pad >= 0 && pad <= 7 {
					n = end + len(marker) + stop + 1
					padding := strings.Repeat("\u00a0", pad)
					if strings.HasPrefix(s[n:], padding) {
						n += len(padding)
						return s[:n], w, n, s[:end]
					}
				}
			}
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
	w.pending += string(p)
	var out strings.Builder
	for len(w.pending) > 0 {
		s := w.pending
		if strings.HasPrefix(s, headingMarker) {
			_, width, n, plain := decodeHeading(s)
			if n == 0 {
				break
			}
			fmt.Fprintf(&out, "\x1b[1A\x1b]66;s=2:n=3:d=4:v=2:w=%d;%s\a\x1b[1B", width/2, plain)
			w.pending = s[n:]
			continue
		}
		if strings.HasPrefix(s, headingNativeMarker) {
			_, _, n, plain := decodeNativeHeading(s)
			if n == 0 {
				break
			}
			// Large headings are laid out on a two-row band with the cursor on
			// its lower row. Paint native-size emoji on the upper row so their
			// cap height aligns with the surrounding enlarged text.
			fmt.Fprintf(&out, "\x1b[1A%s\x1b[1B", plain)
			w.pending = s[n:]
			continue
		}
		end := runEnd(s)
		if end == len(s) && end > 0 {
			break
		}
		if end > 0 {
			rest := s[end:]
			if !utf8.FullRuneInString(rest) {
				break
			}
			if strings.HasPrefix(marker, rest) || (strings.HasPrefix(rest, marker) && !strings.Contains(rest, "\a")) {
				break
			}
			if strings.HasPrefix(rest, marker) {
				stop := strings.IndexByte(rest, '\a')
				if stop >= 0 {
					fields := strings.Split(rest[len(marker):stop], ";")
					if len(fields) == 2 {
						pad, err := strconv.Atoi(fields[1])
						if err == nil && pad >= 0 && pad <= 7 && len(rest) < stop+1+pad*len("\u00a0") {
							break
						}
					}
				}
			}
		}
		if !utf8.FullRuneInString(s) {
			break
		}
		seq, width, n, plain := Decode(s)
		if n == 0 {
			break
		}
		if end > 0 && strings.Contains(seq, marker) {
			fmt.Fprintf(&out, "\x1b]66;w=%d;%s\a", width, plain)
		} else {
			// A split ANSI sequence must be completed before it is examined again.
			_, _, _, state := ansi.DecodeSequence(s, 0, nil)
			if state != ansi.NormalState {
				break
			}
			if !strings.HasPrefix(seq, "\x1b]777;poste-redraw;") {
				out.WriteString(seq)
			}
		}
		w.pending = s[n:]
	}
	if _, err := io.WriteString(w.dst, out.String()); err != nil {
		return 0, err
	}
	return len(p), nil
}
func (w *Writer) Flush() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, err := io.WriteString(w.dst, w.pending)
	w.pending = ""
	return err
}

func Width(s string) int {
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
