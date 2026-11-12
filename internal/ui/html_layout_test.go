package ui

import (
	"fmt"
	"math/rand"
	"regexp"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
	"poste/internal/htmlmail"
)

func useColorProfile(t *testing.T, profile termenv.Profile) {
	t.Helper()
	previous := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(profile)
	t.Cleanup(func() { lipgloss.SetColorProfile(previous) })
}

// The reader lays its text out with short references in place of link
// destinations. What reaches the terminal must carry the destinations
// themselves, and never a reference.
func TestFrameCarriesRealLinkDestinations(t *testing.T) {
	useColorProfile(t, termenv.TrueColor)
	m := fixture(t)
	tracking := "https://clicks.example.com/c/" + strings.Repeat("opaque", 300) + "?token=1"
	m.letter.HTML = `<p><a href="` + tracking + `">Continue</a> or <a href="mailto:mira@example.com">write</a></p>`
	m.updateBody()
	frame := m.View()
	for _, destination := range []string{tracking, "mailto:mira@example.com"} {
		if !strings.Contains(frame, "\x1b]8;;"+destination+"\x1b\\") {
			t.Fatalf("the frame lost the destination of a link: %.60s", destination)
		}
	}
	if strings.Contains(frame, "poste-link:") {
		t.Fatal("a link reference reached the terminal")
	}
	// The next message's frame must not carry the last one's links.
	m.letter.HTML = `<p><a href="https://example.com/next">Next</a></p>`
	m.updateBody()
	frame = m.View()
	if !strings.Contains(frame, "\x1b]8;;https://example.com/next\x1b\\") || strings.Contains(frame, "opaque") || strings.Contains(frame, "poste-link:") {
		t.Fatal("the next message did not get its own link destinations")
	}
}

// A link's label can run over several rows, and past the bottom of the
// reader. Laying it out row by row closes the link at each line's end and
// opens it again on the next, so a frame holds a reference once per row, in
// whichever form the layout wrote it, and maybe with no end in sight.
func TestFrameCarriesDestinationsOfLinksSpanningRows(t *testing.T) {
	useColorProfile(t, termenv.TrueColor)
	const destination = "https://example.com/a-long-read"
	hyperlinks := regexp.MustCompile("\x1b\\]8;[^;]*;([^\x07\x1b]*)(?:\x07|\x1b\\\\)")
	for name, words := range map[string]int{"three rows": 40, "past the bottom of the reader": 4000} {
		t.Run(name, func(t *testing.T) {
			m := fixture(t)
			var label strings.Builder
			for n := range words {
				fmt.Fprintf(&label, "word%04d ", n)
			}
			m.letter.HTML = `<p>Before</p><p><a href="` + destination + `">` + label.String() + `</a></p><p>After</p>`
			m.updateBody()
			frame := m.View()
			if strings.Contains(frame, "poste-link:") {
				t.Fatal("a link reference reached the terminal")
			}
			opened := 0
			for _, link := range hyperlinks.FindAllStringSubmatch(frame, -1) {
				if link[1] != "" && link[1] != destination {
					t.Fatalf("a row of the link goes to %q", link[1])
				}
				if link[1] != "" {
					opened++
				}
			}
			shown := strings.Split(ansi.Strip(m.viewport.View()), "\n")
			linked := 0
			visible := ansi.Strip(frame)
			for _, row := range shown {
				if !strings.Contains(visible, strings.TrimRight(row, " ")) {
					t.Fatalf("the frame lost the reader's row %q", row)
				}
				if strings.Contains(row, "word") {
					linked++
				}
			}
			if linked < 3 || opened < linked {
				t.Fatalf("%d rows of the label are shown and %d of them are links", linked, opened)
			}
			if rows := strings.Count(frame, "\n") + 1; rows != m.height {
				t.Fatalf("the frame is %d rows, the terminal %d", rows, m.height)
			}
		})
	}
}

// Text left on screen from one message must never open another's links, and
// a message cannot name a link by reference itself.
func TestLinkReferencesBelongToOneDocument(t *testing.T) {
	first := renderStyledHTML(`<p><a href="https://example.com/first">First</a></p>`, 60, false, false)
	second := renderStyledHTML(`<p><a href="https://example.com/second">Second</a></p>`, 60, false, false)
	if got := first.destinations.expand(first.text); !strings.Contains(got, "\x1b]8;;https://example.com/first\x1b\\") {
		t.Fatalf("a document lost its own destination: %q", got)
	}
	stale := second.destinations.expand(first.text)
	if strings.Contains(stale, "example.com/second") || strings.Contains(stale, "poste-link:") || !strings.Contains(ansi.Strip(stale), "First") {
		t.Fatalf("another document's text resolved against this one: %q", stale)
	}
	if got := second.destinations.target(linkAt(first.text, screenPoint{1, 0})); got != "" {
		t.Fatalf("a click on stale text would open %q", got)
	}
	if got := second.destinations.target("https://example.com/plain"); got != "https://example.com/plain" {
		t.Fatalf("a plain-text mail's destination became %q", got)
	}
	// The scheme check keeps a mail from writing a reference of its own: the
	// label and the link list carry the real link, and nothing else is one.
	for n := range 4 {
		forged := fmt.Sprintf(`<p><a href="https://example.com/real">Real</a> <a href="poste-link:%d.0">Forged</a></p>`, styledDocuments.Load()+uint64(n))
		text, links := styledHTMLWithLinks(forged, 60, false)
		opened := strings.Count(text, "\x1b]8;;") - strings.Count(text, "\x1b]8;;\x1b\\")
		if opened != 2 || strings.Count(text, "\x1b]8;;https://example.com/real\x1b\\") != 2 || len(links) != 1 || strings.Contains(text, "poste-link:") {
			t.Fatalf("a forged reference became a link: %q", text)
		}
	}
}

// mailPieces builds HTML the way mail nests it: tables in tables in cells,
// with text, links and images at the bottom.
type mailPieces struct{ rng *rand.Rand }

func (p mailPieces) pick(options ...string) string { return options[p.rng.Intn(len(options))] }

func (p mailPieces) words() string {
	var b strings.Builder
	for range 1 + p.rng.Intn(14) {
		switch p.rng.Intn(16) {
		case 0:
			b.WriteString(strings.Repeat("unbroken", 2+p.rng.Intn(18)))
		case 1:
			b.WriteString("東京都からのお知らせです")
		case 2:
			b.WriteString("कृपया अपना अनुभव साझा करें")
		case 3:
			b.WriteString("done 👍🏽 ✓")
		case 4:
			b.WriteString("&nbsp;&nbsp;&nbsp;")
		case 5:
			b.WriteString("mira@example.com")
		case 6:
			b.WriteString("<br>")
		default:
			b.WriteString(p.pick("the", "weekly", "report", "is", "ready", "a", "I", "invoice", "total:", "$1,204.00", "—", "re-ordered"))
		}
		b.WriteString(p.pick(" ", " ", " ", "  ", "\n", ""))
	}
	return b.String()
}

func (p mailPieces) inline(depth int) string {
	if depth <= 0 {
		return p.words()
	}
	inner := p.inline(depth - 1)
	switch p.rng.Intn(12) {
	case 0:
		return "<b>" + inner + "</b> " + p.words()
	case 1:
		return p.words() + "<em>" + inner + "</em>"
	case 2:
		return "<u>" + inner + "</u>"
	case 3:
		return "<s>" + inner + "</s> " + p.words()
	case 4:
		return `<span style="color:#888;font-weight:` + p.pick("bold", "700", "400") + `">` + inner + "</span>"
	case 5:
		return `<a href="https://example.com/` + strings.Repeat("t", p.rng.Intn(400)) + fmt.Sprint(p.rng.Intn(6)) + `">` + inner + "</a>"
	case 6:
		return `<a href="mailto:mira@example.com">` + p.pick("", "mira@example.com", "write to us") + "</a> " + inner
	case 7:
		return `<img src="https://cdn.example.com/` + fmt.Sprint(p.rng.Intn(4)) + `.png" alt="` + p.pick("", "Logo", "A much longer description of a picture") + `">` + inner
	case 8:
		return `<span style="display:none">preheader ` + inner + "</span>" + p.words()
	default:
		return inner
	}
}

func (p mailPieces) block(depth int) string {
	if depth <= 0 {
		return "<p>" + p.inline(2) + "</p>"
	}
	var inner strings.Builder
	for range 1 + p.rng.Intn(3) {
		inner.WriteString(p.block(depth - 1 - p.rng.Intn(2)))
	}
	switch p.rng.Intn(16) {
	case 0:
		return "<h" + p.pick("1", "2", "3") + ">" + p.inline(1) + "</h1>" + inner.String()
	case 1:
		return "<ul><li>" + p.inline(1) + "</li><li>" + inner.String() + "</li></ul>"
	case 2:
		return `<ol start="` + p.pick("1", "9", "98") + `"><li>` + inner.String() + "</li><li>" + p.inline(2) + "</li></ol>"
	case 3:
		return "<blockquote>" + inner.String() + "</blockquote>"
	case 4:
		return `<div class="gmail_quote">` + inner.String() + "</div>"
	case 5:
		return "<pre>  " + p.words() + "\n\tindented " + strings.Repeat("x", p.rng.Intn(120)) + "</pre>"
	case 6:
		return "<table><tr><th>Item</th><th>" + p.inline(1) + "</th><th>Total</th></tr><tr><td>" + p.inline(2) + "</td><td>" + p.words() + "</td><td>$12</td></tr></table>"
	case 7, 8, 9:
		return `<table role="presentation" width="100%"><tr><td>` + inner.String() + `</td><td width="40">` + p.block(depth-1) + "</td></tr></table>"
	case 10:
		return "<center>" + p.inline(2) + "</center><hr>" + inner.String()
	case 11:
		return p.inline(2) + inner.String() + p.inline(1)
	default:
		return `<div style="padding:8px">` + inner.String() + "</div>"
	}
}

// A block is wrapped once, by the block that knows its width, and the blocks
// around it take its lines as they are. That must lay a mail out exactly as
// wrapping again at every level does, which is how it used to be done.
func TestBlocksWrappedOnceLayOutLikeBlocksWrappedAtEveryLevel(t *testing.T) {
	useColorProfile(t, termenv.TrueColor)
	render := func(raw string, width int, folded, private, rewrap bool) (string, []string, int) {
		root, err := htmlmail.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		r := htmlTextRenderer{folded: folded, hideEmails: private, paints: themeStyles().paints(), rewrap: rewrap}
		doc := r.document(root, width)
		return doc.destinations.expand(doc.text), doc.links, len(doc.images)
	}
	pieces := mailPieces{rand.New(rand.NewSource(20240611))}
	for n := range 40 {
		raw := pieces.block(1 + n%5)
		// The narrow widths are where a list or a quote runs out of room.
		for _, width := range []int{1, 2, 3, 4, 6, 9, 34, 80, 121} {
			for mode := range 4 {
				folded, private := mode&1 == 1, mode&2 == 2
				text, links, images := render(raw, width, folded, private, false)
				wantText, wantLinks, wantImages := render(raw, width, folded, private, true)
				if text != wantText || strings.Join(links, "\n") != strings.Join(wantLinks, "\n") || images != wantImages {
					at := 0
					for at < len(text) && at < len(wantText) && text[at] == wantText[at] {
						at++
					}
					from, upTo := max(0, at-120), func(s string) int { return min(len(s), at+120) }
					t.Fatalf("mail %d at width %d (folded=%v private=%v) is laid out differently when wrapped once, from byte %d:\n%q\nwrapped at every level:\n%q\nfrom:\n%s", n, width, folded, private, at, text[from:upTo(text)], wantText[from:upTo(wantText)], raw)
				}
			}
		}
	}
}

// blankLine answers from the first visible character instead of stripping the
// whole line; both must agree on every line.
func TestBlankLineAgreesWithTheStrippedLine(t *testing.T) {
	parts := []string{" ", "  ", "\t", "\u00a0", "\u2003", "\u200b", "\x1b[0m", "\x1b[1;38;2;1;2;3m", "\x1b[m", "\x1b[", "\x1b[38;5", "\x1b", "\x1b]8;;https://example.com/a\x1b\\", "\x1b]8;;\x1b\\", "\x1b]8;;\a", "\x1b]8;;open", "\x1b]8;;x\x1bq", "a", "│", "é", "東", "👍", "\u0301", "\r", "\x7f", "\u0085", "\u009b1m", "\xff", "\x1b_Gi=1\x1b\\", "\x1bP1$r\x1b\\", "\x1b(B"}
	rng := rand.New(rand.NewSource(7))
	check := func(line string) {
		t.Helper()
		if got, want := blankLine(line), strings.TrimSpace(ansi.Strip(line)) == ""; got != want {
			t.Fatalf("blankLine(%q) = %v, the stripped line says %v", line, got, want)
		}
	}
	check("")
	for _, part := range parts {
		check(part)
	}
	for range 20000 {
		var line strings.Builder
		for range 1 + rng.Intn(6) {
			// Mostly invisible parts, or nearly every line would be settled at once.
			if rng.Intn(4) == 0 {
				line.WriteString(parts[rng.Intn(len(parts))])
			} else {
				line.WriteString(parts[rng.Intn(16)])
			}
		}
		check(line.String())
	}
}

// The reader paints a mail's many short pieces of text with a style's two
// sequences instead of asking Lip Gloss each time. Both must give the same
// bytes in every colour profile.
func TestPaintMatchesItsStyle(t *testing.T) {
	texts := []string{"", " ", "word", "two words", " padded ", "東京都", "done 👍🏽", "a\u0301", "\u00a0", "\x1b[1mnested\x1b[0m after", "\x1b]8;;https://example.com\x1b\\link\x1b]8;;\x1b\\", "tab\there", "two\nlines of different length", "carriage\r\nreturn", strings.Repeat("long ", 80)}
	for _, profile := range []termenv.Profile{termenv.Ascii, termenv.ANSI, termenv.ANSI256, termenv.TrueColor} {
		useColorProfile(t, profile)
		paints := themeStyles().paints()
		for name, p := range map[string]paint{"strong": paints.strong, "italic": paints.italic, "normal": paints.normal, "quiet": paints.quiet, "accent": paints.accent, "heading": paints.heading, "link": paints.link} {
			for _, text := range texts {
				if got, want := p.render(text), p.style.Render(text); got != want {
					t.Fatalf("%s in profile %v paints %q as %q, its style as %q", name, profile, text, got, want)
				}
			}
		}
	}
}
