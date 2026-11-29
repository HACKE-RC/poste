package ui

import (
	"github.com/hacke-rc/poste/internal/mailbox"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestReplyTargetIsVisibleAndParentShortcutOpensIt(t *testing.T) {
	m := fixture(t)
	cmd := m.openThread()
	n, _ := m.Update(cmd())
	m = n.(Model)
	view := m.frame()
	if !strings.Contains(view, "Reply to #2 · You") || !strings.Contains(view, "#3 Mira Chen") {
		t.Fatal("reply relationship not visible")
	}
	m, cmd = key(m, "P")
	if m.thread.active != 1 || cmd == nil {
		t.Fatal("parent shortcut did not open actual parent")
	}
	n, _ = m.Update(cmd())
	m = n.(Model)
	if !strings.Contains(m.frame(), "Reply to #1 · Mira Chen") {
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
	if !strings.Contains(m.frame(), "Conversation start · 1 reply") {
		t.Fatal("starting message does not count the reply it received")
	}
	// The reply hangs under the starting message, which the tree draws first.
	row := -1
	for i, r := range m.threadRows(m.viewport.Width(), true) {
		if strings.Contains(ansi.Strip(r.text), "╰── #2 You") {
			row = i
			break
		}
	}
	if row < 0 {
		t.Fatal("reply not drawn under the starting message")
	}
	line := -1
	for y, target := range m.thread.hitRows {
		if target == 1 {
			line = y
		}
	}
	if line < 0 {
		t.Fatal("reply link missing")
	}
	m.viewport.SetYOffset(line)
	n, cmd = m.Update(mouseMsg{X: m.width - 10, Y: m.readerBodyTop() + line - m.viewport.YOffset(), Action: mousePress, Button: tea.MouseLeft})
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
	n, cmd = m.Update(mouseMsg{X: m.width - 10, Y: m.readerBodyTop() - 3, Action: mousePress, Button: tea.MouseLeft})
	if n.(Model).thread.active != 1 || cmd == nil {
		t.Fatal("pinned parent link not clickable")
	}
}

// Two replies to the same message are siblings in the tree; the one after
// the open message is drawn below its body.
func TestConversationTreeDrawsBranches(t *testing.T) {
	m := fixture(t)
	cmd := m.openThread()
	n, _ := m.Update(cmd())
	m = n.(Model)
	m.thread.links = []mailbox.ReplyLink{{Parent: -1, State: mailbox.ReplyNone}, {Parent: 0, State: mailbox.ReplyLinked}, {Parent: 0, State: mailbox.ReplyLinked}}
	m.thread.active = 1
	text := func(after bool) (out []string) {
		for _, r := range m.threadRows(m.viewport.Width(), after) {
			if r.target >= 0 {
				out = append(out, strings.SplitN(ansi.Strip(r.text), " · ", 2)[0])
			}
		}
		return out
	}
	if got := strings.Join(text(false), "|"); got != "#1 Mira Chen|├── #2 You" {
		t.Fatalf("rows above the open reply = %q", got)
	}
	if got := strings.Join(text(true), "|"); got != "╰── #3 Mira Chen" {
		t.Fatalf("rows below the open reply = %q", got)
	}
}
