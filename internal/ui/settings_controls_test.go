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
	if !strings.Contains(m.menuItems()[0].key, "edit") {
		t.Fatal("numeric setting does not look editable")
	}
	m, _ = key(m, "enter")
	if m.menu.kind != "edit-number" || m.menu.target != "refresh" || !m.menu.filter.Focused() {
		t.Fatal("numeric setting did not become an input")
	}
	m.menu.filter.SetValue("45")
	m, _ = key(m, "enter")
	if m.prefs.RefreshSeconds != 45 || m.menu.kind != "sync" {
		t.Fatal("typed numeric setting was not saved")
	}
}

func TestNumericSettingRejectsOutOfRangeValue(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.openMenu("appearance")
	m.menu.cursor = 1
	m, _ = key(m, "enter")
	m.menu.filter.SetValue("12")
	m, _ = key(m, "enter")
	if m.menu.kind != "edit-number" || m.prefs.ListWidth != 0 || !m.failure {
		t.Fatal("invalid width was accepted")
	}
}
