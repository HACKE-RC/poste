package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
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
	if !m.prefs.HideEmailAddresses || m.menu.kind != menuNone {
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
	if m.mode != modeCompose || m.prefs.HideEmailAddresses || m.draft().To != "recipient@example.com" || m.draft().Body != "Unfinished message" {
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
	if !m.menu.editingNumber || m.menu.kind != menuAppearance || m.menu.target != "width" {
		t.Fatal("palette did not open numeric editor")
	}
	m.menu.numberInput.SetValue("45")
	m, _ = key(m, "enter")
	saved, err := account.LoadPreferences()
	if err != nil || saved.ListWidth != 45 {
		t.Fatalf("numeric preference not saved: %v", err)
	}
}

func TestUnreadCountsToggleAcrossSettingsAndPalette(t *testing.T) {
	m := privacyFixture(t)
	runUnreadCommand(t, &m, m.refreshUnread())
	if m.folderUnreadBadge("INBOX") != "3" {
		t.Fatal("demo counts did not load")
	}
	assertVisible := func(m Model, visible bool) {
		t.Helper()
		rows := strings.Split(ansi.Strip(m.sidebar(22, 32)), "\n")
		found := false
		for _, row := range rows {
			if strings.Contains(row, "Inbox") {
				found = true
				if strings.Contains(row, "3") != visible {
					t.Fatalf("Inbox badge visibility=%v: %q", visible, row)
				}
			}
		}
		if !found {
			t.Fatal("Inbox folder disappeared")
		}
		m.openMenu(menuAccounts)
		if strings.Contains(m.menuItems()[0].key, "3") != visible {
			t.Fatalf("account count visibility=%v: %#v", visible, m.menuItems()[0])
		}
		if !strings.Contains(m.menuItems()[0].key, "●") {
			t.Fatal("hiding counts removed active account marker")
		}
	}
	assertVisible(m, false)
	m = runSettingFromPalette(t, m, "show unread counts")
	assertVisible(m, true)
	prefs, err := account.LoadPreferences()
	if err != nil || !prefs.ShowUnreadCounts {
		t.Fatalf("enabled counts not saved: %v", err)
	}
	restarted := fixture(t)
	runUnreadCommand(t, &restarted, restarted.refreshUnread())
	assertVisible(restarted, true)
	m.openMenu(menuAppearance)
	for i, item := range m.menuItems() {
		if item.id == "unread-counts" {
			m.menu.cursor = i
			break
		}
	}
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRight})
	m = next.(Model)
	assertVisible(m, false)
	prefs, err = account.LoadPreferences()
	if err != nil || prefs.ShowUnreadCounts {
		t.Fatalf("hidden counts not saved: %v", err)
	}
	if !m.messages[0].Unread {
		t.Fatal("hiding counts marked a message read")
	}
}

func TestPaletteExposesDictationModelInComposer(t *testing.T) {
	m := privacyFixture(t)
	m.mode = modeCompose
	m = runSettingFromPalette(t, m, "voxtype model")
	if m.menu.kind != menuEditDictationModel || !m.menu.filter.Focused() {
		t.Fatalf("composer palette did not open dictation model editor: menu=%q", m.menu.kind)
	}
}
