package ui

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"math/rand"
	"os/exec"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/hacke-rc/poste/internal/htmlmail"
	"github.com/hacke-rc/poste/internal/mailbox"
)

// Text after a bold or italic span is the theme's text colour again, not the
// terminal's default foreground. Lip Gloss v2 closes a style with ESC[m.
func TestStyledHTMLRestoresTextColourAfterNestedStyle(t *testing.T) {
	text := styledHTML(`<p>Hello <b>important</b> and more</p>`, 80, false)
	_, after, _ := strings.Cut(text, "important")
	before, _, found := strings.Cut(after, " and more")
	if !found || !strings.Contains(before, themeStyles().paints().normal.open) {
		t.Fatalf("text after a bold span lost its colour: %q", text)
	}
}

func TestStyledHTMLStructureAndSanitization(t *testing.T) {
	raw := `<h1>A proper heading</h1><p>Hello <b>important</b> and <em>emphasis</em>.</p><ol><li>First item</li><li>Second item</li></ol><table><tr><th>Item</th><th>Total</th></tr><tr><td>Coffee</td><td>$12</td></tr></table><p><a href="https://example.com/notes">Read notes</a></p><pre>  code
    indentation</pre><p hidden>preheader</p><script>secret</script><blockquote>old reply</blockquote>`
	for _, width := range []int{22, 40, 80} {
		text := styledHTML(raw, width, true)
		plain := ansi.Strip(text)
		for _, want := range []string{"A proper heading", "important", "1. First item", "2. Second item", "Coffee", "$12", "Read notes [1]", "example.com/notes", "    indentation", "Quoted history"} {
			if !strings.Contains(plain, want) {
				t.Fatalf("missing %q at width %d: %s", want, width, plain)
			}
		}
		for _, bad := range []string{"preheader", "secret", "old reply", "<h1>"} {
			if strings.Contains(plain, bad) {
				t.Fatalf("unwanted %s", bad)
			}
		}
		if text == plain {
			t.Fatal("no terminal styling")
		}
		for _, line := range strings.Split(text, "\n") {
			if ansi.StringWidth(line) > width {
				t.Fatalf("HTML exceeds width %d: %q", width, line)
			}
		}
	}
	tracking := "https://clicks.example.com/ss/c/" + strings.Repeat("opaque", 90) + "?token=secret"
	preview := styledHTML(`<a href="`+tracking+`">Continue</a>`, 40, false)
	if strings.Contains(ansi.Strip(preview), "opaque") || !strings.Contains(preview, "\x1b]8;;"+tracking+"\x1b\\") {
		t.Fatal("tracking URL cluttered text or lost its hyperlink destination")
	}
	text := styledHTML("<p>\x1b]52;c;secret\aHello</p><a href='javascript:bad()'>bad link</a>", 40, false)
	if strings.Contains(text, "52;c") || strings.Contains(text, "javascript:") {
		t.Fatal("terminal control or unsafe link survived")
	}
}

func TestHTMLLinkMarkersMatchAltShortcuts(t *testing.T) {
	var raw strings.Builder
	for i := 0; i < 12; i++ {
		raw.WriteString(`<a href="https://example.com/` + string(rune('a'+i)) + `">link</a> `)
	}
	text, links := styledHTMLWithLinks(raw.String(), 100, false)
	plain := ansi.Strip(text)
	for _, marker := range []string{"[1]", "[9]", "[0]", "[a]", "[b]"} {
		if !strings.Contains(plain, marker) {
			t.Fatalf("missing shortcut marker %s: %s", marker, plain)
		}
	}
	if strings.Contains(plain, "[10]") || len(links) != 12 || !strings.Contains(plain, "Alt+key opens") {
		t.Fatalf("link legend or destinations are wrong: links=%d text=%s", len(links), plain)
	}

	cases := []struct {
		index int
		key   rune
		label string
	}{
		{0, '1', "1"}, {8, '9', "9"}, {9, '0', "0"}, {10, 'a', "a"}, {35, 'z', "z"},
	}
	for _, tc := range cases {
		if got := readerLinkKey(tc.index); got != tc.label {
			t.Fatalf("shortcut %d = %q want %q", tc.index, got, tc.label)
		}
		got, ok := readerLinkIndex(tea.KeyPressMsg{Code: tc.key, Mod: tea.ModAlt})
		if !ok || got != tc.index {
			t.Fatalf("Alt+%c = %d,%v want %d,true", tc.key, got, ok, tc.index)
		}
	}
	if _, ok := readerLinkIndex(textKey(string('1'))); ok {
		t.Fatal("plain number unexpectedly opened a link")
	}
	if _, ok := readerLinkIndex(tea.KeyPressMsg{Code: 'R', Mod: tea.ModAlt}); ok {
		t.Fatal("Alt+Shift+R must remain available for reply all")
	}
}

func TestAltShortcutOpensRenderedEmailLink(t *testing.T) {
	m := fixture(t)
	m.letter.HTML = `<p><a href="https://example.com/first">First</a> <a href="https://example.com/second">Second</a></p>`
	m.updateBody()
	if len(m.readerLinks) != 2 {
		t.Fatalf("captured links = %v", m.readerLinks)
	}
	next, cmd := m.Update(tea.KeyPressMsg{Code: '2', Mod: tea.ModAlt})
	m = next.(Model)
	if cmd == nil || !strings.Contains(m.status, "Opening link [2]") {
		t.Fatalf("Alt+2 did not open the second link: cmd=%v status=%q", cmd != nil, m.status)
	}
	next, cmd = m.Update(tea.KeyPressMsg{Code: '9', Mod: tea.ModAlt})
	m = next.(Model)
	if cmd != nil || !strings.Contains(m.status, "No link [9]") {
		t.Fatalf("missing shortcut was not explained: cmd=%v status=%q", cmd != nil, m.status)
	}
}

func TestOriginalHTMLToggleAndStaleResults(t *testing.T) {
	t.Setenv("TERM", "xterm-kitty")
	t.Setenv("TMUX", "")
	t.Setenv("POSTE_NO_IMAGES", "")
	m := fixture(t)
	m.prefs.RenderImages = false
	m.letter.HTML = "<h1>Current message</h1>" + strings.Repeat("<p>Long message</p>", 60)
	m.updateBody()
	m.viewport.SetYOffset(14)
	m, cmd := key(m, "H")
	if cmd == nil || !m.html.original || !m.html.loading || !strings.Contains(m.viewport.View(), "Long message") {
		t.Fatal("styled text disappeared during rendering")
	}
	token := m.html.token
	n, _ := m.Update(htmlResult{token: token, content: "original pixels"})
	m = n.(Model)
	if !strings.Contains(m.viewport.View(), "original pixels") {
		t.Fatal("original view missing")
	}
	m, _ = key(m, "H")
	if m.html.original || m.viewport.YOffset() != 14 {
		t.Fatal("toggle lost styled reading position")
	}
	n, _ = m.Update(htmlResult{token: token, content: "stale"})
	if strings.Contains(n.(Model).viewport.View(), "stale") {
		t.Fatal("stale HTML replaced text")
	}
	m, _ = key(m, "H")
	token = m.html.token
	m, _ = key(m, "A")
	n, _ = m.Update(htmlResult{token: token, protocol: "stale graphics"})
	if n.(Model).imageProtocol == "stale graphics" {
		t.Fatal("HTML overwrote attachment preview")
	}
	m.resetAttachments()
	m.resetHTML()
}

func TestHTMLFallbackAndThreadTarget(t *testing.T) {
	t.Setenv("POSTE_NO_IMAGES", "1")
	m := fixture(t)
	m.prefs.RenderImages = false
	m.thread.open = true
	m.thread.letter = &mailbox.Letter{HTML: "<h1>The opened reply</h1>", HTMLKnown: true}
	m.updateBody()
	if !strings.Contains(m.viewport.View(), "The opened reply") || strings.Contains(m.viewport.View(), "weekend escape") {
		t.Fatal("styled reader targeted inbox instead of reply")
	}
	m, cmd := key(m, "H")
	if cmd != nil || m.html.original || !strings.Contains(m.status, "Kitty") {
		t.Fatal("non-Kitty did not keep styled fallback")
	}
	_, _ = m.Update(tea.WindowSizeMsg{Width: 65, Height: 30})
}

func TestStyledHTMLPreservesLinkAndImageEncounterOrder(t *testing.T) {
	raw := `<p><a href="https://example.com/first"><img src="https://cdn.example.com/one.png" alt="First image">First</a></p>
<pre><a href="https://example.com/pre">Verbatim</a><img src="https://cdn.example.com/pre.png"></pre>
<ol start="3"><li><a href="https://example.com/second">Second</a><img src="https://cdn.example.com/two.png"></li></ol>
<table><tr><th><a href="https://example.com/third">Third</a></th><th>Heading</th></tr>
<tr><td><img src="https://cdn.example.com/three.png" alt="Third image"></td><td><a href="https://example.com/fourth">Fourth</a></td></tr></table>
<div hidden><a href="https://example.com/hidden">Hidden</a><img src="https://cdn.example.com/hidden.png"></div>
<blockquote><a href="https://example.com/quoted">Quoted</a><img src="https://cdn.example.com/quoted.png"></blockquote>
<a href="https://example.com/first"><img src="https://cdn.example.com/one.png" alt="Duplicate image">Again</a>`
	doc := renderStyledHTML(raw, 100, true, false)
	wantLinks := []string{
		"https://example.com/first", "https://example.com/second",
		"https://example.com/third", "https://example.com/fourth",
	}
	if strings.Join(doc.links, "\n") != strings.Join(wantLinks, "\n") {
		t.Fatalf("link encounter order = %q, want %q", doc.links, wantLinks)
	}
	wantImages := []remoteImageRef{
		{URL: "https://cdn.example.com/one.png", Alt: "First image"},
		{URL: "https://cdn.example.com/two.png", Alt: "image from cdn.example.com"},
		{URL: "https://cdn.example.com/three.png", Alt: "Third image"},
	}
	if len(doc.images) != len(wantImages) {
		t.Fatalf("image references = %#v, want %#v", doc.images, wantImages)
	}
	for i, want := range wantImages {
		if doc.images[i] != want {
			t.Fatalf("image %d = %#v, want %#v", i, doc.images[i], want)
		}
	}
	if strings.Count(doc.text, remoteImageToken(0)) != 2 {
		t.Fatal("duplicate image did not reuse the first token")
	}
}

// The original design of a mail is placed without kitten, so that its tiles
// can be cut to the terminal's real cells. kitten is what Kitty's placeholders
// are known to work from: where it would choose the same box, what Poste
// writes must be what kitten writes, to the byte.
func TestPictureIsPlacedAsKittenPlacesIt(t *testing.T) {
	if _, err := exec.LookPath("kitten"); err != nil {
		t.Skip("kitten unavailable")
	}
	t.Setenv("TERM", "xterm-kitty")
	t.Setenv("TMUX", "")
	t.Setenv("POSTE_NO_IMAGES", "")
	rng := rand.New(rand.NewSource(3))
	// kitten is told a cell is ten pixels by twenty.
	picture := func(cols, rows int, noise bool) []byte {
		canvas := image.NewNRGBA(image.Rect(0, 0, cols*10, rows*20))
		if noise {
			rng.Read(canvas.Pix)
		}
		var encoded bytes.Buffer
		_ = png.Encode(&encoded, canvas)
		return encoded.Bytes()
	}
	ctx := context.Background()
	for _, box := range []struct {
		cols, rows int
		noise      bool
		id         uint32
	}{{4, 3, false, graphicsID}, {40, 200, false, graphicsID + 1}, {90, 290, false, 0x123456}, {120, 7, false, 4242}, {60, 30, true, graphicsID + 23}} {
		data := picture(box.cols, box.rows, box.noise)
		kitten := renderImagePartKitten(ctx, mailbox.Attachment{Data: data}, box.id, box.cols, box.rows, 10, 20)
		if kitten.err != nil {
			t.Fatal(kitten.err)
		}
		protocol, rows, err := placePicture(data, box.id, box.cols, box.rows)
		if err != nil {
			t.Fatal(err)
		}
		if protocol != kitten.protocol {
			t.Fatalf("%dx%d cells, %d bytes: Poste sends %d bytes beginning %.90q, kitten %d beginning %.90q", box.cols, box.rows, len(data), len(protocol), protocol, len(kitten.protocol), kitten.protocol)
		}
		if box.noise && strings.Count(protocol, "\x1b_G") < 2 {
			t.Fatalf("a picture of %d bytes went in one command: the long form is not compared", len(data))
		}
		if strings.Join(rows, "\n") != kitten.content {
			t.Fatalf("%dx%d cells: Poste's rows begin %.80q, kitten's %.80q", box.cols, box.rows, strings.Join(rows, "\n"), kitten.content)
		}
	}
	// kitten prints nothing for a picture taller than Kitty can place and
	// still reports success, which used to show as an empty pane.
	if whole := renderImagePart(ctx, mailbox.Attachment{Data: picture(40, 300, false)}, graphicsID, 40, 300); whole.err == nil {
		t.Fatalf("a picture of 300 rows that cannot be placed was reported as drawn: %d bytes", len(whole.content))
	}
}

// The tiles of a long mail must read as one picture: each row of cells names
// its tile, and the next tile follows the last row of the one before.
func TestTilesAreStackedAsOnePicture(t *testing.T) {
	tile := func(rows int) htmlmail.Tile {
		var encoded bytes.Buffer
		_ = png.Encode(&encoded, image.NewGray(image.Rect(0, 0, 400, rows*20)))
		return htmlmail.Tile{PNG: encoded.Bytes(), Rows: rows}
	}
	drawn := placeSnapshot(htmlmail.Snapshot{Columns: 40, Tiles: []htmlmail.Tile{tile(290), tile(10)}}, 7)
	if drawn.err != nil || drawn.token != 7 || !strings.HasPrefix(drawn.protocol, ClearImages()) {
		t.Fatalf("tiles were not drawn: token %d, %v", drawn.token, drawn.err)
	}
	rows := strings.Split(strings.TrimPrefix(drawn.content, "\n\n"), "\n")
	if len(rows) != 300 {
		t.Fatalf("tiles of 290 and 10 rows drew %d rows", len(rows))
	}
	for i, row := range rows {
		id := graphicsID
		if i >= 290 {
			id++
		}
		color := fmt.Sprintf("\x1b[38;2;%d;%d;%dm", (id>>16)&255, (id>>8)&255, id&255)
		if !strings.HasPrefix(row, color) || strings.Count(row, "\U0010eeee") != 40 || ansi.StringWidth(row) != 40 {
			t.Fatalf("row %d is not forty cells of tile %d: %q", i, id-graphicsID, row)
		}
	}
	for id := graphicsID; id < graphicsID+2; id++ {
		if !strings.Contains(drawn.protocol, fmt.Sprintf(",i=%d;", id)) {
			t.Fatalf("tile %d was never sent to the terminal", id-graphicsID)
		}
	}
	// More rows than Kitty has numbers for is an error, not an empty pane.
	if tall := placeSnapshot(htmlmail.Snapshot{Columns: 40, Tiles: []htmlmail.Tile{tile(297)}}, 7); tall.err == nil || tall.content != "" {
		t.Fatal("a tile of 297 rows was reported as drawn")
	}
}

// A quote inside a quote gets its own bar colour, so a reply chain reads as
// levels rather than one block.
func TestNestedQuotesGetTheirOwnBars(t *testing.T) {
	paints := themeStyles().paints()
	doc := renderStyledHTML("<p>new</p><blockquote>older<blockquote>oldest</blockquote></blockquote>", 60, false, false)
	var outer, inner string
	for _, line := range strings.Split(doc.text, "\n") {
		switch strings.TrimSpace(ansi.Strip(line)) {
		case "▎ older":
			outer = line
		case "▎ ▎ oldest":
			inner = line
		}
	}
	if !strings.HasPrefix(outer, paints.rail(0)) {
		t.Fatalf("outer quote bar = %q", outer)
	}
	if !strings.HasPrefix(inner, paints.rail(0)) || !strings.Contains(inner, paints.rail(1)) || paints.rail(0) == paints.rail(1) {
		t.Fatalf("nested quote bars = %q", inner)
	}
}

// Code and data tables wider than the reader keep their lines, even inside a
// quote, and the reader scrolls sideways to them; prose still wraps.
func TestWideCodeAndTablesKeepTheirLines(t *testing.T) {
	code := "for i := 0; i < len(items); i++ { total += items[i].price * items[i].quantity }"
	table := "<table><tr><th>Region</th><th>Q1</th><th>Q2</th><th>Q3</th><th>Q4</th><th>Total</th></tr>" +
		"<tr><td>North America</td><td>1,204</td><td>1,388</td><td>1,512</td><td>1,760</td><td>5,864</td></tr></table>"
	html := "<p>" + strings.Repeat("word ", 30) + "</p><blockquote><pre>" + code + "</pre></blockquote>" + table
	lines := strings.Split(ansi.Strip(renderStyledHTML(html, 40, false, false).text), "\n")
	var quotedCode, row bool
	for _, line := range lines {
		quotedCode = quotedCode || line == "▎ "+code
		row = row || strings.HasPrefix(line, "North America │ 1,204") && strings.Contains(line, "5,864")
		if !strings.Contains(line, "│") && !strings.Contains(line, "i++") && !strings.HasPrefix(line, "──") && ansi.StringWidth(line) > 40 {
			t.Fatalf("prose was not wrapped: %q", line)
		}
	}
	if !quotedCode || !row {
		t.Fatalf("wide lines were wrapped (code %v, table row %v):\n%s", quotedCode, row, strings.Join(lines, "\n"))
	}

	m := fixture(t)
	m.width, m.height = 100, 30
	l := *m.letter
	l.HTML, l.HTMLKnown = "<pre>"+code+" // END</pre>", true
	m.letter, m.focus = &l, paneReader
	m.updateBody()
	if !m.readerWide || strings.Contains(ansi.Strip(m.frame()), "// END") {
		t.Fatal("the end of a wide line showed before scrolling")
	}
	m, _ = key(m, ">")
	m, _ = key(m, ">")
	if !strings.Contains(ansi.Strip(m.frame()), "// END") {
		t.Fatal("> did not scroll to the end of the wide line")
	}
	m, _ = key(m, "<")
	m, _ = key(m, "<")
	if m.viewport.XOffset() != 0 {
		t.Fatalf("< left the reader at column %d", m.viewport.XOffset())
	}
}
