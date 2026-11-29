package ui

import (
	"fmt"
	"image/color"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"unicode"
	"unicode/utf8"

	"github.com/hacke-rc/poste/internal/htmlmail"
	"github.com/hacke-rc/poste/internal/mailbox"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/net/html"
)

type htmlTextRenderer struct {
	links             []string
	images            []remoteImageRef
	folded, hasQuotes bool
	hideEmails        bool
	nodes             int
	quotes            int // blockquotes around the node being drawn
	destinations      linkDestinations
	paints            *htmlPaints
	rewrap            bool // wrap at every level, as if nothing were known to fit
	// noIcons draws small images as blocks too, which vanish unloaded,
	// instead of holding cells for them in their line.
	noIcons bool
	wide    []string // blocks kept at their own width; see keepWide
}

// Code and data tables lose their layout when wrapped, so a block wider than
// the reader stands in the text as a mark on a line of its own, which no
// wrapping breaks, and is put back unwrapped at the end. The reader scrolls
// sideways to show it.
const wideMarkOpen, wideMarkClose = "\uE000", "\uE001"

// keepWide reports a mark for text, or false when the reader is too narrow
// for the mark itself to survive wrapping.
func (r *htmlTextRenderer) keepWide(text string, width int) (string, bool) {
	if width < 8 {
		return "", false
	}
	if r.hideEmails {
		text = maskEmailAddresses(text)
	}
	r.wide = append(r.wide, text)
	return "\n\n" + wideMarkOpen + strconv.Itoa(len(r.wide)-1) + wideMarkClose + "\n\n", true
}

// restoreWide puts each kept block back where its mark is, behind whatever
// went before the mark on its line, such as a quote's bar.
func (r *htmlTextRenderer) restoreWide(text string) string {
	if len(r.wide) == 0 {
		return text
	}
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		start := strings.Index(line, wideMarkOpen)
		end := strings.Index(line, wideMarkClose)
		index := -1
		if start >= 0 && end > start {
			index, _ = strconv.Atoi(line[start+len(wideMarkOpen) : end])
		}
		if index < 0 || index >= len(r.wide) {
			out = append(out, line)
			continue
		}
		for wide := range strings.SplitSeq(r.wide[index], "\n") {
			out = append(out, line[:start]+wide)
		}
	}
	return strings.Join(out, "\n")
}

// paint is a style's Render for a mail's many small pieces of text. Lip Gloss
// works a style's colours and attributes out again on every call; around text
// on one line the result is the same two sequences each time.
type paint struct {
	style       lipgloss.Style
	open, close string
}

func newPaint(style lipgloss.Style) paint {
	open, close, _ := strings.Cut(style.Render("\x00"), "\x00")
	return paint{style, open, close}
}

func (p paint) render(text string) string {
	if strings.ContainsAny(text, "\n\t\r") {
		// Lip Gloss evens out the lines of a block and expands its tabs.
		return p.style.Render(text)
	}
	return p.open + text + p.close
}

// htmlPaints are the styles of the HTML reader for one theme. Bubble Tea
// reduces their colours to the terminal's profile as it draws.
type htmlPaints struct {
	strong, italic, normal, quiet, accent, heading, link paint
	quoted                                               paint   // quoted text in a plain-text reply
	rails                                                []paint // quote bars, one colour per nesting level
}

// rail is the bar beside quoted text nested depth quotes deep (0 for the
// outermost), so a quote inside a quote stands apart from its parent.
func (p *htmlPaints) rail(depth int) string {
	return p.rails[depth%len(p.rails)].render("▎ ")
}

func (p *paletteStyles) paints() *htmlPaints {
	if cached := p.html.Load(); cached != nil {
		return cached
	}
	paints := &htmlPaints{
		strong:  newPaint(p.strong),
		italic:  newPaint(p.normal.Italic(true)),
		normal:  newPaint(p.normal),
		quiet:   newPaint(p.quiet),
		accent:  newPaint(p.accent),
		heading: newPaint(p.accent.Bold(true)),
		link:    newPaint(p.link),
		quoted:  newPaint(lipgloss.NewStyle().Foreground(p.secondary)),
	}
	for _, c := range []color.Color{p.sage, p.brass, p.labelColor} {
		paints.rails = append(paints.rails, newPaint(lipgloss.NewStyle().Foreground(c)))
	}
	p.html.Store(paints)
	return paints
}

type styledTextDocument struct {
	text         string
	links        []string
	images       []remoteImageRef
	destinations linkDestinations
}

// linkDestinations are the destinations of a document's hyperlinks. The
// document's text names each by a short reference instead: a newsletter's
// links are tracking URLs of a thousand bytes and more, and every pass over
// the text parsed each one again. That is one pass to wrap the text and six
// or more to measure, trim and paint each visible row of every frame, and it
// was most of what showing and scrolling such a message cost. The
// destinations go back in as the frame leaves for the terminal; see expand.
type linkDestinations struct {
	document uint64 // tells this document's references from any other's
	hrefs    []string
	index    map[string]int
}

var styledDocuments atomic.Uint64

const linkReference = "\x1b]8;;poste-link:"

// reference returns the hyperlink that stands for href in the text.
func (d *linkDestinations) reference(href, label string) string {
	n, known := d.index[href]
	if !known {
		if d.index == nil {
			d.document, d.index = styledDocuments.Add(1), map[string]int{}
		}
		n = len(d.hrefs)
		d.hrefs, d.index[href] = append(d.hrefs, href), n
	}
	return linkReference + strconv.FormatUint(d.document, 10) + "." + strconv.Itoa(n) + "\x1b\\" + label + "\x1b]8;;\x1b\\"
}

// target returns the destination a hyperlink value stands for. A reference
// to another document's link has none, so text left over from a message
// shown earlier can never open this one's links. Any other value is a
// destination already.
func (d linkDestinations) target(value string) string {
	reference, ok := strings.CutPrefix(value, linkReference[len("\x1b]8;;"):])
	if !ok {
		return value
	}
	document, n, _ := strings.Cut(reference, ".")
	index, err := strconv.Atoi(n)
	if err != nil || index < 0 || index >= len(d.hrefs) || document != strconv.FormatUint(d.document, 10) {
		return ""
	}
	return d.hrefs[index]
}

// expand puts the destinations back into text that names them by reference.
// A reference is read by its own shape, not up to what ends its sequence:
// layout closes a link at the end of each row and opens it again on the next
// with either terminator, and a frame can end before the link does.
func (d linkDestinations) expand(text string) string {
	at := strings.Index(text, linkReference)
	if at < 0 {
		return text
	}
	var b strings.Builder
	b.Grow(len(text) + 64*len(d.hrefs))
	for at >= 0 {
		value := at + len("\x1b]8;;")
		end := at + len(linkReference)
		for end < len(text) && (text[end] == '.' || text[end] >= '0' && text[end] <= '9') {
			end++
		}
		b.WriteString(text[:value])
		b.WriteString(d.target(text[value:end]))
		text = text[end:]
		at = strings.Index(text, linkReference)
	}
	b.WriteString(text)
	return b.String()
}

func styledHTML(raw string, width int, folded bool) string {
	text, _ := styledHTMLWithLinks(raw, width, folded)
	return text
}

func styledHTMLWithLinks(raw string, width int, folded bool) (string, []string) {
	doc := renderStyledHTML(raw, width, folded, false)
	return doc.destinations.expand(resolveRemoteImageTokens(doc.text, doc.images, nil)), doc.links
}

func renderStyledHTML(raw string, width int, folded, hideEmails bool) styledTextDocument {
	return renderStyledHTMLIcons(raw, width, folded, hideEmails, true)
}

// renderStyledHTMLIcons lays small images out as icons within their line only
// when icons is set: while no image shows, their cells would be blank gaps.
func renderStyledHTMLIcons(raw string, width int, folded, hideEmails, icons bool) styledTextDocument {
	root, err := htmlmail.Parse(raw)
	if err != nil {
		return styledTextDocument{}
	}
	r := htmlTextRenderer{folded: folded, hideEmails: hideEmails, noIcons: !icons, paints: themeStyles().paints()}
	return r.document(root, width)
}

func (r *htmlTextRenderer) document(root *html.Node, width int) styledTextDocument {
	body, fits := r.node(root, max(1, width), 0)
	var text strings.Builder
	text.WriteString(r.restoreWide(compactHTML(r.wrap(body, width, fits))))
	if r.hasQuotes {
		text.WriteString("\n\n" + themeStyles().quiet.Render(wrap("Quoted history · v expand", width)))
	}
	if len(r.links) > 0 {
		text.WriteString("\n\n" + readerDivider(width) + "\n" + themeStyles().strong.Render("Links") + themeStyles().quiet.Render("  Alt+key opens"))
		for i, link := range r.links {
			label := fmt.Sprintf("[%s] %s", readerLinkKey(i), shortLink(link))
			text.WriteString("\n" + r.link(link, themeStyles().link.Render(r.wrap(label, width, false))))
		}
	}
	// Nested emphasis resets must restore poste's paper foreground instead of
	// leaking the terminal's configured default color into the following text.
	return styledTextDocument{
		text:         strings.NewReplacer("\x1b[0m", "\x1b[0m"+r.paints.normal.open, "\x1b[m", "\x1b[m"+r.paints.normal.open).Replace(text.String()),
		links:        append([]string(nil), r.links...),
		images:       append([]remoteImageRef(nil), r.images...),
		destinations: r.destinations,
	}
}

// wrap fits text to width. fits says every line of it is known to fit
// already, which leaves wrapping nothing to do: a mail's layout nests blocks
// ten and twenty deep, and each level used to wrap again what the level
// below had just wrapped.
//
// Text wrapped to one cell is never said to fit. A character two cells wide
// does not, and wrapping it again moves it again; so block, blockquote and
// list make no promise about one cell.
//
// Hidden addresses are still masked at every level. What one pass leaves of
// two addresses run together reads as an address to the next.
func (r *htmlTextRenderer) wrap(text string, width int, fits bool) string {
	if r.hideEmails {
		text = maskEmailAddresses(text)
	}
	if fits && !r.rewrap {
		return text
	}
	return wrap(text, width)
}

func (r *htmlTextRenderer) link(href, label string) string {
	if r.hideEmails {
		return maskEmailAddresses(label)
	}
	return r.destinations.reference(href, label)
}

// Lip Gloss v1 decorates individual runes for underline/strikethrough, which
// splits escape sequences in already-styled children. Wrap the complete label
// instead, restoring the decoration after nested styles close or reset.
func decorateHTML(text string, on, off int) string {
	if text == "" {
		return text
	}
	start, end := fmt.Sprintf("\x1b[%dm", on), fmt.Sprintf("\x1b[%dm", off)
	restore := decorationRestorers[on]
	if restore == nil {
		restore = strings.NewReplacer("\x1b[0m", "\x1b[0m"+start, "\x1b[m", "\x1b[m"+start, end, end+start)
	}
	return start + restore.Replace(text) + end
}

// The two decorations in use, underline and strikethrough, built once.
var decorationRestorers = map[int]*strings.Replacer{
	4: strings.NewReplacer("\x1b[0m", "\x1b[0m\x1b[4m", "\x1b[m", "\x1b[m\x1b[4m", "\x1b[24m", "\x1b[24m\x1b[4m"),
	9: strings.NewReplacer("\x1b[0m", "\x1b[0m\x1b[9m", "\x1b[m", "\x1b[m\x1b[9m", "\x1b[29m", "\x1b[29m\x1b[9m"),
}

// compactHTML drops trailing blanks from each line, runs of blank lines down
// to one, and blank lines and spaces around the whole.
func compactHTML(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	started, gap := false, false
	for line := range strings.SplitSeq(s, "\n") {
		line = strings.TrimRight(line, " \t")
		if blankLine(line) {
			gap = started
			continue
		}
		if started {
			b.WriteByte('\n')
		}
		if gap {
			b.WriteByte('\n')
		}
		b.WriteString(line)
		started, gap = true, false
	}
	return strings.TrimLeft(b.String(), "\n ")
}

// blankLine reports whether a line shows nothing: only spaces and escape
// sequences. It answers from the first visible character, which is where
// nearly every line of text settles it; a line it cannot read that simply is
// stripped of its sequences and looked at whole.
func blankLine(line string) bool {
	for i := 0; i < len(line); {
		c := line[i]
		switch {
		case c == ' ' || c == '\t':
			i++
		case c > ' ' && c < 0x7f:
			return false
		case c == 0x1b && i+1 < len(line) && line[i+1] == '[':
			// A control sequence: parameters, then one final byte.
			j := i + 2
			for j < len(line) && line[j] >= '0' && line[j] <= '?' {
				j++
			}
			if j >= len(line) || line[j] < '@' || line[j] > '~' {
				return strings.TrimSpace(ansi.Strip(line)) == ""
			}
			i = j + 1
		case c == 0x1b && i+1 < len(line) && line[i+1] == ']':
			// An operating system command, ended by BEL or ESC \.
			end := strings.IndexAny(line[i+2:], "\a\x1b")
			if end < 0 {
				return strings.TrimSpace(ansi.Strip(line)) == ""
			}
			j := i + 2 + end
			if line[j] == '\a' {
				i = j + 1
			} else if j+1 < len(line) && line[j+1] == '\\' {
				i = j + 2
			} else {
				return strings.TrimSpace(ansi.Strip(line)) == ""
			}
		case c >= 0x80:
			// Anything but a space settles it; a non-breaking space, the
			// most common filler in mail, is a space like any other.
			r, size := utf8.DecodeRuneInString(line[i:])
			if r == utf8.RuneError || r < 0xa0 {
				return strings.TrimSpace(ansi.Strip(line)) == ""
			}
			if !unicode.IsSpace(r) {
				return false
			}
			i += size
		default:
			return strings.TrimSpace(ansi.Strip(line)) == ""
		}
	}
	return true
}

// children renders n's children one after another. The second result says
// that every line of the text is known to fit width, as wrap understands it.
func (r *htmlTextRenderer) children(n *html.Node, width, depth int) (string, bool) {
	var b strings.Builder
	fits := true
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		text, fit := r.node(c, width, depth+1)
		b.WriteString(text)
		fits = fits && fit
	}
	return b.String(), fits
}

func (r *htmlTextRenderer) node(n *html.Node, width, depth int) (string, bool) {
	r.nodes++
	if depth > 100 || r.nodes > 25000 {
		return "", true
	}
	if n.Type == html.TextNode {
		text := htmlNodeText(n.Data)
		// The space between two blocks fits wherever they do.
		return text, text == "" || text == " "
	}
	if n.Type != html.ElementNode && n.Type != html.DocumentNode {
		return "", true
	}
	if n.Type == html.ElementNode {
		if htmlmail.Hidden(n) {
			return "", true
		}
		switch n.Data {
		case "head", "script", "style", "svg", "iframe", "object", "template", "noscript":
			return "", true
		}
		if r.folded && htmlmail.Quoted(n) {
			r.hasQuotes = true
			return "", true
		}
	}
	return r.element(n, width, depth)
}

func htmlNodeText(data string) string {
	text := mailbox.Clean(data)
	fields := strings.Fields(text)
	if len(fields) == 0 {
		if text != "" {
			return " "
		}
		return ""
	}
	prefix, suffix := "", ""
	if strings.ContainsRune(" \n\t\r", rune(text[0])) {
		prefix = " "
	}
	if strings.ContainsRune(" \n\t\r", rune(text[len(text)-1])) {
		suffix = " "
	}
	return prefix + strings.Join(fields, " ") + suffix
}

// block sets text apart as a paragraph of its own, wrapped to width.
func (r *htmlTextRenderer) block(text string, width int, fits bool) (string, bool) {
	return "\n\n" + r.wrap(compactHTML(text), width, fits) + "\n\n", width > 1
}

// inline is text that runs on within a line: nothing is known about how its
// lines fit unless there is none of it.
func inline(text string) (string, bool) { return text, text == "" }

func (r *htmlTextRenderer) element(n *html.Node, width, depth int) (string, bool) {
	switch n.Data {
	case "br":
		return "\n", true
	case "hr":
		return "\n" + readerDivider(width) + "\n", true
	case "pre":
		return r.preformatted(n, width)
	case "blockquote":
		return r.blockquote(n, width, depth)
	case "ul", "ol":
		return r.list(n, width, depth)
	case "table":
		if text, ok := r.table(n, width, depth); ok {
			return "\n\n" + text + "\n\n", true
		}
		text, fits := r.children(n, width, depth)
		return r.block(text, width, fits)
	case "a":
		return inline(r.anchor(n, width, depth))
	case "img":
		return r.image(n), true
	}
	if n.Data == "tr" {
		if text, ok := r.iconRow(n, width, depth); ok {
			return text, true
		}
	}
	text, fits := r.children(n, width, depth)
	if trimmed := strings.TrimSpace(text); trimmed != "" && !strings.ContainsAny(trimmed, "\n\x1b") && smallPrint(strings.ToLower(htmlmail.Attr(n, "style"))) {
		// Fine print, such as a caption under a label, reads as secondary.
		// Text already styled keeps its own colours.
		text = strings.Replace(text, trimmed, r.paints.quiet.render(trimmed), 1)
	}
	switch n.Data {
	case "h1", "h2", "h3", "h4", "h5", "h6":
		return r.block(r.paints.heading.render(strings.TrimSpace(text)), width, false)
	case "strong", "b":
		return inline(r.paints.strong.render(text))
	case "em", "i":
		return inline(r.paints.italic.render(text))
	case "u":
		return inline(decorateHTML(r.paints.normal.render(text), 4, 24))
	case "s", "del":
		return inline(decorateHTML(r.paints.quiet.render(text), 9, 29))
	case "small":
		return inline(r.paints.quiet.render(text))
	case "code":
		return inline(r.paints.accent.render(text))
	case "p", "div", "section", "article", "header", "footer", "main", "center", "dl", "dt", "dd":
		return r.block(text, width, fits)
	case "tr":
		// Rows stack like lines: a label and its caption in two rows sit
		// together. A row holding paragraphs still gets their spacing.
		return "\n" + r.wrap(compactHTML(text), width, fits), width > 1
	case "td", "th":
		// The spaces around a cell's content are the markup's indentation.
		return strings.Trim(text, " ") + " ", fits
	}
	if style := strings.ToLower(htmlmail.Attr(n, "style")); strings.Contains(style, "font-weight") {
		style = strings.ReplaceAll(style, " ", "")
		if strings.Contains(style, "font-weight:bold") || strings.Contains(style, "font-weight:700") {
			return inline(r.paints.strong.render(text))
		}
	}
	return text, fits
}

func (r *htmlTextRenderer) preformatted(n *html.Node, width int) (string, bool) {
	var b strings.Builder
	var plain func(*html.Node)
	plain = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(mailbox.Clean(n.Data))
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			plain(c)
		}
	}
	plain(n)
	code := strings.ReplaceAll(strings.Trim(b.String(), "\n"), "\t", "    ")
	if widest(code) > width {
		var lines []string
		for line := range strings.SplitSeq(code, "\n") {
			lines = append(lines, r.paints.normal.render(line))
		}
		if mark, ok := r.keepWide(strings.Join(lines, "\n"), width); ok {
			return mark, true
		}
	}
	return r.block(r.paints.normal.render(code), width, false)
}

func (r *htmlTextRenderer) blockquote(n *html.Node, width, depth int) (string, bool) {
	inner := max(1, width-2)
	rail := r.paints.rail(r.quotes)
	r.quotes++
	text, fits := r.children(n, inner, depth)
	r.quotes--
	var lines []string
	for _, line := range strings.Split(r.wrap(compactHTML(text), inner, fits), "\n") {
		lines = append(lines, rail+line)
	}
	return "\n\n" + strings.Join(lines, "\n") + "\n\n", inner > 1
}

func (r *htmlTextRenderer) list(n *html.Node, width, depth int) (string, bool) {
	var rows []string
	index := 1
	if start, err := strconv.Atoi(htmlmail.Attr(n, "start")); err == nil && start > 0 {
		index = start
	}
	fit := true
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != html.ElementNode || c.Data != "li" {
			continue
		}
		prefix := "• "
		if n.Data == "ol" {
			prefix = fmt.Sprintf("%d. ", index)
			index++
		}
		indent := ansi.StringWidth(prefix)
		inner := max(1, width-indent)
		text, fits := r.children(c, inner, depth+1)
		text = r.wrap(compactHTML(text), inner, fits)
		rows = append(rows, r.paints.accent.render(prefix)+strings.ReplaceAll(text, "\n", "\n"+strings.Repeat(" ", indent)))
		fit = fit && inner > 1
	}
	return "\n\n" + strings.Join(rows, "\n") + "\n\n", fit
}

func (r *htmlTextRenderer) anchor(n *html.Node, width, depth int) string {
	text, _ := r.children(n, width, depth)
	label := strings.TrimSpace(text)
	href := mailbox.Clean(strings.TrimSpace(htmlmail.Attr(n, "href")))
	u, err := url.Parse(href)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http" && u.Scheme != "mailto") || len(href) > 2048 {
		return label
	}
	if label == "" {
		label = u.Host
		if label == "" {
			label = u.Opaque
		}
	}
	if strings.HasPrefix(label, "http://") || strings.HasPrefix(label, "https://") {
		label = shortLink(href)
	}
	idx := -1
	for i, link := range r.links {
		if link == href {
			idx = i
			break
		}
	}
	if idx < 0 && len(r.links) < readerLinkLimit {
		r.links = append(r.links, href)
		idx = len(r.links) - 1
	}
	link := r.link(href, decorateHTML(r.paints.link.render(label), 4, 24))
	if idx < 0 {
		return link
	}
	return link + r.paints.quiet.render(" ["+readerLinkKey(idx)+"]")
}

func (r *htmlTextRenderer) image(n *html.Node) string {
	alt := oneLine(htmlmail.Attr(n, "alt"))
	src := mailbox.Clean(strings.TrimSpace(htmlmail.Attr(n, "src")))
	if !remoteImageURL(src) {
		return ""
	}
	idx := -1
	for i, image := range r.images {
		if image.URL == src {
			idx = i
			break
		}
	}
	if idx < 0 && len(r.images) < maxRemoteImages {
		u, _ := url.Parse(src)
		if alt == "" {
			alt = "image from " + u.Hostname()
		}
		width, height := declaredPixels(n, "width"), declaredPixels(n, "height")
		cols, icon := iconCells(width, height)
		r.images = append(r.images, remoteImageRef{URL: src, Alt: alt, Width: width, Height: height, Inline: icon, Cols: cols})
		idx = len(r.images) - 1
	}
	if idx < 0 {
		return ""
	}
	if ref := r.images[idx]; ref.Inline && !r.noIcons {
		return ref.token(idx)
	}
	return "\n\n" + remoteImageToken(idx) + "\n\n"
}

var cssPixels = regexp.MustCompile(`(?:^|;)\s*(width|height)\s*:\s*(\d+(?:\.\d+)?)px`)

// declaredPixels is an image's width or height from its attribute or inline
// style, in CSS pixels; 0 when unset or relative, such as 100%.
func declaredPixels(n *html.Node, dimension string) int {
	if v, err := strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(htmlmail.Attr(n, dimension)), "px")); err == nil && v > 0 {
		return v
	}
	for _, m := range cssPixels.FindAllStringSubmatch(strings.ToLower(htmlmail.Attr(n, "style")), -1) {
		if m[1] == dimension {
			if v, err := strconv.ParseFloat(m[2], 64); err == nil && v >= 1 {
				return int(v)
			}
		}
	}
	return 0
}

// OSC 8 keeps the full destination available without printing tracking tokens.
// This receives only validated http(s)/mailto URLs with terminal controls removed.
func terminalLink(href, label string) string {
	return "\x1b]8;;" + href + "\x1b\\" + label + "\x1b]8;;\x1b\\"
}

func shortLink(href string) string {
	u, err := url.Parse(href)
	if err != nil {
		return "link"
	}
	if u.Scheme == "mailto" {
		return clip(u.Opaque, 60)
	}
	path := u.EscapedPath()
	parts := strings.Split(path, "/")
	for i, part := range parts {
		if len(part) > 32 {
			parts = append(parts[:i], "…")
			break
		}
	}
	return u.Host + clip(strings.Join(parts, "/"), 48)
}

func (r *htmlTextRenderer) table(n *html.Node, width, depth int) (string, bool) {
	if htmlmail.Attr(n, "role") == "presentation" {
		return "", false
	}
	var rows [][]*html.Node
	nested := false
	var collect func(*html.Node)
	collect = func(parent *html.Node) {
		for c := parent.FirstChild; c != nil; c = c.NextSibling {
			if c.Type != html.ElementNode {
				continue
			}
			if c.Data == "table" {
				nested = true
				return
			}
			if c.Data == "tr" {
				var cells []*html.Node
				for cell := c.FirstChild; cell != nil; cell = cell.NextSibling {
					if cell.Data == "td" || cell.Data == "th" {
						cells = append(cells, cell)
					}
				}
				rows = append(rows, cells)
			}
			collect(c)
		}
	}
	collect(n)
	if nested || len(rows) < 2 || len(rows) > 100 || len(rows[0]) < 2 || len(rows[0]) > 12 {
		return "", false
	}
	cols := len(rows[0])
	for _, row := range rows {
		if len(row) != cols {
			return "", false
		}
		for _, cell := range row {
			if htmlmail.Attr(cell, "colspan") != "" || htmlmail.Attr(cell, "rowspan") != "" {
				return "", false
			}
		}
	}
	cell := func(c *html.Node, width int) []string {
		text, fits := r.children(c, width, depth+1)
		text = compactHTML(text)
		if c.Data == "th" {
			text, fits = r.paints.strong.render(text), false
		}
		return strings.Split(r.wrap(text, width, fits), "\n")
	}
	widths := make([]int, cols)
	if each := (width - (cols-1)*3) / cols; cols <= 4 && each >= 8 {
		for i := range widths {
			widths[i] = each
		}
	} else {
		// Too many columns to share the reader: each takes the width its
		// cells want, up to a point, and the table scrolls sideways.
		for _, row := range rows {
			for i, c := range row {
				widths[i] = max(widths[i], min(40, widest(strings.Join(cell(c, 40), "\n"))))
			}
		}
	}
	total := (cols - 1) * 3
	for _, w := range widths {
		total += max(1, w)
	}
	var out []string
	for _, row := range rows {
		cells := make([][]string, cols)
		height := 0
		header := false
		for i, c := range row {
			cells[i] = cell(c, max(1, widths[i]))
			header = header || c.Data == "th"
			height = max(height, len(cells[i]))
		}
		for line := 0; line < height; line++ {
			parts := make([]string, cols)
			for i := range cells {
				if line < len(cells[i]) {
					parts[i] = cells[i][line]
				}
				parts[i] = lipgloss.NewStyle().Width(max(1, widths[i])).Render(parts[i])
			}
			out = append(out, strings.Join(parts, themeStyles().quiet.Render(" │ ")))
		}
		if header {
			out = append(out, readerDivider(max(width, total)))
		}
	}
	if total > width {
		if mark, ok := r.keepWide(strings.Join(out, "\n"), width); ok {
			return mark, true
		}
		return "", false
	}
	return strings.Join(out, "\n"), true
}

var cssFontSize = regexp.MustCompile(`(?:^|;)\s*font-size\s*:\s*(\d+(?:\.\d+)?)px`)

// smallPrint reports an inline style that sets text at 12 px or less.
func smallPrint(style string) bool {
	m := cssFontSize.FindStringSubmatch(style)
	if m == nil {
		return false
	}
	size, err := strconv.ParseFloat(m[1], 64)
	return err == nil && size > 0 && size <= 12
}

// iconRow draws a row whose first cell holds only an icon, the common layout
// for an avatar beside an address or a symbol beside a notice, as the icon
// with the rest of the row beside it: the icon on its first line and the
// text after it hanging in line.
func (r *htmlTextRenderer) iconRow(tr *html.Node, width, depth int) (string, bool) {
	if r.noIcons {
		return "", false
	}
	var cells []*html.Node
	for c := tr.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && (c.Data == "td" || c.Data == "th") {
			cells = append(cells, c)
		}
	}
	if len(cells) < 2 {
		return "", false
	}
	icon := onlyIcon(cells[0])
	if icon == nil {
		return "", false
	}
	cols, _ := iconCells(declaredPixels(icon, "width"), declaredPixels(icon, "height"))
	indent := cols + 1
	if width-indent < 10 {
		return "", false
	}
	mark := strings.TrimSpace(r.image(icon))
	if mark == "" {
		return "", false
	}
	var rest strings.Builder
	for _, cell := range cells[1:] {
		text, _ := r.node(cell, width-indent, depth+1)
		rest.WriteString(text)
	}
	body := compactHTML(r.wrap(compactHTML(rest.String()), width-indent, false))
	if body == "" {
		return "\n\n" + mark + "\n\n", true
	}
	lines := strings.Split(body, "\n")
	for i, line := range lines {
		switch {
		case i == 0:
			lines[i] = mark + " " + line
		case !blankLine(line):
			lines[i] = strings.Repeat(" ", indent) + line
		}
	}
	return "\n\n" + strings.Join(lines, "\n") + "\n\n", true
}

// onlyIcon is the icon a table cell holds when it holds nothing else that
// shows.
func onlyIcon(cell *html.Node) *html.Node {
	var icon *html.Node
	alone := true
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		for c := n.FirstChild; c != nil && alone; c = c.NextSibling {
			switch {
			case c.Type == html.TextNode:
				if strings.TrimSpace(mailbox.Clean(c.Data)) != "" {
					alone = false
				}
			case c.Type != html.ElementNode || htmlmail.Hidden(c):
			case c.Data == "img":
				_, small := iconCells(declaredPixels(c, "width"), declaredPixels(c, "height"))
				src := mailbox.Clean(strings.TrimSpace(htmlmail.Attr(c, "src")))
				if icon != nil || !small || !remoteImageURL(src) {
					alone = false
				}
				icon = c
			case c.Data == "table":
				alone = false
			default:
				walk(c)
			}
		}
	}
	walk(cell)
	if !alone {
		return nil
	}
	return icon
}

// widest is the width of text's widest line.
func widest(text string) int {
	w := 0
	for line := range strings.SplitSeq(text, "\n") {
		w = max(w, ansi.StringWidth(line))
	}
	return w
}
