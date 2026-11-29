package ui

import (
	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/mailbox"
	"testing"
)

func TestVimComposerEditingAndUndo(t *testing.T) {
	m := privacyFixture(t)
	m.prefs.VimBindings = true
	m.openDraft(mailbox.Draft{To: "friend@example.com", Body: "one two\nsecond line"})
	m.focusCompose(2)
	m.vimSet(m.body.Value(), 0)
	press := func(keys ...string) {
		for _, k := range keys {
			m, _ = key(m, k)
		}
	}
	press("esc", "d", "w")
	if got := m.body.Value(); got != "two\nsecond line" {
		t.Fatalf("dw=%q", got)
	}
	press("u")
	if got := m.body.Value(); got != "one two\nsecond line" {
		t.Fatalf("undo=%q", got)
	}
	next, _ := m.Update(tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl})
	m = next.(Model)
	if got := m.body.Value(); got != "two\nsecond line" {
		t.Fatalf("redo=%q", got)
	}
	press("g", "g", "y", "y", "p")
	if got := m.body.Value(); got != "two\ntwo\nsecond line" {
		t.Fatalf("line paste=%q", got)
	}
	press("A", "!", "esc")
	if got := m.body.Value(); got != "two\ntwo!\nsecond line" {
		t.Fatalf("insert=%q", got)
	}
	press("u")
	if got := m.body.Value(); got != "two\ntwo\nsecond line" {
		t.Fatalf("insert undo=%q", got)
	}
	if m.confirm != confirmNone || m.mode != modeCompose {
		t.Fatal("Escape closed draft instead of normal mode")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	m = next.(Model)
	if m.confirm != confirmDraft {
		t.Fatal("Ctrl+C did not offer draft close")
	}
}

func TestVimHeaderAndCountsPreserveRealDraft(t *testing.T) {
	m := privacyFixture(t)
	m.prefs.VimBindings = true
	m.prefs.HideEmailAddresses = true
	m.openDraft(mailbox.Draft{To: "abc@example.com", Body: "αβγ\nsecond\nthird"})
	m.compose[0].SetCursor(0)
	for _, k := range []string{"esc", "2", "x", "u"} {
		m, _ = key(m, k)
	}
	if m.draft().To != "abc@example.com" {
		t.Fatal("header undo lost recipient")
	}
	m.focusCompose(2)
	m.vimSet(m.body.Value(), 0)
	for _, k := range []string{"2", "d", "d"} {
		m, _ = key(m, k)
	}
	if m.body.Value() != "third" {
		t.Fatalf("counted delete=%q", m.body.Value())
	}
	m, _ = key(m, "u")
	if m.body.Value() != "αβγ\nsecond\nthird" {
		t.Fatal("Unicode undo failed")
	}
}
