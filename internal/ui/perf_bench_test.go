package ui

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"math/rand"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/hacke-rc/poste/internal/htmlmail"
	"github.com/hacke-rc/poste/internal/mailbox"
	"github.com/hacke-rc/poste/internal/terminaltext"
)

func benchFixture(b *testing.B) Model {
	b.Helper()
	b.Setenv("TERM", "xterm-kitty")
	b.Setenv("TMUX", "")
	b.Setenv("POSTE_NO_IMAGES", "")
	m := New(true)
	m.width, m.height = 160, 50
	f, err := m.service.Folders()
	if err != nil {
		b.Fatal(err)
	}
	m.folders = f
	p, err := m.service.List("INBOX", "", 50)
	if err != nil {
		b.Fatal(err)
	}
	m.messages = p.Messages
	m.total = p.Total
	m.busy = false
	m.focus = paneReader
	l, err := m.service.Read(context.Background(), "INBOX", m.messages[0])
	if err != nil {
		b.Fatal(err)
	}
	m.letter = &l
	m.updateBody()
	return m
}

func syntheticPNG(w, h int, seed int64) []byte {
	rng := rand.New(rand.NewSource(seed))
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	// Fill with semi-compressible bands + noise to resemble real rendered HTML / photos.
	for y := 0; y < h; y++ {
		off := y * img.Stride
		for x := 0; x < w; x++ {
			v := uint8((x + y) & 0xff)
			if (x^y)&7 == 0 {
				v ^= uint8(rng.Intn(64))
			}
			img.Pix[off+x*4+0] = v
			img.Pix[off+x*4+1] = uint8((y * 3) & 0xff)
			img.Pix[off+x*4+2] = uint8((x * 5) & 0xff)
			img.Pix[off+x*4+3] = 255
		}
	}
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	_ = enc.Encode(&buf, img)
	return buf.Bytes()
}

func syntheticJPEG(w, h int, seed int64) []byte {
	rng := rand.New(rand.NewSource(seed))
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		off := y * img.Stride
		for x := 0; x < w; x++ {
			img.Pix[off+x*4+0] = uint8((x + rng.Intn(8)) & 0xff)
			img.Pix[off+x*4+1] = uint8((y + rng.Intn(8)) & 0xff)
			img.Pix[off+x*4+2] = uint8(((x ^ y) + rng.Intn(8)) & 0xff)
			img.Pix[off+x*4+3] = 255
		}
	}
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85})
	return buf.Bytes()
}

func syntheticNewsletterHTML(sections int) string {
	var b strings.Builder
	b.WriteString(`<!doctype html><html><head><style>body{font:16px/1.5 sans-serif;background:#fff;color:#222}table{width:100%}</style></head><body>`)
	b.WriteString(`<table><tr><td><table role="presentation"><tr><td><h1>Weekly Engineering Digest</h1></td></tr></table></td></tr></table>`)
	for i := range sections {
		fmt.Fprintf(&b, `<div><div><table><tr><td><h2>Section %d: Deep Dive into Systems</h2>`, i+1)
		fmt.Fprintf(&b, `<p>This is a detailed paragraph discussing <strong>rendering pipelines</strong>, <em>terminal emulators</em>, and <a href="https://clicks.example.com/track/newsletter/section/%d?utm_source=email&utm_medium=digest&sig=%s">read the full article</a>.</p>`, i, strings.Repeat("abcdef0123", 12))
		fmt.Fprintf(&b, `<ul><li>First point with <a href="https://example.com/item/%d/a">link A</a> and <code>inline code</code></li><li>Second point with <small style="font-size:11px">fine print caption</small></li></ul>`, i)
		fmt.Fprintf(&b, `<table><tr><th>Metric</th><th>Before</th><th>After</th></tr><tr><td>Frame</td><td>45ms</td><td>1ms</td></tr><tr><td>Render</td><td>800ms</td><td>50ms</td></tr></table>`)
		b.WriteString(`</td></tr></table></div></div>`)
	}
	b.WriteString(`<blockquote><p>Previous quoted thread message with context.</p></blockquote></body></html>`)
	return b.String()
}

func makeOriginalHTMLModel(b *testing.B) Model {
	b.Helper()
	m := benchFixture(b)
	// Realistic 2-tile HiDPI HTML snapshot (~2.5-3.5 MB PNG total, 90 cols x 240 rows).
	tile1 := htmlmail.Tile{PNG: syntheticPNG(1000, 1800, 1), Rows: 120}
	tile2 := htmlmail.Tile{PNG: syntheticPNG(1000, 1800, 2), Rows: 120}
	snap := htmlmail.Snapshot{
		Tiles:     []htmlmail.Tile{tile1, tile2},
		Columns:   90,
		Width:     1000,
		Height:    3600,
		PageWidth: 900,
		Row:       20,
	}
	for i := range 200 {
		snap.Links = append(snap.Links, htmlmail.Link{
			URL: fmt.Sprintf("https://example.com/link/%d", i),
			Box: htmlmail.Box{X: 20, Y: float64(i * 22), W: 200, H: 18},
		})
	}
	img := placeSnapshot(snap, 1)
	if img.err != nil {
		b.Fatal(img.err)
	}
	m.html.original = true
	m.html.token = 1
	m.acceptHTML(htmlResult{
		token:       1,
		content:     img.content,
		protocol:    img.protocol,
		images:      "images shown",
		picture:     snap,
		pictureRows: 240,
	})
	return m
}

func simulateBubbleTeaFrame(scr *uv.TerminalRenderer, cellbuf *uv.ScreenBuffer, outBuf *bytes.Buffer, tw *terminaltext.Writer, view tea.View) {
	outBuf.Reset()
	cellbuf.Clear()
	uv.NewStyledString(view.Content).Draw(cellbuf, cellbuf.Bounds())
	scr.Render(cellbuf.RenderBuffer)
	_ = scr.Flush()
	_, _ = tw.Write(outBuf.Bytes())
}

func BenchmarkScrollOriginalHTMLViewOnly(b *testing.B) {
	m := makeOriginalHTMLModel(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if i%40 < 20 {
			m.viewport.ScrollDown(3)
		} else {
			m.viewport.ScrollUp(3)
		}
		_ = m.View()
	}
}

func BenchmarkScrollOriginalHTMLFullPipeline(b *testing.B) {
	m := makeOriginalHTMLModel(b)
	var outBuf bytes.Buffer
	scr := uv.NewTerminalRenderer(&outBuf, []string{"TERM=xterm-kitty"})
	scr.SetColorProfile(colorprofile.TrueColor)
	scr.SetFullscreen(true)
	scr.SetRelativeCursor(false)
	scr.Resize(m.width, m.height)
	cellbuf := uv.NewScreenBuffer(m.width, m.height)
	tw := terminaltext.NewWriter(io.Discard)
	// Warm up first frame.
	simulateBubbleTeaFrame(scr, &cellbuf, &outBuf, tw, m.View())

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if i%40 < 20 {
			m.viewport.ScrollDown(3)
		} else {
			m.viewport.ScrollUp(3)
		}
		simulateBubbleTeaFrame(scr, &cellbuf, &outBuf, tw, m.View())
	}
}

func BenchmarkScrollStyledHTMLWithImagesFullPipeline(b *testing.B) {
	m := benchFixture(b)
	l := *m.letter
	l.HTML = syntheticNewsletterHTML(25)
	l.HTMLKnown = true
	l.Attachments = []mailbox.Attachment{
		{Name: "photo1.jpg", Data: syntheticJPEG(1200, 900, 10)},
		{Name: "photo2.png", Data: syntheticPNG(800, 600, 11)},
		{Name: "photo3.jpg", Data: syntheticJPEG(1000, 750, 12)},
	}
	m.letter = &l
	m.updateBody()
	res := renderImageParts(l.Attachments, m.imageToken, max(10, m.readerWidth()-6))
	m.acceptImage(res)

	var outBuf bytes.Buffer
	scr := uv.NewTerminalRenderer(&outBuf, []string{"TERM=xterm-kitty"})
	scr.SetColorProfile(colorprofile.TrueColor)
	scr.SetFullscreen(true)
	scr.SetRelativeCursor(false)
	scr.Resize(m.width, m.height)
	cellbuf := uv.NewScreenBuffer(m.width, m.height)
	tw := terminaltext.NewWriter(io.Discard)
	simulateBubbleTeaFrame(scr, &cellbuf, &outBuf, tw, m.View())

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if i%40 < 20 {
			m.viewport.ScrollDown(3)
		} else {
			m.viewport.ScrollUp(3)
		}
		simulateBubbleTeaFrame(scr, &cellbuf, &outBuf, tw, m.View())
	}
}

func BenchmarkRenderStyledHTML(b *testing.B) {
	html := syntheticNewsletterHTML(30)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = renderStyledHTML(html, 90, false, false)
	}
}

func BenchmarkRenderImagePartsUncached(b *testing.B) {
	parts := []mailbox.Attachment{
		{Name: "photo1.jpg", Data: syntheticJPEG(1600, 1200, 21)},
		{Name: "photo2.png", Data: syntheticPNG(1200, 900, 22)},
		{Name: "photo3.jpg", Data: syntheticJPEG(1920, 1080, 23)},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		renderedImages.mu.Lock()
		renderedImages.entries = nil
		renderedImages.order = nil
		renderedImages.bytes = 0
		renderedImages.mu.Unlock()
		res := renderImageParts(parts, i, 90)
		if res.err != nil {
			b.Fatal(res.err)
		}
	}
}

func BenchmarkRenderImagePartsCached(b *testing.B) {
	parts := []mailbox.Attachment{
		{Name: "photo1.jpg", Data: syntheticJPEG(1600, 1200, 21)},
		{Name: "photo2.png", Data: syntheticPNG(1200, 900, 22)},
		{Name: "photo3.jpg", Data: syntheticJPEG(1920, 1080, 23)},
	}
	// Warm up cache.
	_ = renderImageParts(parts, 0, 90)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res := renderImageParts(parts, i, 90)
		if res.err != nil {
			b.Fatal(res.err)
		}
	}
}

func BenchmarkInlineRemoteImagesCached(b *testing.B) {
	b.Setenv("XDG_CACHE_HOME", b.TempDir())
	store, err := mailbox.OpenStore("bench@example.com")
	if err != nil {
		b.Fatal(err)
	}
	var html strings.Builder
	html.WriteString("<body>")
	var cached []mailbox.RemoteImage
	for i := range 10 {
		u := fmt.Sprintf("https://cdn.example.com/img-%d.png", i)
		fmt.Fprintf(&html, `<img src="%s" width="600">`, u)
		cached = append(cached, mailbox.RemoteImage{
			URL:         u,
			ContentType: "image/png",
			Data:        syntheticPNG(800, 600, int64(100+i)),
			Saved:       time.Now(),
		})
	}
	html.WriteString("</body>")
	letter := mailbox.Letter{
		Message: mailbox.Message{UID: 42, MessageID: "<bench@example.com>"},
		HTML:    html.String(),
	}
	store.SaveRemoteImages("INBOX", letter.Message, cached)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = inlineRemoteImages(ctx, letter, store, "INBOX")
	}
}

func BenchmarkPlaceSnapshot(b *testing.B) {
	tile1 := htmlmail.Tile{PNG: syntheticPNG(1000, 1800, 31), Rows: 120}
	tile2 := htmlmail.Tile{PNG: syntheticPNG(1000, 1800, 32), Rows: 120}
	snap := htmlmail.Snapshot{Tiles: []htmlmail.Tile{tile1, tile2}, Columns: 90, Width: 1000, Height: 3600}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res := placeSnapshot(snap, i)
		if res.err != nil {
			b.Fatal(res.err)
		}
	}
}

func BenchmarkTerminaltextWriterPlaceholderFrame(b *testing.B) {
	// Measure Writer.Write on a typical scroll frame's diff output (40 rows of 90 Kitty placeholders).
	_, lines, err := placePicture(syntheticPNG(900, 800, 41), graphicsID, 90, 40)
	if err != nil {
		b.Fatal(err)
	}
	payload := []byte(strings.Join(lines, "\r\n"))
	tw := terminaltext.NewWriter(io.Discard)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = tw.Write(payload)
	}
}

func BenchmarkTerminaltextWriterGraphicsUpload(b *testing.B) {
	proto, _, err := placePicture(syntheticPNG(1000, 1800, 42), graphicsID, 90, 120)
	if err != nil {
		b.Fatal(err)
	}
	payload := []byte(proto)
	tw := terminaltext.NewWriter(io.Discard)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = tw.Write(payload)
	}
}

// Keep unused import check happy if color isn't needed elsewhere.
var _ color.Color
