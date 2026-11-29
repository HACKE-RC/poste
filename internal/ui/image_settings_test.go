package ui

import (
	"context"
	"strings"
	"testing"

	"github.com/hacke-rc/poste/internal/account"
)

func TestImageRenderingMasterSwitch(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("TERM", "xterm-kitty")
	t.Setenv("TMUX", "")
	t.Setenv("POSTE_NO_IMAGES", "")
	m := fixture(t)
	m.letter.HTML = `<p>Hello</p><img src="https://cdn.example.com/logo.png">`
	m.prefs.RenderImages = false
	m.prefs.RemoteImages = account.RemoteImagesTrusted
	m.prefs.TrustedImageSenders = map[string][]string{strings.ToLower(m.email): {m.letter.Address}}
	m.updateBody()
	if m.renderImages() != nil || m.loadRemoteImages(false) != nil {
		t.Fatal("images loaded before opting in")
	}
	for _, shortcut := range []string{"i", "I"} {
		n, cmd := key(m, shortcut)
		if cmd != nil || n.prefs.RenderImages || n.remoteImages.loading || n.html.original || !strings.Contains(n.status, "Settings") {
			t.Fatalf("shortcut %q bypassed image setting: %q", shortcut, n.status)
		}
	}
	m.changeSetting("render-images")
	if !m.prefs.RenderImages || m.remoteImages.loading {
		t.Fatal("settings opt-in did not enable images, or loaded remote ones unasked in the text reader")
	}
	if m.loadRemoteImages(true) == nil || !m.remoteImages.loading {
		t.Fatal("i did not load remote images once enabled")
	}
	p, err := account.LoadPreferences()
	if err != nil || !p.RenderImages {
		t.Fatalf("setting was not persisted: %v", err)
	}
	// Simulate active renderers, then disable while their replies are pending.
	remoteToken, imageToken := m.remoteImages.token, m.imageToken
	remoteCtx, remoteCancel := context.WithCancel(context.Background())
	if m.remoteImages.cancel != nil {
		m.remoteImages.cancel()
	}
	m.remoteImages.cancel = remoteCancel
	m.imageContent = "old pixels"
	m.remoteImages.rendered = map[string]string{"https://cdn.example.com/logo.png": "old remote pixels"}
	m.changeSetting("render-images")
	if remoteCtx.Err() == nil || m.remoteImages.loading || m.imageContent != "" || len(m.remoteImages.rendered) != 0 {
		t.Fatal("disabling did not clear active rendering")
	}
	n, _ := m.Update(imageResult{token: imageToken, content: "stale pixels"})
	m = n.(Model)
	n, _ = m.Update(remoteImageResult{token: remoteToken, rendered: map[string]string{"url": "stale pixels"}})
	m = n.(Model)
	if m.imageContent != "" || len(m.remoteImages.rendered) != 0 {
		t.Fatal("pending results restored images after disabling")
	}
}

func TestOriginalHTMLIndependentOfImageSetting(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("TERM", "xterm-kitty")
	t.Setenv("TMUX", "")
	t.Setenv("POSTE_NO_IMAGES", "")
	m := fixture(t)
	m.prefs.RenderImages = false
	m.prefs.OriginalHTML = true
	m.letter.HTML = `<h1>Original design</h1>`
	if cmd := m.showLetter(*m.letter); cmd == nil || !m.html.original || !m.html.loading {
		t.Fatal("original HTML preference was blocked by the image setting")
	}
	if cmd := m.renderImages(); cmd == nil || !m.html.loading {
		t.Fatal("HTML redraw was blocked by the image setting")
	}
	defer m.resetHTML()
	token := m.html.token
	m.imageProtocol = "HTML graphics"
	if cmd := m.changeSetting("render-images"); cmd != nil {
		t.Fatal("enabling inline images restarted the HTML preview")
	}
	if cmd := m.changeSetting("render-images"); cmd != nil || !m.html.original || m.html.token != token || m.imageProtocol != "HTML graphics" {
		t.Fatal("disabling inline images cleared the HTML preview")
	}
	m.acceptHTML(htmlResult{token: token, content: "Original design", protocol: "HTML graphics"})
	if m.html.loading || !strings.Contains(m.viewport.View(), "Original design") {
		t.Fatal("HTML result was rejected while image rendering was off")
	}
	m.toggleHTML()
	if m.html.original || m.imageProtocol == "HTML graphics" || m.prefs.RenderImages {
		t.Fatal("returning to text kept the HTML image or enabled inline images")
	}
}

func TestAddressPrivacySuppressesPendingGraphics(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("TERM", "xterm-kitty")
	t.Setenv("TMUX", "")
	t.Setenv("POSTE_NO_IMAGES", "")
	m := fixture(t)
	m.prefs.RenderImages, m.prefs.OriginalHTML = true, true
	m.letter.HTML = `<p>Still readable</p><img src="https://cdn.example.com/logo.png">`
	m.html.original = true
	m.html.content = "PRIVATE HTML PIXELS"
	m.imageProtocol = "PRIVATE GRAPHICS PROTOCOL"
	m.updateBody()
	imageToken, htmlToken, remoteToken := m.imageToken, m.html.token, m.remoteImages.token
	m.changeSetting("hide-emails")
	next, _ := m.Update(imageResult{token: imageToken, content: "PRIVATE IMAGE PIXELS", protocol: "PRIVATE GRAPHICS PROTOCOL"})
	m = next.(Model)
	next, _ = m.Update(remoteImageResult{token: remoteToken, rendered: map[string]string{"https://cdn.example.com/logo.png": "PRIVATE REMOTE PIXELS"}, protocol: "PRIVATE GRAPHICS PROTOCOL"})
	m = next.(Model)
	m.acceptHTML(htmlResult{token: htmlToken, content: "PRIVATE HTML PIXELS", protocol: "PRIVATE GRAPHICS PROTOCOL"})
	if frame := m.frame(); strings.Contains(frame, "PRIVATE") || !strings.Contains(frame, "Still readable") {
		t.Fatalf("privacy did not replace pending graphics with readable text: %q", frame)
	}
	if m.toggleHTML() != nil || m.renderImages() != nil || m.loadRemoteImages(true) != nil {
		t.Fatal("a graphics action bypassed privacy")
	}
	if !m.prefs.RenderImages || !m.prefs.OriginalHTML {
		t.Fatal("privacy overwrote rendering preferences")
	}
}
