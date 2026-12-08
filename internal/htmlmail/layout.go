package htmlmail

import (
	"context"
	"math"
	"net/url"
	"sort"
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/chromedp/cdproto/domsnapshot"
)

// linkAttribute carries a link's destination into the preview page. The
// page never follows it: scripts are off and every request is refused. It
// only lets the laid-out page say where each link was drawn.
const linkAttribute = "data-poste-href"

// Box is a rectangle of the laid-out page, in its own pixels.
type Box struct{ X, Y, W, H float64 }

// Link is where a link was drawn. A link that wraps is several boxes.
type Link struct {
	URL string
	Box
}

// TextRun is one line's worth of a text node, as it was drawn.
type TextRun struct {
	Text string
	Box
	Monospace bool
}

// Selection is the text covered by a drag or multi-click on a Snapshot,
// together with the tight page-pixel boxes that should be highlighted.
type Selection struct {
	Text  string
	Boxes []Box
}

// Cell is a cell of the terminal that a picture covers, counted from the
// picture's top left.
type Cell struct{ Row, Col int }

// followable is a destination a click may open.
func followable(href string) bool {
	u, err := url.Parse(strings.TrimSpace(href))
	return err == nil && (u.Scheme == "http" || u.Scheme == "https" || u.Scheme == "mailto")
}

// layout reads where the page drew its links and text, without running any
// script in it.
func layout(ctx context.Context) ([]Link, []TextRun, error) {
	documents, table, err := domsnapshot.CaptureSnapshot([]string{"display", "font-family"}).Do(ctx)
	if err != nil || len(documents) == 0 {
		return nil, nil, err
	}
	str := func(i int64) string {
		if i < 0 || int(i) >= len(table) {
			return ""
		}
		return table[i]
	}
	doc := documents[0]
	nodes, tree, boxes := doc.Nodes, doc.Layout, doc.TextBoxes
	if nodes == nil || tree == nil || boxes == nil {
		return nil, nil, nil
	}
	// Nodes come parents first, so each inherits the link around it.
	href := make([]string, len(nodes.ParentIndex))
	for i, parent := range nodes.ParentIndex {
		if parent >= 0 && int(parent) < i {
			href[i] = href[parent]
		}
		if i < len(nodes.Attributes) {
			attrs := nodes.Attributes[i]
			for a := 0; a+1 < len(attrs); a += 2 {
				if str(attrs[a]) == linkAttribute {
					href[i] = str(attrs[a+1])
				}
			}
		}
	}
	node := func(li int64) int {
		if li < 0 || int(li) >= len(tree.NodeIndex) {
			return -1
		}
		if n := int(tree.NodeIndex[li]); n < len(href) {
			return n
		}
		return -1
	}
	box := func(r domsnapshot.Rectangle) (Box, bool) {
		if len(r) < 4 || r[2] <= 0 || r[3] <= 0 {
			return Box{}, false
		}
		return Box{r[0], r[1], r[2], r[3]}, true
	}
	fontFamily := make([]string, len(nodes.ParentIndex))
	var links []Link
	// A block or image inside a link is clickable all over; an inline link
	// only where its text is, which the text boxes below give line by line.
	for li := range tree.NodeIndex {
		n := node(int64(li))
		if n < 0 {
			continue
		}
		if li < len(tree.Styles) && len(tree.Styles[li]) > 1 {
			if fam := str(tree.Styles[li][1]); fam != "" {
				fontFamily[n] = fam
			}
		}
		if href[n] == "" || n >= len(nodes.NodeType) || nodes.NodeType[n] != 1 || li >= len(tree.Bounds) {
			continue
		}
		display := ""
		if li < len(tree.Styles) && len(tree.Styles[li]) > 0 {
			display = str(tree.Styles[li][0])
		}
		if display == "inline" && (n >= len(nodes.NodeName) || str(int64(nodes.NodeName[n])) != "IMG") {
			continue
		}
		if b, ok := box(tree.Bounds[li]); ok {
			links = append(links, Link{href[n], b})
		}
	}
	// Propagate computed font-family down to child text nodes that lack their own style entry.
	for i, parent := range nodes.ParentIndex {
		if fontFamily[i] == "" && parent >= 0 && int(parent) < i {
			fontFamily[i] = fontFamily[parent]
		}
	}
	var runs []TextRun
	for i, li := range boxes.LayoutIndex {
		n := node(li)
		if n < 0 || i >= len(boxes.Bounds) || i >= len(boxes.Start) || i >= len(boxes.Length) || int(li) >= len(tree.Text) {
			continue
		}
		b, ok := box(boxes.Bounds[i])
		if !ok {
			continue
		}
		// Chromium counts text in UTF-16 units.
		units := utf16.Encode([]rune(str(int64(tree.Text[li]))))
		start, end := boxes.Start[i], boxes.Start[i]+boxes.Length[i]
		if start < 0 || end > int64(len(units)) || start >= end {
			continue
		}
		runs = append(runs, TextRun{
			Text:      string(utf16.Decode(units[start:end])),
			Box:       b,
			Monospace: isMonospaceFont(fontFamily[n]),
		})
		if href[n] != "" {
			links = append(links, Link{href[n], b})
		}
	}
	return links, runs, nil
}

func isMonospaceFont(family string) bool {
	if family == "" {
		return false
	}
	first, _, _ := strings.Cut(family, ",")
	first = strings.ToLower(strings.Trim(strings.TrimSpace(first), `"'`))
	if first == "" {
		return false
	}
	for _, token := range []string{
		"monospace", "courier", "consolas", "menlo", "monaco",
		"fira code", "jetbrains mono", "dejavu sans mono", "liberation mono",
		"ubuntu mono", "sf mono", "roboto mono", "source code", "cascadia",
		"hack", "inconsolata", "fixed",
	} {
		if strings.Contains(first, token) {
			return true
		}
	}
	return false
}

// cellWidth is how many of the page's pixels one column of cells shows.
func (s Snapshot) cellWidth() float64 {
	if s.Columns == 0 {
		return 0
	}
	return s.PageWidth / float64(s.Columns)
}

// LinkAt is the destination of the link drawn in the cell, or "".
func (s Snapshot) LinkAt(c Cell) string {
	w := s.cellWidth()
	if w == 0 || s.Row == 0 {
		return ""
	}
	left, top := float64(c.Col)*w, float64(c.Row)*s.Row
	x, y := left+w/2, top+s.Row/2
	// The link under the cell's middle, else one that covers a good part of
	// the cell: a cell is wider than a letter and taller than small print.
	// A line of text spills a pixel or two past its row, which is not enough.
	for _, l := range s.Links {
		if x >= l.X && x < l.X+l.W && y >= l.Y && y < l.Y+l.H {
			return l.URL
		}
	}
	for _, l := range s.Links {
		across := math.Min(left+w, l.X+l.W) - math.Max(left, l.X)
		down := math.Min(top+s.Row, l.Y+l.H) - math.Max(top, l.Y)
		if across > 0 && down >= math.Min(l.H, s.Row)/3 {
			return l.URL
		}
	}
	return ""
}

// Text is the text drawn in the cells from one to another.
func (s Snapshot) Text(from, to Cell) string {
	return s.Select(from, to).Text
}

// Select returns the text and tight page-pixel highlight boxes covered by a
// drag from one cell to another.
func (s Snapshot) Select(from, to Cell) Selection {
	if to.Row < from.Row || to.Row == from.Row && to.Col < from.Col {
		from, to = to, from
	}
	cw := s.cellWidth()
	if cw == 0 || s.Row == 0 || len(s.Runs) == 0 {
		return Selection{}
	}
	lines := s.visualLines()
	var textLines []string
	var boxes []Box
	for _, line := range lines {
		if line.lastRow < from.Row || line.firstRow > to.Row {
			continue
		}
		startsOnLine := from.Row >= line.firstRow && from.Row <= line.lastRow
		endsOnLine := to.Row >= line.firstRow && to.Row <= line.lastRow
		minX, maxX := math.Inf(-1), math.Inf(1)
		switch {
		case startsOnLine && endsOnLine:
			minX = float64(min(from.Col, to.Col)) * cw
			maxX = float64(max(from.Col, to.Col)+1) * cw
		case startsOnLine:
			minX = float64(from.Col) * cw
		case endsOnLine:
			maxX = float64(to.Col+1) * cw
		}
		lineText, lineBoxes := selectFromLine(line, minX, maxX)
		if lineText == "" {
			continue
		}
		textLines = append(textLines, lineText)
		boxes = append(boxes, lineBoxes...)
	}
	if len(textLines) == 0 {
		return Selection{}
	}
	return Selection{
		Text:  strings.Join(textLines, "\n"),
		Boxes: boxes,
	}
}

// SelectLine returns the entire visual line under cell c.
func (s Snapshot) SelectLine(c Cell) Selection {
	cw := s.cellWidth()
	if cw == 0 || s.Row == 0 || len(s.Runs) == 0 {
		return Selection{}
	}
	line, ok := s.lineAt(c, cw)
	if !ok {
		return Selection{}
	}
	lineText, lineBoxes := selectFromLine(line, math.Inf(-1), math.Inf(1))
	if lineText == "" {
		return Selection{}
	}
	return Selection{Text: lineText, Boxes: lineBoxes}
}

// SelectWord returns the word (or punctuation/space token) under cell c.
func (s Snapshot) SelectWord(c Cell) Selection {
	cw := s.cellWidth()
	if cw == 0 || s.Row == 0 || len(s.Runs) == 0 {
		return Selection{}
	}
	line, ok := s.lineAt(c, cw)
	if !ok {
		return Selection{}
	}
	glyphs := lineGlyphs(line, math.Inf(-1), math.Inf(1))
	if len(glyphs) == 0 {
		return Selection{}
	}
	clickX := (float64(c.Col) + 0.5) * cw
	hit := -1
	bestDist := math.Inf(1)
	for i, g := range glyphs {
		if g.virtual {
			continue
		}
		if clickX >= g.x0 && clickX <= g.x1 {
			hit = i
			bestDist = 0
			break
		}
		d := math.Min(math.Abs(clickX-g.x0), math.Abs(clickX-g.x1))
		if d < bestDist {
			bestDist = d
			hit = i
		}
	}
	if hit < 0 || bestDist > cw*0.6 {
		return Selection{}
	}
	kind := glyphClass(glyphs[hit].r)
	lo, hi := hit, hit+1
	for lo > 0 && !glyphs[lo-1].virtual && glyphClass(glyphs[lo-1].r) == kind {
		lo--
	}
	for hi < len(glyphs) && !glyphs[hi].virtual && glyphClass(glyphs[hi].r) == kind {
		hi++
	}
	text, boxes := finalizeGlyphs(glyphs[lo:hi])
	if text == "" {
		return Selection{}
	}
	return Selection{Text: text, Boxes: boxes}
}

type visualLine struct {
	runs     []*TextRun
	top      float64
	bottom   float64
	centerY  float64
	firstRow int
	lastRow  int
}

func (s Snapshot) visualLines() []visualLine {
	type indexedRun struct {
		run *TextRun
		idx int
	}
	runs := make([]indexedRun, 0, len(s.Runs))
	for i := range s.Runs {
		r := &s.Runs[i]
		if r.W <= 0 || r.H <= 0 || r.Text == "" {
			continue
		}
		runs = append(runs, indexedRun{run: r, idx: i})
	}
	if len(runs) == 0 {
		return nil
	}
	sort.Slice(runs, func(i, j int) bool {
		ci := runs[i].run.Y + runs[i].run.H/2
		cj := runs[j].run.Y + runs[j].run.H/2
		if ci != cj {
			return ci < cj
		}
		if runs[i].run.X != runs[j].run.X {
			return runs[i].run.X < runs[j].run.X
		}
		return runs[i].idx < runs[j].idx
	})
	var lines []visualLine
	for _, item := range runs {
		r := item.run
		rTop, rBot := r.Y, r.Y+r.H
		placed := false
		if len(lines) > 0 {
			last := &lines[len(lines)-1]
			overlap := math.Min(last.bottom, rBot) - math.Max(last.top, rTop)
			minH := math.Min(last.bottom-last.top, r.H)
			if overlap >= 0.5*minH {
				last.runs = append(last.runs, r)
				if rTop < last.top {
					last.top = rTop
				}
				if rBot > last.bottom {
					last.bottom = rBot
				}
				last.centerY = (last.top + last.bottom) / 2
				placed = true
			}
		}
		if !placed {
			lines = append(lines, visualLine{
				runs:    []*TextRun{r},
				top:     rTop,
				bottom:  rBot,
				centerY: (rTop + rBot) / 2,
			})
		}
	}
	rh := s.Row
	for i := range lines {
		line := &lines[i]
		sort.SliceStable(line.runs, func(a, b int) bool {
			return line.runs[a].X < line.runs[b].X
		})
		h := line.bottom - line.top
		if h <= rh {
			row := int(math.Floor(line.centerY / rh))
			line.firstRow, line.lastRow = row, row
		} else {
			margin := 0.3 * rh
			line.firstRow = int(math.Floor((line.top + margin) / rh))
			line.lastRow = int(math.Floor((line.bottom - margin) / rh))
			if line.lastRow < line.firstRow {
				row := int(math.Floor(line.centerY / rh))
				line.firstRow, line.lastRow = row, row
			}
		}
	}
	// Resolve shared boundary rows between stacked tall lines so each terminal
	// row maps cleanly to the line covering the greater share of that row.
	for i := 1; i < len(lines); i++ {
		prev, curr := &lines[i-1], &lines[i]
		if prev.lastRow != curr.firstRow {
			continue
		}
		if prev.bottom-prev.top <= rh && curr.bottom-curr.top <= rh {
			continue
		}
		r := prev.lastRow
		rowTop, rowBot := float64(r)*rh, float64(r+1)*rh
		prevOverlap := math.Min(prev.bottom, rowBot) - math.Max(prev.top, rowTop)
		currOverlap := math.Min(curr.bottom, rowBot) - math.Max(curr.top, rowTop)
		if prevOverlap >= currOverlap && curr.lastRow > r {
			curr.firstRow = r + 1
		} else if currOverlap > prevOverlap && prev.firstRow < r {
			prev.lastRow = r - 1
		}
	}
	return lines
}

func (s Snapshot) lineAt(c Cell, cw float64) (visualLine, bool) {
	lines := s.visualLines()
	clickX := (float64(c.Col) + 0.5) * cw
	clickY := (float64(c.Row) + 0.5) * s.Row
	best := -1
	bestContainsX := false
	bestDist := math.Inf(1)
	for i, line := range lines {
		if c.Row < line.firstRow || c.Row > line.lastRow {
			continue
		}
		containsX := false
		for _, r := range line.runs {
			if clickX >= r.X-cw*0.5 && clickX <= r.X+r.W+cw*0.5 {
				containsX = true
				break
			}
		}
		dist := math.Abs(line.centerY - clickY)
		if best < 0 || (containsX && !bestContainsX) || (containsX == bestContainsX && dist < bestDist) {
			best = i
			bestContainsX = containsX
			bestDist = dist
		}
	}
	if best < 0 {
		return visualLine{}, false
	}
	return lines[best], true
}

type lineGlyph struct {
	r       rune
	x0, x1  float64
	y, h    float64
	runIdx  int
	virtual bool
}

func lineGlyphs(line visualLine, minX, maxX float64) []lineGlyph {
	var glyphs []lineGlyph
	lastEndX := math.Inf(-1)
	hasPrev := false
	for runIdx, run := range line.runs {
		letters := []rune(run.Text)
		if len(letters) == 0 {
			continue
		}
		edges := charEdges(*run, letters)
		k0, k1 := -1, -1
		for k := range letters {
			cx := (edges[k] + edges[k+1]) / 2
			if cx >= minX && cx <= maxX {
				if k0 < 0 {
					k0 = k
				}
				k1 = k + 1
			}
		}
		if k0 < 0 {
			continue
		}
		if hasPrev && edges[k0]-lastEndX > 1 {
			prevR := glyphs[len(glyphs)-1].r
			if !unicode.IsSpace(prevR) && !unicode.IsSpace(letters[k0]) {
				glyphs = append(glyphs, lineGlyph{
					r:       ' ',
					x0:      lastEndX,
					x1:      edges[k0],
					y:       run.Y,
					h:       run.H,
					runIdx:  -1,
					virtual: true,
				})
			}
		}
		for k := k0; k < k1; k++ {
			glyphs = append(glyphs, lineGlyph{
				r:      letters[k],
				x0:     edges[k],
				x1:     edges[k+1],
				y:      run.Y,
				h:      run.H,
				runIdx: runIdx,
			})
		}
		lastEndX = edges[k1]
		hasPrev = true
	}
	return glyphs
}

func selectFromLine(line visualLine, minX, maxX float64) (string, []Box) {
	return finalizeGlyphs(lineGlyphs(line, minX, maxX))
}

func finalizeGlyphs(glyphs []lineGlyph) (string, []Box) {
	for len(glyphs) > 0 && unicode.IsSpace(glyphs[0].r) {
		glyphs = glyphs[1:]
	}
	for len(glyphs) > 0 && unicode.IsSpace(glyphs[len(glyphs)-1].r) {
		glyphs = glyphs[:len(glyphs)-1]
	}
	if len(glyphs) == 0 {
		return "", nil
	}
	var text strings.Builder
	var boxes []Box
	for _, g := range glyphs {
		text.WriteRune(g.r)
		if g.virtual || g.x1 <= g.x0 || g.h <= 0 {
			continue
		}
		b := Box{X: g.x0, Y: g.y, W: g.x1 - g.x0, H: g.h}
		if len(boxes) == 0 {
			boxes = append(boxes, b)
			continue
		}
		prev := &boxes[len(boxes)-1]
		gap := b.X - (prev.X + prev.W)
		if gap <= math.Max(prev.H, b.H)*0.75 {
			top := math.Min(prev.Y, b.Y)
			bot := math.Max(prev.Y+prev.H, b.Y+b.H)
			right := math.Max(prev.X+prev.W, b.X+b.W)
			if b.X < prev.X {
				prev.X = b.X
			}
			prev.Y = top
			prev.W = right - prev.X
			prev.H = bot - top
		} else {
			boxes = append(boxes, b)
		}
	}
	return text.String(), boxes
}

func charEdges(run TextRun, letters []rune) []float64 {
	n := len(letters)
	edges := make([]float64, n+1)
	edges[0] = run.X
	if n == 0 || run.W <= 0 {
		for i := 1; i <= n; i++ {
			edges[i] = run.X
		}
		return edges
	}
	if run.Monospace {
		step := run.W / float64(n)
		for i := 1; i < n; i++ {
			edges[i] = run.X + float64(i)*step
		}
		edges[n] = run.X + run.W
		return edges
	}
	total := 0.0
	for _, r := range letters {
		total += runeWidthWeight(r)
	}
	if total <= 0 {
		step := run.W / float64(n)
		for i := 1; i < n; i++ {
			edges[i] = run.X + float64(i)*step
		}
		edges[n] = run.X + run.W
		return edges
	}
	acc := 0.0
	for i, r := range letters {
		acc += runeWidthWeight(r)
		edges[i+1] = run.X + run.W*(acc/total)
	}
	edges[n] = run.X + run.W
	return edges
}

func runeWidthWeight(r rune) float64 {
	switch r {
	case 'i', 'l', 'I', '!', '|', '.', ',', ':', ';', '\'', '`', '‘', '’', '·':
		return 0.42
	case 'j', 'f', 't', 'r', '(', ')', '[', ']', '{', '}', '/', '\\', '"', '“', '”', '-':
		return 0.60
	case ' ':
		return 0.50
	case '1':
		return 0.80
	case 's', 'c', 'z', 'v', 'x', 'y', 'k', 'J', 'L', 'F', 'E', 'T', 'S', 'Z':
		return 0.92
	case 'm', 'w', 'W', 'M', '@', '%', '—':
		return 1.45
	case 'A', 'B', 'C', 'D', 'G', 'H', 'K', 'N', 'O', 'P', 'Q', 'R', 'U', 'V', 'X', 'Y':
		return 1.15
	}
	if r >= 0x1100 && (r <= 0x115f || (r >= 0x2e80 && r <= 0xa4cf) || (r >= 0xac00 && r <= 0xd7a3) || (r >= 0xf900 && r <= 0xfaff) || (r >= 0xfe10 && r <= 0xfe6f) || (r >= 0xff00 && r <= 0xff60) || r >= 0x1f000) {
		return 1.80
	}
	return 1.0
}

func glyphClass(r rune) int {
	switch {
	case unicode.IsSpace(r):
		return 0
	case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '\'' || r == '’':
		return 1
	default:
		return 2
	}
}
