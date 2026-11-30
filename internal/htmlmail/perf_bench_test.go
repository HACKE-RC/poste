package htmlmail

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
	"time"

	"github.com/hacke-rc/poste/internal/mailbox"
)

func synthNewsletterWithImages() mailbox.Letter {
	rng := rand.New(rand.NewSource(7))
	var atts []mailbox.Attachment
	var body strings.Builder
	body.WriteString(`<!doctype html><html><head><style>body{font:18px/1.5 sans-serif;background:#fff;color:#222}table{width:100%;border-collapse:collapse}td{padding:8px}</style></head><body>`)
	for i := range 6 {
		img := image.NewNRGBA(image.Rect(0, 0, 800, 450))
		for y := 0; y < 450; y++ {
			off := y * img.Stride
			for x := 0; x < 800; x++ {
				img.Pix[off+x*4+0] = uint8((x + i*31 + rng.Intn(4)) & 0xff)
				img.Pix[off+x*4+1] = uint8((y + i*17) & 0xff)
				img.Pix[off+x*4+2] = uint8((x ^ y) & 0xff)
				img.Pix[off+x*4+3] = 255
			}
		}
		var buf bytes.Buffer
		enc := png.Encoder{CompressionLevel: png.BestSpeed}
		_ = enc.Encode(&buf, img)
		cid := fmt.Sprintf("img-%d", i)
		atts = append(atts, mailbox.Attachment{ContentID: cid, ContentType: "image/png", Data: buf.Bytes()})
		fmt.Fprintf(&body, `<div><h2>Story %d</h2><p><a href="https://example.com/story/%d">Read more about this topic</a> with rich copy and details.</p><img src="cid:%s" width="600" height="337"></div>`, i+1, i+1, cid)
	}
	body.WriteString(`</body></html>`)
	return mailbox.Letter{HTML: body.String(), Attachments: atts}
}

func BenchmarkDocumentSanitize(b *testing.B) {
	letter := synthNewsletterWithImages()
	colors := Colors{Background: "#181b20", Foreground: "#e6e1d6"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Document(letter, false, colors); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkChromiumRenderWarm(b *testing.B) {
	if _, err := exec.LookPath("chromium"); err != nil {
		b.Skip("chromium unavailable")
	}
	letter := synthNewsletterWithImages()
	cells := Cells{Columns: 90, Aspect: 2.0, Scale: 2}
	colors := Colors{Background: "#181b20", Foreground: "#e6e1d6"}
	r := &Renderer{}
	defer r.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if _, err := r.Render(ctx, letter, cells, false, colors); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		l := letter
		l.HTML = strings.Replace(letter.HTML, "Story 1", fmt.Sprintf("Story %d", i+100), 1)
		if _, err := r.Render(ctx, l, cells, false, colors); err != nil {
			b.Fatal(err)
		}
	}
}

// Keep this probe small: one embedded image and one screenshot tile, so browser
// startup, isolated-page setup and cache hits can be compared in seconds.
func BenchmarkChromiumRenderSmall(b *testing.B) {
	if _, err := exec.LookPath("chromium"); err != nil {
		b.Skip("chromium unavailable")
	}
	img := image.NewNRGBA(image.Rect(0, 0, 64, 32))
	for y := range 32 {
		for x := range 64 {
			img.Pix[y*img.Stride+x*4+0] = uint8(x * 4)
			img.Pix[y*img.Stride+x*4+1] = uint8(y * 8)
			img.Pix[y*img.Stride+x*4+3] = 255
		}
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, img); err != nil {
		b.Fatal(err)
	}
	letter := mailbox.Letter{
		HTML: `<p><a href="https://example.com">Small preview</a></p><img src="cid:small" width="64" height="32">`,
		Attachments: []mailbox.Attachment{{
			ContentID: "small", ContentType: "image/png", Data: encoded.Bytes(),
		}},
	}
	cells := Cells{Columns: 60, Aspect: 2, Scale: 2}
	colors := Colors{Background: "#181b20", Foreground: "#e6e1d6"}
	for _, mode := range []string{"Cold", "WarmUncached", "Cached"} {
		b.Run(mode, func(b *testing.B) {
			r := &Renderer{}
			defer func() { r.Close() }()
			ctx := context.Background()
			if mode != "Cold" {
				if _, err := r.Render(ctx, letter, cells, false, colors); err != nil {
					b.Fatal(err)
				}
				r.mu.Lock()
				spare := r.spare
				r.mu.Unlock()
				if spare != nil {
					<-spare.ready
				}
			}
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				if mode == "WarmUncached" {
					r.remembered.Lock()
					clear(r.cache)
					r.order = r.order[:0]
					r.bytes = 0
					r.remembered.Unlock()
				}
				if _, err := r.Render(ctx, letter, cells, false, colors); err != nil {
					b.Fatal(err)
				}
				if mode == "Cold" {
					b.StopTimer()
					r.Close()
					r = &Renderer{}
					b.StartTimer()
				}
			}
			b.StopTimer()
		})
	}
}
