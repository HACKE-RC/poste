package ui

import (
	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/mailbox"
	"poste/internal/notify"
	"strings"
	"testing"
)

func TestWorkflowOneShotDoesNotRearmPeriodicWork(t *testing.T) {
	m := privacyFixture(t)
	cmd, handled := m.workflowMessage(localWorkResult{})
	if !handled || cmd != nil {
		t.Fatal("one-shot connection work forked periodic chain")
	}
	cmd, handled = m.workflowMessage(localWorkResult{rearm: true})
	if !handled || cmd == nil {
		t.Fatal("periodic work did not retain its one timer")
	}
	m.unreadRegistry()
	m.unread.accounts[strings.ToLower(m.email)] = &accountUnread{counts: map[string]uint32{"INBOX": 3}, folders: m.folders}
	cmd, _ = m.workflowMessage(offlineReplayResult{generation: m.generation})
	if cmd != nil || m.folderUnreadBadge("INBOX") != "3" {
		t.Fatal("empty replay invalidated unread totals")
	}
}

func TestVimMovesAcrossSoftWrappedLinesAndBlocksHiddenEdits(t *testing.T) {
	m := privacyFixture(t)
	m.prefs.VimBindings = true
	text := strings.Repeat("long line ", 20) + "\nnext line"
	m.openDraft(mailbox.Draft{Body: text})
	m.focusCompose(2)
	m.body.SetWidth(20)
	m.vimSet(text, 0)
	m, _ = key(m, "esc")
	m, _ = key(m, "j")
	if m.body.Line() != 1 {
		t.Fatal("j stopped at a visual wrap rather than next logical line")
	}
	before := m.body.Value()
	for _, keyType := range []tea.KeyType{tea.KeyCtrlU, tea.KeyCtrlW, tea.KeyCtrlH} {
		next, _ := m.Update(tea.KeyMsg{Type: keyType})
		m = next.(Model)
	}
	if m.body.Value() != before {
		t.Fatal("normal mode allowed untracked textarea edits")
	}
	m.executeCommand("compose-close")
	if m.confirm != confirmDraft {
		t.Fatal("palette close was swallowed by Vim Escape")
	}
}

func TestNotificationReadCanRetryAfterFastAccountRoundTrip(t *testing.T) {
	m := privacyFixture(t)
	m.accountViews = map[string]*Model{}
	personal := m.email
	m.notificationTarget = &notify.Target{AccountID: personal, Folder: m.folderPath(), Message: m.messages[0]}
	m.notificationOpening = true
	m.switchAccount("work@gmail.com")
	m.busy = false
	m.switchAccount(personal)
	if m.notificationOpening || m.notificationTarget == nil {
		t.Fatal("account restoration wedged notification opening")
	}
}
