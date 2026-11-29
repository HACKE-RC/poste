package account

import (
	"os"
	"path/filepath"
	"testing"
)

func TestThemePreferencesRemainSeparateFromAccount(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	if p, err := LoadPreferences(); err != nil || p.Theme != "poste" || p.RemoteImages != RemoteImagesAlways {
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
	p.RemoteImages = RemoteImagesTrusted
	p.TrustedImageSenders = map[string][]string{"me@gmail.com": {"news@example.com"}}
	if err := SavePreferences(p); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadPreferences()
	if err != nil || loaded.RemoteImages != RemoteImagesTrusted || len(loaded.TrustedImageSenders["me@gmail.com"]) != 1 {
		t.Fatalf("remote image preferences: %+v %v", loaded, err)
	}
}

func TestImagesRenderByDefaultUntilTurnedOff(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if p, err := LoadPreferences(); err != nil || !p.RenderImages || p.RemoteImages != RemoteImagesAlways {
		t.Fatalf("images not on by default: %+v %v", p, err)
	}
	// Settings saved before render_images existed keep their remote image
	// policy and get image rendering.
	if err := write("preferences.json", []byte(`{"remote_images":"trusted","original_html":true}`)); err != nil {
		t.Fatal(err)
	}
	p, err := LoadPreferences()
	if err != nil || !p.RenderImages || p.RemoteImages != RemoteImagesTrusted {
		t.Fatalf("older settings: %+v %v", p, err)
	}
	p.RenderImages, p.RemoteImages = false, RemoteImagesAsk
	if err = SavePreferences(p); err != nil {
		t.Fatal(err)
	}
	if p, err = LoadPreferences(); err != nil || p.RenderImages || p.RemoteImages != RemoteImagesAsk {
		t.Fatalf("opt-out was not kept: %+v %v", p, err)
	}
}

func TestDictationPreferencesNormalizeAndRoundTrip(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := write("preferences.json", []byte(`{"dictation_mode":"unexpected","dictation_hold_ms":199,"dictation_timeout_seconds":301}`)); err != nil {
		t.Fatal(err)
	}
	p, err := LoadPreferences()
	if err != nil {
		t.Fatal(err)
	}
	if p.DictationMode != DictationHold || p.DictationHoldMS != 500 || p.DictationTimeoutSeconds != 120 || p.DictationModel != "" {
		t.Fatalf("invalid dictation settings were not normalized: %+v", p)
	}
	p.DictationMode = DictationToggle
	p.DictationHoldMS = 1500
	p.DictationTimeoutSeconds = 15
	p.DictationModel = "small.en"
	if err := SavePreferences(p); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadPreferences()
	if err != nil || loaded.DictationMode != DictationToggle || loaded.DictationHoldMS != 1500 || loaded.DictationTimeoutSeconds != 15 || loaded.DictationModel != "small.en" {
		t.Fatalf("dictation settings did not round-trip: %+v %v", loaded, err)
	}
}
