package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/hacke-rc/poste/internal/account"
)

func TestSettingsCyclePlainValuesAndEditNumbers(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)

	m.openMenu(menuReading)
	for _, item := range m.menuItems() {
		if strings.ContainsAny(item.key, "‹›") {
			t.Fatalf("cycle setting has decorative arrows: %q", item.key)
		}
	}
	before := m.prefs.MarkRead
	m, _ = key(m, "right")
	if m.prefs.MarkRead == before {
		t.Fatal("right arrow did not cycle selected option")
	}
	m.openMenu(menuReading)
	m.menu.cursor = 4
	for _, want := range []string{"Trusted senders", "Ask", "Never", "Always"} {
		m, _ = key(m, "right")
		if got := m.menuItems()[4].key; got != want {
			t.Fatalf("remote image mode = %q want %q", got, want)
		}
	}

	m.openMenu(menuSync)
	if value := m.menuItems()[0].key; strings.Contains(value, "edit") || value != "120 sec" {
		t.Fatalf("numeric setting has redundant action text: %q", value)
	}
	m, _ = key(m, "enter")
	if m.menu.kind != menuSync || !m.menu.editingNumber || m.menu.target != "refresh" || !m.menu.numberInput.Focused() {
		t.Fatal("numeric setting did not become an inline input")
	}
	m.menu.numberInput.SetValue("45")
	m, _ = key(m, "enter")
	if m.prefs.RefreshSeconds != 45 || m.menu.kind != menuSync || m.menu.editingNumber {
		t.Fatal("typed numeric setting was not saved")
	}
}

func TestSettingsShareOneValueColumn(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.width, m.height = 100, 30
	m.openMenu(menuAppearance)
	view := ansi.Strip(m.menuView())
	rows := strings.Split(view, "\n")
	positions := map[string]int{}
	for _, row := range rows {
		for _, value := range []string{themeStyles().theme.Name, "automatic", "Off"} {
			if index := strings.Index(row, value); index >= 0 {
				positions[value] = ansi.StringWidth(row[:index])
			}
		}
	}
	if len(positions) != 3 || positions[themeStyles().theme.Name] != positions["automatic"] || positions["automatic"] != positions["Off"] {
		t.Fatalf("settings values do not share a column: %#v\n%s", positions, view)
	}
}

func TestAppearanceValuesDoNotRenderAsButtons(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.openMenu(menuAppearance)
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
	m.openMenu(menuAppearance)
	m.menu.cursor = 1
	m, _ = key(m, "enter")
	m.menu.numberInput.SetValue("12")
	m, _ = key(m, "enter")
	if m.menu.kind != menuAppearance || !m.menu.editingNumber || m.prefs.ListWidth != 0 || !m.failure {
		t.Fatal("invalid width was accepted")
	}
}

func TestDictationSettingsCycleNumbersAndModel(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.openMenu(menuDictation)
	if got := m.menuItems()[0].key; got != "Hold Space" {
		t.Fatalf("default dictation mode = %q", got)
	}
	m.menu.cursor = 0
	m, _ = key(m, "right")
	if m.prefs.DictationMode != account.DictationToggle || m.menuItems()[0].key != "Alt+D toggle" {
		t.Fatalf("dictation mode did not advance to toggle: %+v", m.prefs)
	}
	m.menu.cursor = 1
	m, _ = key(m, "enter")
	if !m.menu.editingNumber || m.menu.target != "dictation-hold" {
		t.Fatal("hold delay did not open numeric editor")
	}
	m.menu.numberInput.SetValue("200")
	m, _ = key(m, "enter")
	if m.prefs.DictationHoldMS != 200 || m.menu.editingNumber {
		t.Fatalf("hold delay was not saved: %+v", m.prefs)
	}
	m.menu.cursor = 2
	m, _ = key(m, "enter")
	m.menu.numberInput.SetValue("301")
	m, _ = key(m, "enter")
	if !m.menu.editingNumber || m.prefs.DictationTimeoutSeconds != 120 || !m.failure {
		t.Fatalf("out-of-range dictation timeout was accepted: %+v", m.prefs)
	}
	m.menu.numberInput.SetValue("300")
	m, _ = key(m, "enter")
	m.menu.cursor = 3
	m, _ = key(m, "enter")
	if m.menu.kind != menuEditDictationModel {
		t.Fatal("model setting did not open text editor")
	}
	m.menu.filter.SetValue("small.en")
	m, _ = key(m, "enter")
	if m.menu.kind != menuDictation || m.prefs.DictationModel != "small.en" {
		t.Fatalf("model name was not saved: %+v menu=%q", m.prefs, m.menu.kind)
	}
	saved, err := account.LoadPreferences()
	if err != nil || saved.DictationModel != "small.en" || saved.DictationHoldMS != 200 || saved.DictationTimeoutSeconds != 300 {
		t.Fatalf("dictation settings did not persist: %+v %v", saved, err)
	}
}
