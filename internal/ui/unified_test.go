package ui

import (
	"github.com/charmbracelet/x/ansi"
	"github.com/hacke-rc/poste/internal/mailbox"
	"strings"
	"testing"
)

func TestAllAccountsCachedViewSwitchReplyAndSelection(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.displayedKey = m.pageKey()
	m.width = 140
	m.height = 35
	m.prefs.MarkRead = false
	m.switchAccount("work@gmail.com")
	m.folders, _ = m.service.Folders()
	p, _ := m.service.List("INBOX", "", 20)
	m.messages = p.Messages
	m.total = p.Total
	m.busy = false
	m.switchAccount("you@gmail.com")
	m.busy = false
	m.syncing = false
	cmd := m.openAllAccounts()
	if cmd == nil || m.email != allAccountsKey || len(m.messages) == 0 {
		t.Fatal("cached inbox not displayed immediately")
	}
	seen := map[string]bool{}
	uids := map[uint32]bool{}
	for _, msg := range m.messages {
		if msg.Source == nil || uids[msg.UID] {
			t.Fatal("source identities collided")
		}
		uids[msg.UID] = true
		seen[msg.Source.Account] = true
	}
	if len(seen) != 2 {
		t.Fatal("did not combine accounts", seen)
	}
	service := m.service.(*mailbox.Unified)
	page, err := service.List("inbox", "", 20)
	if err != nil {
		t.Fatal(err)
	}
	m.applyPage(page)
	for i, msg := range m.messages {
		if msg.Source.Account == "work@gmail.com" {
			m.cursor = i
			break
		}
	}
	m.preview()
	if m.letter == nil || m.letter.Source.Account != "work@gmail.com" {
		t.Fatal("reader loaded wrong account")
	}
	if !strings.Contains(ansi.Strip(m.reader(m.readerWidth(), m.contentHeight())), "account work@gmail.com") {
		t.Fatal("reader does not identify account")
	}
	m.startCompose(true)
	if m.email != "work@gmail.com" || m.mode != modeCompose || m.replyID == "" {
		t.Fatal("reply uses wrong sending account", m.email, m.mode)
	}
	m.mode = modeMail
	m.busy = false
	m.openAllAccounts()
	if m.email != allAccountsKey {
		t.Fatal("cannot return to combined inbox")
	}
	m.switchAccount("you@gmail.com")
	if m.email != "you@gmail.com" {
		t.Fatal("cannot return to own inbox")
	}
}
func TestUnifiedTrashIsOptimisticAndUndoable(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.prefs.MarkRead = false
	m.openAllAccounts()
	p, err := m.service.List("inbox", "", 20)
	if err != nil {
		t.Fatal(err)
	}
	m.applyPage(p)
	m.syncing = false
	before := len(m.messages)
	uid := m.messages[0].UID
	cmd := m.move(mailbox.FolderTrash)
	if len(m.messages) != before-1 || m.messages[0].UID == uid {
		t.Fatal("trash waited for provider")
	}
	m.acceptBatch(batchResultFrom(t, cmd))
	if len(m.history) != 1 || !canUndo(m.history[0]) {
		t.Fatal("combined action lost undo")
	}
	cmd = m.undoAction(-1)
	if cmd == nil {
		t.Fatal("undo unavailable")
	}
	resultUndo := cmd().(undoResult)
	if len(resultUndo.failures) != 0 {
		t.Fatal(resultUndo.failures)
	}
}
