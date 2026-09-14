package account

import (
	"os"
	"path/filepath"
	"testing"
)

func TestThemePreferencesRemainSeparateFromAccount(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	if p, err := LoadPreferences(); err != nil || p.Theme != "poste" {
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
