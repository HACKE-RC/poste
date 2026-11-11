package ui

import (
	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/mailbox"
	"strings"
	"testing"
)

func TestReplyTargetIsVisibleAndParentShortcutOpensIt(t *testing.T) {
	m := fixture(t)
	cmd := m.openThread()
	n, _ := m.Update(cmd())
	m = n.(Model)
	view := m.View()
	if !strings.Contains(view, "Reply to #2 · You") || !strings.Contains(view, "#3 Mira Chen") {
		t.Fatal("reply relationship not visible")
	}
	m, cmd = key(m, "P")
	if m.thread.active != 1 || cmd == nil {
		t.Fatal("parent shortcut did not open actual parent")
	}
	n, _ = m.Update(cmd())
	m = n.(Model)
	if !strings.Contains(m.View(), "Reply to #1 · Mira Chen") {
		t.Fatal("new parent label missing")
	}
}

func TestSelfReferencingFirstMessageShowsItsDirectReplies(t *testing.T) {
	m := fixture(t)
	cmd := m.openThread()
	n, _ := m.Update(cmd())
	m = n.(Model)
	root := &m.thread.entries[0].Message
	root.InReplyTo = root.MessageID
	root.References = "<" + root.MessageID + ">"
	m.thread.links = mailbox.ReplyLinks(m.thread.entries)
	m, cmd = key(m, "g")
	n, _ = m.Update(cmd())
	m = n.(Model)
	if m.thread.links[0].Parent != -1 || m.thread.links[0].State != mailbox.ReplySelf {
		t.Fatal("self-reference became a parent")
	}
	if !strings.Contains(m.View(), "Conversation start · 1 reply") || !strings.Contains(m.View(), "Replied by #2 · You") {
		t.Fatal("starting message does not show the reply it received")
	}
	row := -1
	for i, r := range m.threadRows(m.viewport.Width, false) {
		if strings.Contains(r.text, "Replied by #2") {
			row = i
			break
		}
	}
	if row < 0 {
		t.Fatal("reply link missing")
	}
	n, cmd = m.Update(tea.MouseMsg{X: m.width - 10, Y: m.readerBodyTop() + row - m.viewport.YOffset, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if cmd == nil || n.(Model).thread.active != 1 {
		t.Fatal("reply link not clickable")
	}
	// A partial history cannot claim that its first loaded message starts the conversation.
	m.thread.before = 1001
	m.thread.total = 50
	if m.replyLabel(0) == "Conversation start" {
		t.Fatal("partial history mislabeled as conversation start")
	}
}
func TestClickPinnedReplyTargetOpensParent(t *testing.T) {
	m := fixture(t)
	cmd := m.openThread()
	n, _ := m.Update(cmd())
	m = n.(Model)
	n, cmd = m.Update(tea.MouseMsg{X: m.width - 10, Y: m.readerBodyTop() - 3, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if n.(Model).thread.active != 1 || cmd == nil {
		t.Fatal("pinned parent link not clickable")
	}
}
