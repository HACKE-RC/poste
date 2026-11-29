package ui

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"strings"
	"testing"

	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/htmlmail"
	"github.com/hacke-rc/poste/internal/mailbox"
)

func TestOriginalHTMLInlinesLoadedRemoteImages(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store, err := mailbox.OpenStore("me@example.com")
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	_ = png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 40, 30)))
	logo := "https://cdn.example.com/logo.png"
	letter := mailbox.Letter{Message: mailbox.Message{UID: 7, MessageID: "<a@b>"},
		HTML: `<p>Hi</p><img src="` + logo + `"><img src="` + logo + `"><img src="https://203.0.113.9.invalid/gone.png">`}
	store.SaveRemoteImages("INBOX", letter.Message, []mailbox.RemoteImage{{URL: logo, ContentType: "image/png", Data: b.Bytes()}})

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Only the cached image may load: nothing reaches the network.
	got, missing := inlineRemoteImages(ctx, letter, store, "INBOX")
	if len(got.Attachments) != 1 || len(letter.Attachments) != 0 {
		t.Fatalf("parts: got %d, original letter %d", len(got.Attachments), len(letter.Attachments))
	}
	part := got.Attachments[0]
	if strings.Count(got.HTML, `src="cid:`+part.ContentID+`"`) != 2 || strings.Contains(got.HTML, logo) || missing != 1 || !strings.Contains(got.HTML, "gone.png") {
		t.Fatalf("missing=%d html=%.300s", missing, got.HTML)
	}
	// The sanitized preview document shows the logo and still blocks the rest.
	doc, err := htmlmail.Document(got, false, htmlmail.Colors{Background: "#000000", Foreground: "#ffffff"})
	if err != nil || strings.Count(doc, "data:image/") != 2 || strings.Contains(doc, "gone.png") {
		t.Fatalf("document: %v %.400s", err, doc)
	}
}

func TestOriginalHTMLRemoteImagesFollowTheSetting(t *testing.T) {
	m := fixture(t)
	m.prefs.RenderImages = true
	for policy, want := range map[account.RemoteImagePolicy]bool{
		account.RemoteImagesAlways:  true,
		account.RemoteImagesTrusted: false,
		account.RemoteImagesAsk:     false,
		account.RemoteImagesNever:   false,
	} {
		m.prefs.RemoteImages = policy
		if got := m.htmlRemoteImagesAllowed(m.letter); got != want {
			t.Fatalf("policy %q: allowed = %v, want %v", policy, got, want)
		}
	}
	m.prefs.RemoteImages = account.RemoteImagesAlways
	m.prefs.RenderImages = false
	if m.htmlRemoteImagesAllowed(m.letter) {
		t.Fatal("remote images allowed with Image rendering off")
	}
}
