package ui

import (
	"os"
	"path/filepath"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// The editor's file comes back as the body of the draft it was taken
// from, without the newline editors add, and is deleted afterwards.
func TestEditorReturnsTheBody(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	m := fixture(t)
	m, _ = key(m, "c")
	m.body.SetValue("Hi Arjun,")
	if _, cmd := m.Update(tea.KeyPressMsg{Code: 'e', Mod: tea.ModAlt}); cmd == nil {
		t.Fatal("Alt+E did not start the editor")
	}

	write := func(text string) string {
		path := filepath.Join(t.TempDir(), "body.txt")
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	stale := write("from another draft\n")
	m.acceptEditor(editorDone{id: "another-draft", path: stale})
	if m.body.Value() != "Hi Arjun," {
		t.Fatalf("another draft's editor changed this one: %q", m.body.Value())
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatal("the editor's file was left behind")
	}

	m.acceptEditor(editorDone{id: m.draftID, path: write("Hi Arjun,\n\nSaturday works.\n")})
	if got := m.body.Value(); got != "Hi Arjun,\n\nSaturday works." || m.composeField != 2 {
		t.Fatalf("body %q, field %d", got, m.composeField)
	}
}

func TestEditorCommandPrefersSettingThenEnvironment(t *testing.T) {
	m := fixture(t)
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", "")
	if got := m.editorCommand(); len(got) != 1 || got[0] != "vi" {
		t.Fatalf("fallback: %q", got)
	}
	t.Setenv("EDITOR", "nano")
	t.Setenv("VISUAL", "code -w")
	if got := m.editorCommand(); len(got) != 2 || got[0] != "code" || got[1] != "-w" {
		t.Fatalf("VISUAL: %q", got)
	}
	m.prefs.Editor = "hx"
	if got := m.editorCommand(); got[0] != "hx" {
		t.Fatalf("setting: %q", got)
	}
}
