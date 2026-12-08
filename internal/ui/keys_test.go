package ui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/mailbox"
)

func TestKeyModalPrecedenceAndCtrlAGating(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	// Ctrl+A must not hijack modeSetup, searching, or readerFind.editing.
	t.Run("ctrl+a in setup", func(t *testing.T) {
		m := fixture(t)
		m.mode = modeSetup
		m.keyPressed(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
		if m.menu.kind == menuAccounts {
			t.Fatal("ctrl+a opened accounts menu during setup")
		}
	})
	t.Run("ctrl+a in searching", func(t *testing.T) {
		m := fixture(t)
		m.searching = true
		m.keyPressed(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
		if m.menu.kind == menuAccounts {
			t.Fatal("ctrl+a opened accounts menu while searching")
		}
	})
	t.Run("ctrl+a in readerFind", func(t *testing.T) {
		m := fixture(t)
		m.readerFind.editing = true
		m.keyPressed(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
		if m.menu.kind == menuAccounts {
			t.Fatal("ctrl+a opened accounts menu while editing reader find")
		}
	})

	// Ctrl+K and Ctrl+A must not stack on themePicker, folderPicker, or confirm.
	for _, modal := range []struct {
		name  string
		setup func(*Model)
	}{
		{"themePicker", func(m *Model) { m.themePicker = true }},
		{"folderPicker", func(m *Model) { m.folderPicker = true }},
		{"confirm", func(m *Model) { m.confirm = confirmTrash }},
	} {
		t.Run("ctrl+k blocked by "+modal.name, func(t *testing.T) {
			m := fixture(t)
			modal.setup(&m)
			m.keyPressed(tea.KeyPressMsg{Code: 'k', Mod: tea.ModCtrl})
			if m.menu.kind != menuNone {
				t.Fatalf("ctrl+k opened menu %v on top of %s", m.menu.kind, modal.name)
			}
		})
		t.Run("ctrl+a blocked by "+modal.name, func(t *testing.T) {
			m := fixture(t)
			modal.setup(&m)
			m.keyPressed(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
			if m.menu.kind != menuNone {
				t.Fatalf("ctrl+a opened menu %v on top of %s", m.menu.kind, modal.name)
			}
		})
	}

	// Alt+<link> must not fire while folderPicker or focused attachments are open.
	t.Run("alt+link blocked by folderPicker and focused attachments", func(t *testing.T) {
		m := fixture(t)
		m.readerLinks = []string{"https://example.com"}
		alt1 := tea.KeyPressMsg{Code: '1', Mod: tea.ModAlt}

		m.folderPicker = true
		if cmd := m.keyPressed(alt1); cmd != nil {
			t.Fatal("alt+1 opened link while folderPicker was open")
		}
		m.folderPicker = false

		m.attachments.open = true
		m.attachments.focused = true
		if cmd := m.keyPressed(alt1); cmd != nil {
			t.Fatal("alt+1 opened link while attachments were focused")
		}
	})
}

func TestFolderKeyAndViewsGuardEmptyOrNegativeFolder(t *testing.T) {
	m := blankModel(false, nil)
	m.mode = modeMail
	m.folders = nil
	m.folder = 0
	m.folderPicker = true
	m.folderChoice = 0

	m.folderKey(tea.KeyPressMsg{Code: tea.KeyDown})
	if m.folderChoice < 0 {
		t.Fatalf("folderChoice became negative: %d", m.folderChoice)
	}
	m.folderKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.folder < 0 {
		t.Fatalf("folder became negative: %d", m.folder)
	}

	// Negative folder index must not panic in folderPath, windowTitle, messageList, footerPlace.
	m.folder = -1
	m.folders = []mailbox.Folder{{Name: "Inbox", Path: "INBOX", Role: mailbox.FolderInbox}}
	if got := m.folderPath(); got != "" {
		t.Fatalf("folderPath with negative folder = %q, want empty", got)
	}
	_ = m.windowTitle()
	_ = m.messageList(40, 20)
	if got := m.footerPlace(); got != "Inbox" {
		t.Fatalf("footerPlace with negative folder = %q, want Inbox", got)
	}
}

func TestForwardPasteToMenuNumberInput(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.openMenu(menuAppearance)
	m.changeSetting("width")
	if !m.menu.editingNumber {
		t.Fatal("expected editingNumber=true")
	}
	next, _ := m.Update(tea.PasteMsg{Content: "42"})
	m = next.(Model)
	if got := m.menu.numberInput.Value(); got != "42" {
		t.Fatalf("paste did not reach numberInput: got %q, want %q", got, "42")
	}
}

func TestActiveModalPrecedence(t *testing.T) {
	m := blankModel(false, nil)
	if m.activeModal() != modalNone || m.hasModal() {
		t.Fatalf("empty model modal = %v (hasModal=%v), want modalNone", m.activeModal(), m.hasModal())
	}

	m.confirm = confirmTrash
	if m.activeModal() != modalConfirm || !m.hasModal() {
		t.Fatalf("confirm modal = %v, want modalConfirm", m.activeModal())
	}

	m.folderPicker = true
	if m.activeModal() != modalFolderPicker {
		t.Fatalf("folderPicker over confirm = %v, want modalFolderPicker", m.activeModal())
	}

	m.themePicker = true
	if m.activeModal() != modalThemePicker {
		t.Fatalf("themePicker over folderPicker = %v, want modalThemePicker", m.activeModal())
	}

	m.menu.kind = menuCommands
	if m.activeModal() != modalOverlay {
		t.Fatalf("menu over themePicker = %v, want modalOverlay", m.activeModal())
	}
}
