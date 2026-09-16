package ui

import (
	"strings"
	"testing"
)

func TestSettingsDistinguishCyclesFromNumbers(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)

	m.openMenu("reading")
	for _, item := range m.menuItems() {
		if !strings.HasPrefix(item.key, "‹ ") || !strings.HasSuffix(item.key, " ›") {
			t.Fatalf("cycle setting lacks arrows: %q", item.key)
		}
	}
	before := m.prefs.MarkRead
	m, _ = key(m, "right")
	if m.prefs.MarkRead == before {
		t.Fatal("right arrow did not cycle selected option")
	}

	m.openMenu("sync")
	if value := m.menuItems()[0].key; strings.Contains(value, "edit") || value != "120 sec" {
		t.Fatalf("numeric setting has redundant action text: %q", value)
	}
	m, _ = key(m, "enter")
	if m.menu.kind != "sync" || !m.menu.editingNumber || m.menu.target != "refresh" || !m.menu.numberInput.Focused() {
		t.Fatal("numeric setting did not become an inline input")
	}
	m.menu.numberInput.SetValue("45")
	m, _ = key(m, "enter")
	if m.prefs.RefreshSeconds != 45 || m.menu.kind != "sync" || m.menu.editingNumber {
		t.Fatal("typed numeric setting was not saved")
	}
}

func TestAppearanceValuesDoNotRenderAsButtons(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.openMenu("appearance")
	items := m.menuItems()
	if strings.Contains(items[0].key, "choose") || strings.Contains(items[1].key, "edit") {
		t.Fatalf("settings contain redundant button labels: %#v", items)
	}
	if items[0].key != themeStyles().theme.Name || items[1].key != "automatic" {
		t.Fatalf("setting values are missing: %#v", items)
	}
}

func TestNumericSettingRejectsOutOfRangeValue(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.openMenu("appearance")
	m.menu.cursor = 1
	m, _ = key(m, "enter")
	m.menu.numberInput.SetValue("12")
	m, _ = key(m, "enter")
	if m.menu.kind != "appearance" || !m.menu.editingNumber || m.prefs.ListWidth != 0 || !m.failure {
		t.Fatal("invalid width was accepted")
	}
}
