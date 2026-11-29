package ui

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"fmt"
	"image/color"
	"math"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/hacke-rc/poste/internal/htmlmail"
)

// The original HTML view is a picture, but Chromium said where it drew each
// link and line of text. A click on a link opens it, the pointer turns into
// a hand over one, and a drag or multi-click highlights and copies the exact
// text boxes drawn under it.

// selectionOverlay is the image, after the picture's tiles, that tints the
// selected text boxes above the picture.
const selectionOverlay = 40

// maxSelectionOverlayDim caps the pixel resolution of the translucent RGBA
// overlay buffer so even full-screen selections stay fast and tiny in memory.
const maxSelectionOverlayDim = 600.0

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

// pictureSelection is the text and tight highlight boxes drawn between two
// points of the screen, which a drag may take past the picture's edges.
func (m Model) pictureSelection(a, b screenPoint) htmlmail.Selection {
	if m.html.pictureRows == 0 || m.html.picture.Columns == 0 {
		return htmlmail.Selection{}
	}
	left, top := m.pictureScreen()
	cell := func(p screenPoint) htmlmail.Cell {
		return htmlmail.Cell{
			Row: max(0, min(m.html.pictureRows-1, p.y-top)),
			Col: max(0, min(m.html.picture.Columns-1, p.x-left)),
		}
	}
	return m.html.picture.Select(cell(a), cell(b))
}

// pictureText is the text drawn between two points of the screen.
func (m Model) pictureText(a, b screenPoint) string {
	return m.pictureSelection(a, b).Text
}

// currentPictureSelection returns the active picture selection, preserving
// word/line selections created by double/triple click until the drag moves.
func (m Model) currentPictureSelection() htmlmail.Selection {
	if m.selection.fixed {
		return m.selection.pictureSel
	}
	return m.pictureSelection(m.selection.start, m.selection.end)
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

// pictureHighlight paints a pixel-accurate translucent overlay covering only
// the selected text boxes visible in the reader viewport.
func (m *Model) pictureHighlight() tea.Cmd {
	if !kittyEnabled() {
		return nil
	}
	snap := m.html.picture
	if snap.Columns <= 0 || snap.PageWidth <= 0 || snap.Row <= 0 || m.html.pictureRows <= 0 {
		return m.clearOverlayIfShown()
	}
	cw := snap.PageWidth / float64(snap.Columns)
	rh := snap.Row
	left, top := m.pictureScreen()
	viewLeft, viewTop := m.readerLeft()+3, m.readerBodyTop()
	viewRight, viewBottom := viewLeft+m.viewport.Width(), viewTop+m.viewport.Height()
	visLeftCol := max(left, viewLeft)
	visRightCol := min(left+snap.Columns, viewRight)
	visTopRow := max(top, viewTop)
	visBottomRow := min(top+m.html.pictureRows, viewBottom)
	if visRightCol <= visLeftCol || visBottomRow <= visTopRow {
		m.selection.lastOverlay = nil
		return m.clearOverlayIfShown()
	}
	visMinX := float64(visLeftCol-left) * cw
	visMaxX := float64(visRightCol-left) * cw
	visMinY := float64(visTopRow-top) * rh
	visMaxY := float64(visBottomRow-top) * rh

	sel := m.currentPictureSelection()
	clipped := make([]htmlmail.Box, 0, len(sel.Boxes))
	for _, b := range sel.Boxes {
		x0 := math.Max(b.X, visMinX)
		y0 := math.Max(b.Y, visMinY)
		x1 := math.Min(b.X+b.W, visMaxX)
		y1 := math.Min(b.Y+b.H, visMaxY)
		if x1 > x0 && y1 > y0 {
			clipped = append(clipped, htmlmail.Box{X: x0, Y: y0, W: x1 - x0, H: y1 - y0})
		}
	}
	if sameOverlayBoxes(clipped, m.selection.lastOverlay) {
		return nil
	}
	m.selection.lastOverlay = clipped
	if len(clipped) == 0 {
		return m.clearOverlayIfShown()
	}

	minX, minY := clipped[0].X, clipped[0].Y
	maxX, maxY := clipped[0].X+clipped[0].W, clipped[0].Y+clipped[0].H
	for _, b := range clipped[1:] {
		if b.X < minX {
			minX = b.X
		}
		if b.Y < minY {
			minY = b.Y
		}
		if b.X+b.W > maxX {
			maxX = b.X + b.W
		}
		if b.Y+b.H > maxY {
			maxY = b.Y + b.H
		}
	}

	picMinCol := max(visLeftCol-left, int(math.Floor(minX/cw)))
	picMaxCol := min(visRightCol-left, int(math.Ceil(maxX/cw)))
	picMinRow := max(visTopRow-top, int(math.Floor(minY/rh)))
	picMaxRow := min(visBottomRow-top, int(math.Ceil(maxY/rh)))
	spanCols := picMaxCol - picMinCol
	spanRows := picMaxRow - picMinRow
	if spanCols <= 0 || spanRows <= 0 {
		m.selection.lastOverlay = nil
		return m.clearOverlayIfShown()
	}

	originX := float64(picMinCol) * cw
	originY := float64(picMinRow) * rh
	boxW := float64(spanCols) * cw
	boxH := float64(spanRows) * rh
	scale := 1.0
	if maxDim := math.Max(boxW, boxH); maxDim > maxSelectionOverlayDim {
		scale = maxSelectionOverlayDim / maxDim
	}
	imgW := max(1, int(math.Round(boxW*scale)))
	imgH := max(1, int(math.Round(boxH*scale)))
	rgba := make([]byte, imgW*imgH*4)

	tint := color.NRGBAModel.Convert(themeStyles().sage).(color.NRGBA)
	tint.A = 0x58
	fillRow := make([]byte, imgW*4)
	for x := 0; x < len(fillRow); x += 4 {
		fillRow[x] = tint.R
		fillRow[x+1] = tint.G
		fillRow[x+2] = tint.B
		fillRow[x+3] = tint.A
	}
	stride := imgW * 4
	for _, b := range clipped {
		x0 := max(0, min(imgW, int(math.Floor((b.X-originX)*scale))))
		x1 := max(0, min(imgW, int(math.Ceil((b.X+b.W-originX)*scale))))
		y0 := max(0, min(imgH, int(math.Floor((b.Y-originY)*scale))))
		y1 := max(0, min(imgH, int(math.Ceil((b.Y+b.H-originY)*scale))))
		if x1 <= x0 {
			x1 = min(imgW, x0+1)
		}
		if y1 <= y0 {
			y1 = min(imgH, y0+1)
		}
		segLen := (x1 - x0) * 4
		src := fillRow[:segLen]
		for y := y0; y < y1; y++ {
			off := y*stride + x0*4
			copy(rgba[off:off+segLen], src)
		}
	}

	var zbuf bytes.Buffer
	zw, err := zlib.NewWriterLevel(&zbuf, zlib.BestSpeed)
	if err != nil {
		return nil
	}
	if _, err := zw.Write(rgba); err != nil {
		_ = zw.Close()
		return nil
	}
	if err := zw.Close(); err != nil {
		return nil
	}

	id := graphicsID + selectionOverlay
	screenCol := left + picMinCol
	screenRow := top + picMinRow
	raw := zbuf.Bytes()
	var out strings.Builder
	fmt.Fprintf(&out, "\x1b7\x1b[%d;%dH", screenRow+1, screenCol+1)
	for first := true; first || len(raw) > 0; first = false {
		take := min(len(raw), pictureRawChunk)
		chunk := raw[:take]
		raw = raw[take:]
		enc := base64.StdEncoding.EncodeToString(chunk)
		if first {
			fmt.Fprintf(&out, "\x1b_Ga=T,f=32,o=z,s=%d,v=%d,i=%d,p=1,c=%d,r=%d,z=1,C=1,q=2", imgW, imgH, id, spanCols, spanRows)
			if len(raw) > 0 {
				out.WriteString(",m=1")
			}
			out.WriteByte(';')
		} else if len(raw) > 0 {
			out.WriteString("\x1b_Gm=1,q=2;")
		} else {
			out.WriteString("\x1b_Gm=0,q=2;")
		}
		out.WriteString(enc)
		out.WriteString("\x1b\\")
	}
	out.WriteString("\x1b8")
	if m.graphics != nil {
		m.graphics.hasSelectionOverlay = true
	}
	return tea.Raw(out.String())
}

func (m *Model) clearOverlayIfShown() tea.Cmd {
	if m.graphics != nil && m.graphics.hasSelectionOverlay {
		m.graphics.hasSelectionOverlay = false
		return tea.Raw(clearPictureHighlight())
	}
	return nil
}

func sameOverlayBoxes(a, b []htmlmail.Box) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if math.Abs(a[i].X-b[i].X) > 0.25 ||
			math.Abs(a[i].Y-b[i].Y) > 0.25 ||
			math.Abs(a[i].W-b[i].W) > 0.25 ||
			math.Abs(a[i].H-b[i].H) > 0.25 {
			return false
		}
	}
	return true
}

// clearPictureHighlight removes the tint.
func clearPictureHighlight() string {
	return fmt.Sprintf("\x1b_Ga=d,d=I,i=%d,q=2\x1b\\", graphicsID+selectionOverlay)
}
