package ui

import (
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
	m.updateBody()
	if m.renderImages() != nil {
		t.Fatal("images loaded before opting in")
	}
	m.changeSetting("render-images")
	if !m.prefs.RenderImages {
		t.Fatal("settings opt-in did not enable images")
	}
	p, err := account.LoadPreferences()
	if err != nil || !p.RenderImages {
		t.Fatalf("setting was not persisted: %v", err)
	}
	// Simulate an active renderer, then disable while its reply is pending.
	imageToken := m.imageToken
	m.imageContent = "old pixels"
	m.changeSetting("render-images")
	if m.imageContent != "" {
		t.Fatal("disabling did not clear active rendering")
	}
	n, _ := m.Update(imageResult{token: imageToken, content: "stale pixels"})
	m = n.(Model)
	if m.imageContent != "" {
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

// Ghostty speaks Kitty's graphics protocol, Unicode placeholders included, so
// the original HTML view and pictures work there as in Kitty, while OSC 66
// text sizing stays off. A Ghostty under tmux, like a Kitty, gets text.
func TestGhosttyShowsOriginalHTML(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("KITTY_WINDOW_ID", "")
	t.Setenv("TMUX", "")
	t.Setenv("POSTE_NO_IMAGES", "")
	for _, env := range [][2]string{{"xterm-ghostty", "ghostty"}, {"xterm-256color", "ghostty"}} {
		t.Setenv("TERM", env[0])
		t.Setenv("TERM_PROGRAM", env[1])
		if !KittyGraphics() || KittyTextSizingAvailable() {
			t.Fatalf("TERM=%s TERM_PROGRAM=%s: graphics=%v text sizing=%v", env[0], env[1], KittyGraphics(), KittyTextSizingAvailable())
		}
		m := fixture(t)
		m.letter.HTML = `<h1>Original design</h1>`
		if m.toggleHTML(); !m.html.original || !m.html.loading {
			t.Fatalf("TERM=%s: H did not open the original design: %q", env[0], m.status)
		}
		m.resetHTML()
	}
	t.Setenv("TMUX", "/tmp/tmux-1000/default,1,0")
	if KittyGraphics() {
		t.Fatal("Ghostty under tmux claimed pictures")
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
	imageToken, htmlToken := m.imageToken, m.html.token
	m.changeSetting("hide-emails")
	next, _ := m.Update(imageResult{token: imageToken, content: "PRIVATE IMAGE PIXELS", protocol: "PRIVATE GRAPHICS PROTOCOL"})
	m = next.(Model)
	m.acceptHTML(htmlResult{token: htmlToken, content: "PRIVATE HTML PIXELS", protocol: "PRIVATE GRAPHICS PROTOCOL"})
	if frame := m.frame(); strings.Contains(frame, "PRIVATE") || !strings.Contains(frame, "Still readable") {
		t.Fatalf("privacy did not replace pending graphics with readable text: %q", frame)
	}
	if m.toggleHTML() != nil || m.renderImages() != nil {
		t.Fatal("a graphics action bypassed privacy")
	}
	if !m.prefs.RenderImages || !m.prefs.OriginalHTML {
		t.Fatal("privacy overwrote rendering preferences")
	}
}
