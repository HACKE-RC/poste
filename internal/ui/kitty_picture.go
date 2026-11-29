package ui

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"strings"

	"github.com/hacke-rc/poste/internal/htmlmail"
)

// cellAspect is how many times taller than wide a cell of the terminal is, or
// zero when the terminal does not say.
func cellAspect() float64 {
	if width, height, ok := terminalCell(); ok {
		return float64(height) / float64(width)
	}
	return 0
}

// cellScale is how many screen pixels a cell has for each of the ten page
// pixels the original HTML view lays out across it, rounded up so the
// picture is never stretched, or one when the terminal does not say.
func cellScale() int {
	if width, _, ok := terminalCell(); ok {
		return (width + 9) / 10
	}
	return 1
}

// placeholderCell stands for one cell of an image in the text. The three
// marks after it tell Kitty which: the cell's row, its column, and the high
// byte of the image's number. The rest of the number is the text's colour.
const placeholderCell = '\U0010eeee'

// placeholderNumbers are the marks that count rows and columns, in order:
// Kitty's gen/rowcolumn-diacritics.txt.
var placeholderNumbers = [...]rune{
	0x0305, 0x030D, 0x030E, 0x0310, 0x0312, 0x033D, 0x033E, 0x033F, 0x0346, 0x034A, 0x034B, 0x034C,
	0x0350, 0x0351, 0x0352, 0x0357, 0x035B, 0x0363, 0x0364, 0x0365, 0x0366, 0x0367, 0x0368, 0x0369,
	0x036A, 0x036B, 0x036C, 0x036D, 0x036E, 0x036F, 0x0483, 0x0484, 0x0485, 0x0486, 0x0487, 0x0592,
	0x0593, 0x0594, 0x0595, 0x0597, 0x0598, 0x0599, 0x059C, 0x059D, 0x059E, 0x059F, 0x05A0, 0x05A1,
	0x05A8, 0x05A9, 0x05AB, 0x05AC, 0x05AF, 0x05C4, 0x0610, 0x0611, 0x0612, 0x0613, 0x0614, 0x0615,
	0x0616, 0x0617, 0x0657, 0x0658, 0x0659, 0x065A, 0x065B, 0x065D, 0x065E, 0x06D6, 0x06D7, 0x06D8,
	0x06D9, 0x06DA, 0x06DB, 0x06DC, 0x06DF, 0x06E0, 0x06E1, 0x06E2, 0x06E4, 0x06E7, 0x06E8, 0x06EB,
	0x06EC, 0x0730, 0x0732, 0x0733, 0x0735, 0x0736, 0x073A, 0x073D, 0x073F, 0x0740, 0x0741, 0x0743,
	0x0745, 0x0747, 0x0749, 0x074A, 0x07EB, 0x07EC, 0x07ED, 0x07EE, 0x07EF, 0x07F0, 0x07F1, 0x07F3,
	0x0816, 0x0817, 0x0818, 0x0819, 0x081B, 0x081C, 0x081D, 0x081E, 0x081F, 0x0820, 0x0821, 0x0822,
	0x0823, 0x0825, 0x0826, 0x0827, 0x0829, 0x082A, 0x082B, 0x082C, 0x082D, 0x0951, 0x0953, 0x0954,
	0x0F82, 0x0F83, 0x0F86, 0x0F87, 0x135D, 0x135E, 0x135F, 0x17DD, 0x193A, 0x1A17, 0x1A75, 0x1A76,
	0x1A77, 0x1A78, 0x1A79, 0x1A7A, 0x1A7B, 0x1A7C, 0x1B6B, 0x1B6D, 0x1B6E, 0x1B6F, 0x1B70, 0x1B71,
	0x1B72, 0x1B73, 0x1CD0, 0x1CD1, 0x1CD2, 0x1CDA, 0x1CDB, 0x1CE0, 0x1DC0, 0x1DC1, 0x1DC3, 0x1DC4,
	0x1DC5, 0x1DC6, 0x1DC7, 0x1DC8, 0x1DC9, 0x1DCB, 0x1DCC, 0x1DD1, 0x1DD2, 0x1DD3, 0x1DD4, 0x1DD5,
	0x1DD6, 0x1DD7, 0x1DD8, 0x1DD9, 0x1DDA, 0x1DDB, 0x1DDC, 0x1DDD, 0x1DDE, 0x1DDF, 0x1DE0, 0x1DE1,
	0x1DE2, 0x1DE3, 0x1DE4, 0x1DE5, 0x1DE6, 0x1DFE, 0x20D0, 0x20D1, 0x20D4, 0x20D5, 0x20D6, 0x20D7,
	0x20DB, 0x20DC, 0x20E1, 0x20E7, 0x20E9, 0x20F0, 0x2CEF, 0x2CF0, 0x2CF1, 0x2DE0, 0x2DE1, 0x2DE2,
	0x2DE3, 0x2DE4, 0x2DE5, 0x2DE6, 0x2DE7, 0x2DE8, 0x2DE9, 0x2DEA, 0x2DEB, 0x2DEC, 0x2DED, 0x2DEE,
	0x2DEF, 0x2DF0, 0x2DF1, 0x2DF2, 0x2DF3, 0x2DF4, 0x2DF5, 0x2DF6, 0x2DF7, 0x2DF8, 0x2DF9, 0x2DFA,
	0x2DFB, 0x2DFC, 0x2DFD, 0x2DFE, 0x2DFF, 0xA66F, 0xA67C, 0xA67D, 0xA6F0, 0xA6F1, 0xA8E0, 0xA8E1,
	0xA8E2, 0xA8E3, 0xA8E4, 0xA8E5, 0xA8E6, 0xA8E7, 0xA8E8, 0xA8E9, 0xA8EA, 0xA8EB, 0xA8EC, 0xA8ED,
	0xA8EE, 0xA8EF, 0xA8F0, 0xA8F1, 0xAAB0, 0xAAB2, 0xAAB3, 0xAAB7, 0xAAB8, 0xAABE, 0xAABF, 0xAAC1,
	0xFE20, 0xFE21, 0xFE22, 0xFE23, 0xFE24, 0xFE25, 0xFE26, 0x10A0F, 0x10A38, 0x1D185, 0x1D186, 0x1D187,
	0x1D188, 0x1D189, 0x1D1AA, 0x1D1AB, 0x1D1AC, 0x1D1AD, 0x1D242, 0x1D243, 0x1D244,
}

var (
	placeholderCellUTF8    = string(placeholderCell)
	placeholderNumbersUTF8 [len(placeholderNumbers)]string
)

func init() {
	for i, r := range placeholderNumbers {
		placeholderNumbersUTF8[i] = string(r)
	}
}

// pictureChunk is how much of an encoded picture goes in one command. kitten
// sends as much. pictureRawChunk is the exact number of input bytes that
// base64-encodes to pictureChunk bytes (131072 / 4 * 3 = 98304).
const (
	pictureChunk    = 131072
	pictureRawChunk = pictureChunk / 4 * 3
)

// placePicture returns what shows a PNG in a box of cols by rows cells, as
// kitten icat writes it: the commands that send the picture to Kitty as image
// id and place it, and the rows of cells that stand for it in the text. Kitty
// fits the picture to the box, keeping its proportions.
//
// kitten sizes the box itself, from a cell of whole pixels, and takes 30 to
// 170 ms to start and to copy a picture through. The original design of a
// mail knows its box: its tiles are cut to whole rows of the terminal's real
// cells, which are rarely exactly twice as tall as wide.
func placePicture(picture []byte, id uint32, cols, rows int) (protocol string, lines []string, err error) {
	size, _, err := image.DecodeConfig(bytes.NewReader(picture))
	if err != nil {
		return "", nil, fmt.Errorf("unsupported image")
	}
	return placePictureSized(picture, id, cols, rows, size.Width, size.Height)
}

func appendPictureProtocol(command *strings.Builder, chunkBuf []byte, picture []byte, id uint32, cols, rows, pixelWidth, pixelHeight int) {
	remaining := picture
	for first := true; first || len(remaining) > 0; first = false {
		take := min(len(remaining), pictureRawChunk)
		raw := remaining[:take]
		remaining = remaining[take:]
		encLen := base64.RawStdEncoding.EncodedLen(len(raw))
		base64.RawStdEncoding.Encode(chunkBuf[:encLen], raw)
		command.WriteString("\x1b_Ga=T,q=2")
		if first {
			command.WriteString(",f=100")
		}
		if len(remaining) > 0 {
			command.WriteString(",m=1")
		}
		if first {
			fmt.Fprintf(command, ",U=1,s=%d,v=%d,c=%d,r=%d,i=%d", pixelWidth, pixelHeight, cols, rows, id)
		}
		command.WriteByte(';')
		command.Write(chunkBuf[:encLen])
		command.WriteString("\x1b\\")
	}
}

func buildPlaceholderLines(id uint32, cols, rows int) []string {
	// Each row carries its own color so viewport scrolling preserves the image ID.
	color := fmt.Sprintf("\x1b[38;2;%d;%d;%dm", (id>>16)&255, (id>>8)&255, id&255)
	high := placeholderNumbersUTF8[id>>24]
	lines := make([]string, rows)
	rowCap := len(color) + cols*14 + 5
	for y := range lines {
		var row strings.Builder
		row.Grow(rowCap)
		row.WriteString(color)
		rowMark := placeholderNumbersUTF8[y]
		for x := range cols {
			row.WriteString(placeholderCellUTF8)
			row.WriteString(rowMark)
			row.WriteString(placeholderNumbersUTF8[x])
			row.WriteString(high)
		}
		row.WriteString("\x1b[39m")
		lines[y] = row.String()
	}
	return lines
}

// The caller can reuse already decoded dimensions instead of decoding the
// header again after scaling or validating an attachment.
func placePictureSized(picture []byte, id uint32, cols, rows, pixelWidth, pixelHeight int) (protocol string, lines []string, err error) {
	// kitten stops one short of the last number, and so does this.
	if most := len(placeholderNumbers) - 1; cols < 1 || rows < 1 || cols > most || rows > most {
		return "", nil, fmt.Errorf("image does not fit a Kitty preview")
	}
	encLen := base64.RawStdEncoding.EncodedLen(len(picture))
	var command strings.Builder
	command.Grow(encLen + encLen/pictureChunk*20 + 128)
	chunkBuf := make([]byte, min(pictureChunk, max(4, encLen)))
	appendPictureProtocol(&command, chunkBuf, picture, id, cols, rows, pixelWidth, pixelHeight)
	return command.String(), buildPlaceholderLines(id, cols, rows), nil
}

// placeSnapshot shows the tiles of a mail's original design one under the
// other, as one picture.
func placeSnapshot(snap htmlmail.Snapshot, token int) imageResult {
	most := len(placeholderNumbers) - 1
	if snap.Columns < 1 || snap.Columns > most {
		return imageResult{token: token, protocol: ClearImages(), err: fmt.Errorf("image does not fit a Kitty preview")}
	}
	type tileMeta struct {
		w, h int
	}
	metas := make([]tileMeta, len(snap.Tiles))
	clear := ClearImages()
	totalProto := len(clear)
	totalRows := 0
	maxEncChunk := 4
	for i, tile := range snap.Tiles {
		if tile.Rows < 1 || tile.Rows > most {
			return imageResult{token: token, protocol: clear, err: fmt.Errorf("image does not fit a Kitty preview")}
		}
		size, _, err := image.DecodeConfig(bytes.NewReader(tile.PNG))
		if err != nil {
			return imageResult{token: token, protocol: clear, err: fmt.Errorf("unsupported image")}
		}
		metas[i] = tileMeta{w: size.Width, h: size.Height}
		encLen := base64.RawStdEncoding.EncodedLen(len(tile.PNG))
		totalProto += encLen + encLen/pictureChunk*20 + 128
		totalRows += tile.Rows
		if encLen > maxEncChunk {
			maxEncChunk = min(pictureChunk, encLen)
		}
	}
	var protocol strings.Builder
	protocol.Grow(totalProto)
	protocol.WriteString(clear)
	chunkBuf := make([]byte, maxEncChunk)
	var content strings.Builder
	content.Grow(2 + totalRows*(snap.Columns*14+30))
	content.WriteString("\n\n")
	firstRow := true
	for i, tile := range snap.Tiles {
		id := graphicsID + uint32(i)
		appendPictureProtocol(&protocol, chunkBuf, tile.PNG, id, snap.Columns, tile.Rows, metas[i].w, metas[i].h)
		color := fmt.Sprintf("\x1b[38;2;%d;%d;%dm", (id>>16)&255, (id>>8)&255, id&255)
		high := placeholderNumbersUTF8[id>>24]
		for y := range tile.Rows {
			if !firstRow {
				content.WriteByte('\n')
			}
			firstRow = false
			content.WriteString(color)
			rowMark := placeholderNumbersUTF8[y]
			for x := range snap.Columns {
				content.WriteString(placeholderCellUTF8)
				content.WriteString(rowMark)
				content.WriteString(placeholderNumbersUTF8[x])
				content.WriteString(high)
			}
			content.WriteString("\x1b[39m")
		}
	}
	return imageResult{token: token, protocol: protocol.String(), content: content.String()}
}
