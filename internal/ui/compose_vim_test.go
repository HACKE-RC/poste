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

func TestVimNormalLinewiseLastLine(t *testing.T) {
	// dd on the last line removes the preceding newline and snaps to the new last line start.
	m := vimComposer(t, "first\nsecond\nthird")
	m = pressAll(m, "G", "d", "d")
	if got := m.body.Value(); got != "first\nsecond" {
		t.Fatalf("G dd on last line = %q, want %q", got, "first\nsecond")
	}
	if m.vim.register != "third\n" || !m.vim.linewise {
		t.Fatalf("G dd register = %q (linewise=%v), want %q (true)", m.vim.register, m.vim.linewise, "third\n")
	}
	if cursor := m.bodyCursor(); cursor != len("first\n") {
		t.Fatalf("G dd cursor = %d, want %d", cursor, len("first\n"))
	}
	m = pressAll(m, "u")
	if got := m.body.Value(); got != "first\nsecond\nthird" {
		t.Fatalf("undo after G dd = %q", got)
	}

	// yy on the last line stores a trailing newline so P inserts a line above rather than concatenating.
	m = vimComposer(t, "first\nsecond")
	m = pressAll(m, "G", "y", "y")
	if m.vim.register != "second\n" || !m.vim.linewise {
		t.Fatalf("G yy register = %q (linewise=%v), want %q (true)", m.vim.register, m.vim.linewise, "second\n")
	}
	m = pressAll(m, "P")
	if got := m.body.Value(); got != "first\nsecond\nsecond" {
		t.Fatalf("G yy P = %q, want %q", got, "first\nsecond\nsecond")
	}

	// p after G yy also inserts a proper new line below.
	m = vimComposer(t, "first\nsecond")
	m = pressAll(m, "G", "y", "y", "p")
	if got := m.body.Value(); got != "first\nsecond\nsecond" {
		t.Fatalf("G yy p = %q, want %q", got, "first\nsecond\nsecond")
	}

	// dd on an empty middle line removes that blank line.
	m = vimComposer(t, "first\n\nthird")
	m = pressAll(m, "j", "d", "d")
	if got := m.body.Value(); got != "first\nthird" || m.vim.register != "\n" || !m.vim.linewise {
		t.Fatalf("dd on empty middle line = %q register=%q linewise=%v", got, m.vim.register, m.vim.linewise)
	}
}
