package ui

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
	"golang.org/x/net/html"
	"poste/internal/htmlmail"
	"poste/internal/mailbox"
)

type htmlTextRenderer struct {
	links             []string
	images            []remoteImageRef
	folded, hasQuotes bool
	hideEmails        bool
	nodes             int
}

type styledTextDocument struct {
	text   string
	links  []string
	images []remoteImageRef
}

func styledHTML(raw string, width int, folded bool) string {
	text, _ := styledHTMLWithLinks(raw, width, folded)
	return text
}

func styledHTMLWithLinks(raw string, width int, folded bool) (string, []string) {
	doc := renderStyledHTML(raw, width, folded, false)
	return resolveRemoteImageTokens(doc.text, doc.images, nil), doc.links
}

func renderStyledHTML(raw string, width int, folded, hideEmails bool) styledTextDocument {
	root, err := htmlmail.Parse(raw)
	if err != nil {
		return styledTextDocument{}
	}
	r := htmlTextRenderer{folded: folded, hideEmails: hideEmails}
	text := compactHTML(r.wrap(r.node(root, max(1, width), 0), width))
	if r.hasQuotes {
		text += "\n\n" + themeStyles().quiet.Render(wrap("Quoted history · v expand", width))
	}
	if len(r.links) > 0 {
		text += "\n\n" + readerDivider(width) + "\n" + themeStyles().strong.Render("Links") + themeStyles().quiet.Render("  Alt+key opens")
		for i, link := range r.links {
			label := fmt.Sprintf("[%s] %s", readerLinkKey(i), shortLink(link))
			text += "\n" + r.link(link, themeStyles().link.Render(r.wrap(label, width)))
		}
	}
	// Nested emphasis resets must restore poste's paper foreground instead of
	// leaking the terminal's configured default color into the following text.
	base := strings.SplitN(themeStyles().normal.Render("\x00"), "\x00", 2)[0]
	return styledTextDocument{
		text:   strings.ReplaceAll(text, "\x1b[0m", "\x1b[0m"+base),
		links:  append([]string(nil), r.links...),
		images: append([]remoteImageRef(nil), r.images...),
	}
}

func (r *htmlTextRenderer) wrap(text string, width int) string {
	if r.hideEmails {
		text = maskEmailAddresses(text)
	}
	return wrap(text, width)
}

func (r *htmlTextRenderer) link(href, label string) string {
	if r.hideEmails {
		return maskEmailAddresses(label)
	}
	return terminalLink(href, label)
}

// Lip Gloss v1 decorates individual runes for underline/strikethrough, which
// splits escape sequences in already-styled children. Wrap the complete label
// instead, restoring the decoration after nested styles close or reset.
func decorateHTML(text string, on, off int) string {
	if lipgloss.ColorProfile() == termenv.Ascii || text == "" {
		return text
	}
	start, end := fmt.Sprintf("\x1b[%dm", on), fmt.Sprintf("\x1b[%dm", off)
	text = strings.NewReplacer("\x1b[0m", "\x1b[0m"+start, end, end+start).Replace(text)
	return start + text + end
}

func compactHTML(s string) string {
	var out []string
	blank := true
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimRight(line, " \t")
		if strings.TrimSpace(ansi.Strip(line)) == "" {
			if !blank {
				out = append(out, "")
			}
			blank = true
			continue
		}
		out = append(out, line)
		blank = false
	}
	return strings.Trim(strings.Join(out, "\n"), "\n ")
}

func (r *htmlTextRenderer) children(n *html.Node, width, depth int) string {
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		b.WriteString(r.node(c, width, depth+1))
	}
	return b.String()
}

func (r *htmlTextRenderer) node(n *html.Node, width, depth int) string {
	r.nodes++
	if depth > 100 || r.nodes > 25000 {
		return ""
	}
	if n.Type == html.TextNode {
		return htmlNodeText(n.Data)
	}
	if n.Type != html.ElementNode && n.Type != html.DocumentNode {
		return ""
	}
	if n.Type == html.ElementNode {
		if htmlmail.Hidden(n) {
			return ""
		}
		switch n.Data {
		case "head", "script", "style", "svg", "iframe", "object", "template", "noscript":
			return ""
		}
		if r.folded && htmlmail.Quoted(n) {
			r.hasQuotes = true
			return ""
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

func (r *htmlTextRenderer) block(text string, width int) string {
	return "\n\n" + r.wrap(compactHTML(text), width) + "\n\n"
}

func (r *htmlTextRenderer) element(n *html.Node, width, depth int) string {
	switch n.Data {
	case "br":
		return "\n"
	case "hr":
		return "\n" + readerDivider(width) + "\n"
	case "h1", "h2", "h3", "h4", "h5", "h6":
		return r.block(themeStyles().accent.Bold(true).Render(strings.TrimSpace(r.children(n, width, depth))), width)
	case "strong", "b":
		return themeStyles().strong.Render(r.children(n, width, depth))
	case "em", "i":
		return themeStyles().normal.Italic(true).Render(r.children(n, width, depth))
	case "u":
		return decorateHTML(themeStyles().normal.Render(r.children(n, width, depth)), 4, 24)
	case "s", "del":
		return decorateHTML(themeStyles().quiet.Render(r.children(n, width, depth)), 9, 29)
	case "small":
		return themeStyles().quiet.Render(r.children(n, width, depth))
	case "code":
		return themeStyles().accent.Render(r.children(n, width, depth))
	case "pre":
		return r.preformatted(n, width)
	case "blockquote":
		return r.blockquote(n, width, depth)
	case "ul", "ol":
		return r.list(n, width, depth)
	case "table":
		if text, ok := r.table(n, width, depth); ok {
			return "\n\n" + text + "\n\n"
		}
		return r.block(r.children(n, width, depth), width)
	case "a":
		return r.anchor(n, width, depth)
	case "img":
		return r.image(n)
	case "p", "div", "section", "article", "header", "footer", "main", "center", "tr", "dl", "dt", "dd":
		return r.block(r.children(n, width, depth), width)
	case "td", "th":
		return r.children(n, width, depth) + " "
	}
	text := r.children(n, width, depth)
	style := strings.ReplaceAll(strings.ToLower(htmlmail.Attr(n, "style")), " ", "")
	if strings.Contains(style, "font-weight:bold") || strings.Contains(style, "font-weight:700") {
		text = themeStyles().strong.Render(text)
	}
	return text
}

func (r *htmlTextRenderer) preformatted(n *html.Node, width int) string {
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
	return r.block(themeStyles().normal.Render(strings.ReplaceAll(strings.Trim(b.String(), "\n"), "\t", "    ")), width)
}

func (r *htmlTextRenderer) blockquote(n *html.Node, width, depth int) string {
	text := compactHTML(r.children(n, max(1, width-2), depth))
	var lines []string
	for _, line := range strings.Split(r.wrap(text, max(1, width-2)), "\n") {
		lines = append(lines, themeStyles().quiet.Render("│ ")+line)
	}
	return "\n\n" + strings.Join(lines, "\n") + "\n\n"
}

func (r *htmlTextRenderer) list(n *html.Node, width, depth int) string {
	var rows []string
	index := 1
	if start, err := strconv.Atoi(htmlmail.Attr(n, "start")); err == nil && start > 0 {
		index = start
	}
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
		text := r.wrap(compactHTML(r.children(c, max(1, width-indent), depth+1)), max(1, width-indent))
		rows = append(rows, themeStyles().accent.Render(prefix)+strings.ReplaceAll(text, "\n", "\n"+strings.Repeat(" ", indent)))
	}
	return "\n\n" + strings.Join(rows, "\n") + "\n\n"
}

func (r *htmlTextRenderer) anchor(n *html.Node, width, depth int) string {
	label := strings.TrimSpace(r.children(n, width, depth))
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
	if idx < 0 {
		return r.link(href, decorateHTML(themeStyles().link.Render(label), 4, 24))
	}
	return r.link(href, decorateHTML(themeStyles().link.Render(label), 4, 24)) + themeStyles().quiet.Render(fmt.Sprintf(" [%s]", readerLinkKey(idx)))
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
		r.images = append(r.images, remoteImageRef{URL: src, Alt: alt})
		idx = len(r.images) - 1
	}
	if idx >= 0 {
		return "\n\n" + remoteImageToken(idx) + "\n\n"
	}
	return ""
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
	if nested || len(rows) < 2 || len(rows) > 100 || len(rows[0]) < 2 || len(rows[0]) > 4 {
		return "", false
	}
	cols := len(rows[0])
	cellWidth := (width - (cols-1)*3) / cols
	if cellWidth < 8 {
		return "", false
	}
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
	var out []string
	for _, row := range rows {
		cells := make([][]string, cols)
		height := 0
		header := false
		for i, cell := range row {
			text := compactHTML(r.children(cell, cellWidth, depth+1))
			if cell.Data == "th" {
				text = themeStyles().strong.Render(text)
				header = true
			}
			cells[i] = strings.Split(r.wrap(text, cellWidth), "\n")
			height = max(height, len(cells[i]))
		}
		for line := 0; line < height; line++ {
			parts := make([]string, cols)
			for i := range cells {
				if line < len(cells[i]) {
					parts[i] = cells[i][line]
				}
				parts[i] = lipgloss.NewStyle().Width(cellWidth).Render(parts[i])
			}
			out = append(out, strings.Join(parts, themeStyles().quiet.Render(" │ ")))
		}
		if header {
			out = append(out, readerDivider(width))
		}
	}
	return strings.Join(out, "\n"), true
}
