package htmlmail

import (
	"context"
	"math"
	"net/url"
	"strings"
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
	documents, table, err := domsnapshot.CaptureSnapshot([]string{"display"}).Do(ctx)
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
	var links []Link
	// A block or image inside a link is clickable all over; an inline link
	// only where its text is, which the text boxes below give line by line.
	for li := range tree.NodeIndex {
		n := node(int64(li))
		if n < 0 || href[n] == "" || nodes.NodeType[n] != 1 || li >= len(tree.Bounds) {
			continue
		}
		display := ""
		if li < len(tree.Styles) && len(tree.Styles[li]) > 0 {
			display = str(tree.Styles[li][0])
		}
		if display == "inline" && str(int64(nodes.NodeName[n])) != "IMG" {
			continue
		}
		if b, ok := box(tree.Bounds[li]); ok {
			links = append(links, Link{href[n], b})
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
		runs = append(runs, TextRun{string(utf16.Decode(units[start:end])), b})
		if href[n] != "" {
			links = append(links, Link{href[n], b})
		}
	}
	return links, runs, nil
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

// Text is the text drawn in the cells from one to another, read as a
// terminal reads a selection: the rest of the first row, the rows between,
// and the last row up to the second cell. A letter belongs to the cell its
// middle is in.
func (s Snapshot) Text(from, to Cell) string {
	if to.Row < from.Row || to.Row == from.Row && to.Col < from.Col {
		from, to = to, from
	}
	w := s.cellWidth()
	if w == 0 || s.Row == 0 {
		return ""
	}
	inside := func(x, y float64) bool {
		c := Cell{int(math.Floor(y / s.Row)), int(math.Floor(x / w))}
		after := c.Row > from.Row || c.Row == from.Row && c.Col >= from.Col
		before := c.Row < to.Row || c.Row == to.Row && c.Col <= to.Col
		return after && before
	}
	var out strings.Builder
	var last *TextRun
	for i := range s.Runs {
		run := &s.Runs[i]
		letters := []rune(run.Text)
		y := run.Y + run.H/2
		var picked strings.Builder
		for k, r := range letters {
			if inside(run.X+(float64(k)+0.5)*run.W/float64(len(letters)), y) {
				picked.WriteRune(r)
			}
		}
		if picked.Len() == 0 {
			continue
		}
		if last != nil {
			sameLine := math.Abs(last.Y+last.H/2-y) < math.Max(last.H, run.H)/2
			switch {
			case !sameLine:
				out.WriteString("\n")
			case run.X-(last.X+last.W) > 1 && !strings.HasSuffix(out.String(), " "):
				out.WriteString(" ")
			}
		}
		out.WriteString(picked.String())
		last = run
	}
	lines := strings.Split(out.String(), "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}
