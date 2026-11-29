package ui

import (
	"encoding/base64"
	"fmt"
	"image/color"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/hacke-rc/poste/internal/htmlmail"
)

// The original HTML view is a picture, but Chromium said where it drew each
// link and line of text. A click on a link opens it, the pointer turns into
// a hand over one, and a drag copies the text drawn in the dragged cells.

// selectionOverlay is the image, after the picture's tiles, that tints the
// dragged cells: one translucent pixel stretched over each row of them.
const selectionOverlay = 40

// pictureCell is the cell of the picture under a point of the screen.
func (m Model) pictureCell(x, y int) (htmlmail.Cell, bool) {
	if !m.html.original || m.html.content == "" || m.html.pictureRows == 0 || m.prefs.HideEmailAddresses || m.attachments.open {
		return htmlmail.Cell{}, false
	}
	top, left := m.readerBodyTop(), m.readerLeft()+3
	if y < top || y >= top+m.viewport.Height() || x < left || x >= left+m.viewport.Width() {
		return htmlmail.Cell{}, false
	}
	c := htmlmail.Cell{Row: y - top + m.viewport.YOffset() - m.html.pictureLine, Col: x - left + m.viewport.XOffset()}
	if c.Row < 0 || c.Row >= m.html.pictureRows || c.Col < 0 || c.Col >= m.html.picture.Columns {
		return htmlmail.Cell{}, false
	}
	return c, true
}

// pictureLinkAt is the link drawn under a point of the screen, or "".
func (m Model) pictureLinkAt(x, y int) string {
	if c, ok := m.pictureCell(x, y); ok {
		return m.html.picture.LinkAt(c)
	}
	return ""
}

// pictureScreen is where the picture's cells are on screen: the first
// column and row of cell (0, 0), which may be scrolled out of view.
func (m Model) pictureScreen() (left, top int) {
	return m.readerLeft() + 3 - m.viewport.XOffset(), m.readerBodyTop() + m.html.pictureLine - m.viewport.YOffset()
}

// pictureText is the text drawn between two points of the screen, which a
// drag may take past the picture's edges.
func (m Model) pictureText(a, b screenPoint) string {
	left, top := m.pictureScreen()
	cell := func(p screenPoint) htmlmail.Cell {
		return htmlmail.Cell{
			Row: max(0, min(m.html.pictureRows-1, p.y-top)),
			Col: max(0, min(m.html.picture.Columns-1, p.x-left)),
		}
	}
	return m.html.picture.Text(cell(a), cell(b))
}

// updatePointer turns the pointer into a hand over a link of the picture
// and back again elsewhere. Kitty, like other terminals that know OSC 22,
// keeps the shape until it is told another.
func (m *Model) updatePointer() tea.Cmd {
	want := "default"
	if m.pointerIn && m.pictureLinkAt(m.pointer.x, m.pointer.y) != "" {
		want = "pointer"
	}
	if want == m.pointerShape || m.pointerShape == "" && want == "default" || !kittyEnabled() {
		return nil
	}
	m.pointerShape = want
	return tea.Raw(ansi.SetPointerShape(want))
}

// pictureHighlight tints the cells a drag on the picture has covered.
func (m Model) pictureHighlight() tea.Cmd {
	if !kittyEnabled() {
		return nil
	}
	s := m.selection
	id := graphicsID + selectionOverlay
	tint := color.NRGBAModel.Convert(themeStyles().selectedBG).(color.NRGBA)
	tint.A = 0x80
	// Sending the pixel again removes every earlier row of the tint.
	var b strings.Builder
	fmt.Fprintf(&b, "\x1b_Ga=t,f=32,s=1,v=1,i=%d,q=2;%s\x1b\\", id, base64.StdEncoding.EncodeToString([]byte{tint.R, tint.G, tint.B, tint.A}))
	a, e := s.start, s.end
	if a.y > e.y || a.y == e.y && a.x > e.x {
		a, e = e, a
	}
	left, top := m.pictureScreen()
	right := left + m.html.picture.Columns
	viewLeft, viewTop := m.readerLeft()+3, m.readerBodyTop()
	viewRight, viewBottom := viewLeft+m.viewport.Width(), viewTop+m.viewport.Height()
	bottom := top + m.html.pictureRows
	for y := max(a.y, top, viewTop); y <= e.y && y < min(bottom, viewBottom); y++ {
		from, to := left, right
		if y == a.y {
			from = a.x
		}
		if y == e.y {
			to = e.x + 1
		}
		from, to = max(from, left, viewLeft), min(to, right, viewRight)
		if to <= from {
			continue
		}
		// Placed at the cell itself, above the picture, without moving the
		// cursor the frame is drawn with.
		fmt.Fprintf(&b, "\x1b7\x1b[%d;%dH\x1b_Ga=p,i=%d,p=%d,c=%d,r=1,z=1,C=1,q=2\x1b\\\x1b8", y+1, from+1, id, y+1, to-from)
	}
	return tea.Raw(b.String())
}

// clearPictureHighlight removes the tint.
func clearPictureHighlight() string {
	return fmt.Sprintf("\x1b_Ga=d,d=I,i=%d,q=2\x1b\\", graphicsID+selectionOverlay)
}
