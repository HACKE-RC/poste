package ui

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os/exec"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/htmlmail"
	"github.com/hacke-rc/poste/internal/mailbox"
)

func TestOriginalHTMLAppearsBeforeSlowImagesAndThenShowsThem(t *testing.T) {
	if _, err := exec.LookPath("chromium"); err != nil {
		t.Skip("Chromium unavailable")
	}
	t.Setenv("TERM", "xterm-ghostty")
	t.Setenv("TMUX", "")
	t.Setenv("POSTE_NO_IMAGES", "")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	renderer := &htmlmail.Renderer{}
	defer renderer.Close()
	work := htmlRender{
		token: 7, renderer: renderer,
		letter: mailbox.Letter{HTML: `<p><a href="https://example.com/read">Read this now</a></p><img width="40" height="30" src="https://cdn.example.com/slow.png">`},
		cells:  htmlmail.Cells{Columns: 60, Aspect: 2},
		colors: htmlmail.Colors{Background: "#181b20", Foreground: "#e6e1d6"},
	}
	work.key = htmlPreviewKey(work.letter, work.cells, work.folded, work.colors)
	images := make(chan htmlImages, 1)
	started := time.Now()
	// No image completion is sent until the first picture has been accepted.
	// This catches waiting for remote images without a timing assertion.
	first := work.awaitImages(ctx, cancel, images, nil, "INBOX")
	t.Logf("cold first HTML while image is blocked: %s", time.Since(started))
	if first.err != nil || first.next == nil || first.picture.Text(htmlmail.Cell{}, htmlmail.Cell{Row: 20, Col: 59}) != "Read this now" {
		t.Fatalf("HTML did not arrive ahead of images: %v, continuation=%v, runs=%+v", first.err, first.next != nil, first.picture.Runs)
	}
	if _, ok := placedHTML.get(work.key); ok {
		t.Fatal("incomplete HTML was cached as complete")
	}
	m := fixture(t)
	m.html.original, m.html.token = true, work.token
	next := m.acceptHTML(first)
	if next == nil || !m.html.loading || !strings.Contains(m.status, "loading images") {
		t.Fatal("first HTML did not retain its image continuation")
	}
	picture := image.NewNRGBA(image.Rect(0, 0, 40, 30))
	pink := color.NRGBA{R: 213, G: 17, B: 133, A: 255}
	for y := range 30 {
		for x := range 40 {
			picture.SetNRGBA(x, y, pink)
		}
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, picture); err != nil {
		t.Fatal(err)
	}
	loaded := work.letter
	loaded.HTML = strings.Replace(loaded.HTML, "https://cdn.example.com/slow.png", "cid:loaded", 1)
	loaded.Attachments = []mailbox.Attachment{{ContentID: "loaded", ContentType: "image/png", Data: encoded.Bytes()}}
	images <- htmlImages{letter: loaded}
	finished := first.next().(htmlResult)
	if finished.err != nil || finished.next != nil {
		t.Fatalf("completed HTML: %v, continuation=%v", finished.err, finished.next != nil)
	}
	// Decode the actual terminal upload, not merely a changed payload length.
	var pngBytes []byte
	for _, command := range strings.Split(finished.protocol, "\x1b_G")[1:] {
		_, data, ok := strings.Cut(command, ";")
		if !ok {
			continue // delete commands carry no image
		}
		data, _, _ = strings.Cut(data, "\x1b\\")
		chunk, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(data, "="))
		if err != nil {
			t.Fatal(err)
		}
		pngBytes = append(pngBytes, chunk...)
	}
	rendered, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for y := range rendered.Bounds().Dy() {
		for x := range rendered.Bounds().Dx() {
			if color.NRGBAModel.Convert(rendered.At(x, y)).(color.NRGBA) == pink {
				found = true
				break
			}
		}
		if found {
			break
		}
	}
	if !found || len(finished.picture.Links) != 1 || finished.picture.Links[0].URL != "https://example.com/read" {
		t.Fatalf("completed picture lost image or link: image=%v links=%+v", found, finished.picture.Links)
	}
	m.acceptHTML(finished)
	if m.html.loading || !m.html.original || m.imageProtocol != finished.protocol {
		t.Fatal("finished images were not displayed")
	}
	if cached, ok := placedHTML.get(work.key); !ok || cached.next != nil || cached.protocol != finished.protocol {
		t.Fatal("completed HTML was not reusable without another download")
	}
}

func TestHTMLImageCompletionKeepsScrollAndRejectsOldMessage(t *testing.T) {
	t.Setenv("TERM", "xterm-ghostty")
	t.Setenv("TMUX", "")
	t.Setenv("POSTE_NO_IMAGES", "")
	m := fixture(t)
	m.html.original, m.html.token = true, 4
	pending := htmlResult{token: 4, content: strings.Repeat("reading\n", 100), next: func() tea.Msg { return nil }}
	m.acceptHTML(pending)
	m.viewport.SetYOffset(9)
	final := htmlResult{token: 4, content: strings.Repeat("with images\n", 100), protocol: "finished image"}
	m.acceptHTML(final)
	if m.html.loading || m.viewport.YOffset() != 9 || !strings.Contains(m.viewport.View(), "with images") {
		t.Fatal("completing images lost the reading position")
	}
	m.resetHTML()
	m.html.original = true // a different message is already open
	if cmd := m.acceptHTML(final); cmd != nil || m.html.content != "" {
		t.Fatal("previous message's images overwrote the new message")
	}
}

func TestHTMLImageWaitStopsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	work := htmlRender{token: 9}
	result := work.awaitImages(ctx, cancel, make(chan htmlImages), nil, "INBOX")
	if !errors.Is(result.err, context.Canceled) || result.next != nil {
		t.Fatalf("abandoned image wait: %v", result.err)
	}
}
