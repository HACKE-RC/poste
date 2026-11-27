package ui

import (
	"slices"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// The footer advertises a command only with the key the command table gives
// it, and not at all where the command does not exist.
func TestFooterHintsFollowTheCommandTable(t *testing.T) {
	t.Setenv("POSTE_NO_IMAGES", "1")
	hasLabelHint := func(m Model) bool {
		m.batchSelection = map[uint32]bool{m.messages[0].UID: true}
		for _, group := range m.footerState().groups {
			if slices.Contains(group.keys, keyHint{"l", "label"}) {
				return true
			}
		}
		return false
	}
	m := fixture(t)
	if !hasLabelHint(m) {
		t.Fatal("Gmail selection footer lost its label hint")
	}
	m.email = "microsoft:someone@example.test"
	if hasLabelHint(m) {
		t.Fatal("Outlook selection footer advertises labels, which Outlook has no command for")
	}
	if got := footerKey("Shift+V"); got != "V" {
		t.Fatalf("footerKey(Shift+V) = %q", got)
	}
	if got := footerKey("Ctrl+B"); got != "^B" {
		t.Fatalf("footerKey(Ctrl+B) = %q", got)
	}
}

func TestKeyboardGuideListsKeysThatApplyHere(t *testing.T) {
	t.Setenv("POSTE_NO_IMAGES", "1")
	m := fixture(t)
	m, _ = key(m, "?")
	if m.menu.kind != menuHelp {
		t.Fatal("? did not open the keyboard guide")
	}
	groups := func() []string {
		var out []string
		for _, item := range m.menuItems() {
			if !slices.Contains(out, item.group) {
				out = append(out, item.group)
			}
		}
		return out
	}
	if slices.Contains(groups(), "COMPOSER") {
		t.Fatal("guide on the mail screen lists composer keys")
	}
	if g := groups(); len(g) == 0 || g[0] != "MAIL" {
		t.Fatalf("guide for the message list starts with %v, want MAIL first", g)
	}
	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = next.(Model)
	if !slices.Contains(groups(), "COMPOSER") {
		t.Fatal("Tab did not show every key")
	}
	m.menu.allKeys = false
	m.menu.filter.SetValue("attach a file")
	if items := m.menuItems(); len(items) == 0 || items[0].group != "COMPOSER" {
		t.Fatal("a search in the guide did not cover every key")
	}
}
