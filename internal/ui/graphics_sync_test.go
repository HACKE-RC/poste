package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/htmlmail"
)

func TestGraphicsTransmitOnceViaRawAndNeverInsideFrame(t *testing.T) {
	t.Setenv("TERM", "xterm-kitty")
	t.Setenv("TMUX", "")
	t.Setenv("POSTE_NO_IMAGES", "")

	m := fixture(t)
	m.focus = paneReader
	m.html.original = true
	m.html.token = 1
	proto := ClearImages() + "\x1b_Ga=T,q=2,f=100,U=1,s=40,v=40,c=4,r=2,i=1001;AAAA\x1b\\"
	content := "\n\n" + strings.Repeat("row\n", 80)

	// Delivering the rendered HTML transmits its graphics once via tea.Raw.
	next, cmd := m.Update(htmlResult{token: 1, content: content, protocol: proto, images: "images shown"})
	m = next.(Model)
	if got := rawOutput(cmd); got != proto {
		t.Fatalf("acceptHTML raw graphics = %q, want %q", got, proto)
	}
	// The rendered frame itself must never carry the raw Kitty graphics payload.
	if frame := m.View().Content; strings.Contains(frame, "\x1b_G") {
		t.Fatal("View().Content embedded Kitty graphics protocol instead of transmitting via tea.Raw")
	}

	// Scrolling must not re-transmit graphics or embed them in frames.
	for _, k := range []string{"j", "j", "j", "pgdown", "k"} {
		next, cmd = m.Update(textKey(k))
		m = next.(Model)
		if got := rawOutput(cmd); got != "" {
			t.Fatalf("scroll %q re-transmitted raw output: %q", k, got)
		}
		if strings.Contains(m.View().Content, "\x1b_G") {
			t.Fatalf("scroll %q embedded Kitty graphics in View().Content", k)
		}
	}

	// Opening a menu clears graphics once; further keys inside the menu do not re-clear.
	m.openMenu(menuAppearance)
	next, cmd = m.Update(textKey("j"))
	m = next.(Model)
	if got := rawOutput(cmd); got != ClearImages() {
		t.Fatalf("opening menu did not clear graphics once: %q", got)
	}
	next, cmd = m.Update(textKey("j"))
	m = next.(Model)
	if got := rawOutput(cmd); got != "" {
		t.Fatalf("subsequent menu key re-emitted raw output: %q", got)
	}
}

func TestAppScopeCommandPreservesRawMsg(t *testing.T) {
	t.Setenv("TERM", "xterm-kitty")
	t.Setenv("TMUX", "")
	t.Setenv("POSTE_NO_IMAGES", "")

	app := NewApp(true)
	app.Model = fixture(t)
	app.html.original = true
	app.html.token = 1
	proto := ClearImages() + "\x1b_Ga=T,q=2,f=100,U=1,s=40,v=40,c=4,r=2,i=1001;BBBB\x1b\\"

	_, cmd := app.Update(scopedMessage{
		generation: app.generation,
		value:      htmlResult{token: 1, content: "\n\npixels", protocol: proto, images: "images shown"},
	})
	if got := rawOutput(cmd); got != proto {
		t.Fatalf("App.Update swallowed or wrapped tea.RawMsg: got %q, want %q", got, proto)
	}
}

func TestPrivacyToggleClearsGraphicsOnceViaRaw(t *testing.T) {
	t.Setenv("TERM", "xterm-kitty")
	t.Setenv("TMUX", "")
	t.Setenv("POSTE_NO_IMAGES", "")

	m := fixture(t)
	m.html.original = true
	m.html.token = 1
	proto := ClearImages() + "\x1b_Ga=T,q=2,f=100,U=1,s=40,v=40,c=4,r=2,i=1001;CCCC\x1b\\"
	next, _ := m.Update(htmlResult{token: 1, content: "\n\npixels", protocol: proto, images: "images shown"})
	m = next.(Model)

	m.prefs.HideEmailAddresses = true
	next, cmd := m.Update(textKey("j"))
	m = next.(Model)
	if got := rawOutput(cmd); got != ClearImages() {
		t.Fatalf("privacy mode did not clear graphics via tea.Raw: %q", got)
	}
	if strings.Contains(m.View().Content, "\x1b_G") {
		t.Fatal("privacy frame embedded Kitty graphics")
	}
	next, cmd = m.Update(textKey("k"))
	m = next.(Model)
	if got := rawOutput(cmd); got != "" {
		t.Fatalf("second frame in privacy mode re-emitted clear: %q", got)
	}
}

func TestPlacedHTMLCacheKeyIsolatesThemeWidthAndFolded(t *testing.T) {
	m := fixture(t)
	letter := *m.letter
	letter.HTML = "<p>Hello</p>"
	cells1 := htmlmail.Cells{Columns: 80, Aspect: 2, Scale: 2}
	cells2 := htmlmail.Cells{Columns: 90, Aspect: 2, Scale: 2}
	c1 := htmlmail.Colors{Background: "#181b20", Foreground: "#e6e1d6"}
	c2 := htmlmail.Colors{Background: "#ffffff", Foreground: "#000000"}

	kBase := htmlPreviewKey(letter, cells1, false, c1)
	if kBase == htmlPreviewKey(letter, cells2, false, c1) {
		t.Fatal("different widths collided")
	}
	if kBase == htmlPreviewKey(letter, cells1, true, c1) {
		t.Fatal("different folded states collided")
	}
	if kBase == htmlPreviewKey(letter, cells1, false, c2) {
		t.Fatal("different theme colors collided")
	}

	cache := newByteLRU[[32]byte, htmlResult](2, 1024)
	cache.put(kBase, htmlResult{content: "cached", protocol: "proto"}, 11)
	if got, ok := cache.get(kBase); !ok || got.content != "cached" {
		t.Fatalf("cache miss: %+v %v", got, ok)
	}
	// Eviction respects maxEntries.
	k2 := htmlPreviewKey(letter, cells2, false, c1)
	k3 := htmlPreviewKey(letter, cells1, true, c1)
	cache.put(k2, htmlResult{content: "two"}, 3)
	cache.put(k3, htmlResult{content: "three"}, 5)
	if _, ok := cache.get(kBase); ok {
		t.Fatal("oldest entry was not evicted")
	}
	_ = tea.Raw
}
