package ui

import (
	"context"
	"strings"
	"testing"

	"poste/internal/account"
)

func TestImageRenderingMasterSwitch(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("TERM", "xterm-kitty")
	t.Setenv("TMUX", "")
	t.Setenv("POSTE_NO_IMAGES", "")
	m := fixture(t)
	m.letter.HTML = `<p>Hello</p><img src="https://cdn.example.com/logo.png">`
	m.prefs.RemoteImages = "trusted"
	m.prefs.TrustedImageSenders = map[string][]string{strings.ToLower(m.email): {m.letter.Address}}
	m.updateBody()
	if m.renderImages() != nil || m.loadRemoteImages(false) != nil {
		t.Fatal("images loaded before opting in")
	}
	for _, shortcut := range []string{"i", "I", "H"} {
		n, cmd := key(m, shortcut)
		if cmd != nil || n.prefs.RenderImages || n.remoteImages.loading || n.html.original || !strings.Contains(n.status, "Settings") {
			t.Fatalf("shortcut %q bypassed image setting: %q", shortcut, n.status)
		}
	}
	m.changeSetting("render-images")
	if !m.prefs.RenderImages || !m.remoteImages.loading {
		t.Fatal("settings opt-in did not enable trusted images")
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
	ctx, cancel := context.WithCancel(context.Background())
	m.html.cancel = cancel
	m.html.original = true
	m.imageContent = "old pixels"
	m.remoteImages.rendered = map[string]string{"https://cdn.example.com/logo.png": "old remote pixels"}
	m.changeSetting("render-images")
	if remoteCtx.Err() == nil || ctx.Err() == nil || m.html.original || m.remoteImages.loading || m.imageContent != "" || len(m.remoteImages.rendered) != 0 {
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
