package account

import (
	"os"
	"path/filepath"
	"testing"
)

func TestThemePreferencesRemainSeparateFromAccount(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	if p, err := LoadPreferences(); err != nil || p.Theme != "poste" || p.RemoteImages != "ask" {
		t.Fatalf("default preference: %+v %v", p, err)
	}
	if err := write("account.json", []byte(`{"email":"demo@example.com"}`)); err != nil {
		t.Fatal(err)
	}
	for _, theme := range []string{"dracula", "tokyo-night"} {
		if err := SavePreferences(Preferences{Theme: theme}); err != nil {
			t.Fatal(err)
		}
		if p, err := LoadPreferences(); err != nil || p.Theme != theme {
			t.Fatalf("reload: %+v %v", p, err)
		}
	}
	info, err := os.Stat(filepath.Join(root, "poste", "preferences.json"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("preferences are not private")
	}
	account, err := os.ReadFile(filepath.Join(root, "poste", "account.json"))
	if err != nil || string(account) != `{"email":"demo@example.com"}` {
		t.Fatal("theme save modified account")
	}
}

func TestRemoteImageTrustPreferencesRoundTrip(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	p := DefaultPreferences()
	p.RemoteImages = "trusted"
	p.TrustedImageSenders = map[string][]string{"me@gmail.com": {"news@example.com"}}
	if err := SavePreferences(p); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadPreferences()
	if err != nil || loaded.RemoteImages != "trusted" || len(loaded.TrustedImageSenders["me@gmail.com"]) != 1 {
		t.Fatalf("remote image preferences: %+v %v", loaded, err)
	}
}

func TestImageRenderingRequiresExplicitOptIn(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if p, err := LoadPreferences(); err != nil || p.RenderImages {
		t.Fatalf("image rendering enabled by default: %+v %v", p, err)
	}
	if err := write("preferences.json", []byte(`{"remote_images":"trusted","original_html":true}`)); err != nil {
		t.Fatal(err)
	}
	p, err := LoadPreferences()
	if err != nil || p.RenderImages {
		t.Fatalf("legacy settings bypassed opt-in: %+v %v", p, err)
	}
	p.RenderImages = true
	if err = SavePreferences(p); err != nil {
		t.Fatal(err)
	}
	if p, err = LoadPreferences(); err != nil || !p.RenderImages {
		t.Fatalf("opt-in was not saved: %+v %v", p, err)
	}
}
