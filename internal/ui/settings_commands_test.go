package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/account"
)

func runSettingFromPalette(t *testing.T, m Model, query string) Model {
	t.Helper()
	m, _ = key(m, "ctrl+k")
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(query)})
	m = next.(Model)
	items := m.menuItems()
	if len(items) != 1 {
		t.Fatalf("query %q matched %d actions", query, len(items))
	}
	m, _ = key(m, "enter")
	return m
}

func TestPaletteSettingsPersistAndPreserveComposer(t *testing.T) {
	m := privacyFixture(t)
	m = runSettingFromPalette(t, m, "hide email addresses")
	if !m.prefs.HideEmailAddresses || m.menu.kind != "" {
		t.Fatal("palette did not toggle privacy directly")
	}
	saved, err := account.LoadPreferences()
	if err != nil || !saved.HideEmailAddresses {
		t.Fatalf("privacy not saved: %v", err)
	}
	m, _ = key(m, "c")
	m.compose[0].SetValue("recipient@example.com")
	m.body.SetValue("Unfinished message")
	m = runSettingFromPalette(t, m, "hide email addresses")
	if m.mode != "compose" || m.prefs.HideEmailAddresses || m.draft().To != "recipient@example.com" || m.draft().Body != "Unfinished message" {
		t.Fatal("privacy toggle changed draft or failed to toggle off")
	}
	for _, item := range m.commandItems() {
		if strings.HasPrefix(item.id, "setting:") && (strings.HasSuffix(item.id, ":background") || strings.HasSuffix(item.id, ":identities") || strings.HasSuffix(item.id, ":theme")) {
			t.Fatalf("unsafe composer action: %s", item.id)
		}
	}
}

func TestPaletteNumericSettingOpensMatchingEditor(t *testing.T) {
	m := privacyFixture(t)
	m = runSettingFromPalette(t, m, "message list width")
	if !m.menu.editingNumber || m.menu.kind != "appearance" || m.menu.target != "width" {
		t.Fatal("palette did not open numeric editor")
	}
	m.menu.numberInput.SetValue("45")
	m, _ = key(m, "enter")
	saved, err := account.LoadPreferences()
	if err != nil || saved.ListWidth != 45 {
		t.Fatalf("numeric preference not saved: %v", err)
	}
}
