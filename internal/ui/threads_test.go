package ui

import (
	"context"
	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/mailbox"
	"strings"
	"testing"
)

func TestConversationOpensOriginalAndSentReply(t *testing.T) {
	m := fixture(t)
	cmd := m.openThread()
	if cmd == nil || !m.thread.open || m.thread.folder != "All" {
		t.Fatal("conversation did not use All mail")
	}
	n, _ := m.Update(cmd())
	m = n.(Model)
	if len(m.thread.entries) != 3 || m.thread.active != 2 || m.thread.total != 3 {
		t.Fatal("conversation incomplete")
	}
	m, cmd = key(m, "{")
	if cmd == nil {
		t.Fatal("sent reply did not load")
	}
	n, _ = m.Update(cmd())
	m = n.(Model)
	if m.visibleLetter().From != "You" || !strings.Contains(m.viewport.View(), "Quoted history") {
		t.Fatal("sent reply or folded quote missing")
	}
	m, _ = key(m, "r")
	if m.compose[0].Value() != "mira@example.com" {
		t.Fatal("reply to own sent message targeted self")
	}
	m.mode = modeMail
	m, cmd = key(m, "{")
	n, _ = m.Update(cmd())
	m = n.(Model)
	if !strings.Contains(m.visibleLetter().Body, "quiet cabin") {
		t.Fatal("original email missing")
	}
	if m.letter.UID != 9 {
		t.Fatal("conversation changed the inbox selection")
	}
	// Mutations have no ambiguous target while browsing the conversation.
	m, cmd = key(m, "#")
	if cmd != nil || m.confirm != confirmNone {
		t.Fatal("thread opened ambiguous trash action")
	}
	m, _ = key(m, "r")
	if m.compose[0].Value() != "mira@example.com" || m.replyID != "first@example.com" {
		t.Fatal("reply targeted the wrong message")
	}
}
func TestThreadResponsesCannotReplaceAnotherMessage(t *testing.T) {
	m := fixture(t)
	cmd := m.openThread()
	response := cmd()
	m.resetThread()
	n, _ := m.Update(response)
	if n.(Model).thread.open {
		t.Fatal("late lookup reopened conversation")
	}
	n, _ = m.Update(threadReadResult{token: m.thread.readToken - 1, letter: mailbox.Letter{Body: "stale"}})
	if n.(Model).thread.letter != nil {
		t.Fatal("stale body appeared")
	}
}

func TestClickConversationHeaderOpensThatReply(t *testing.T) {
	m := fixture(t)
	cmd := m.openThread()
	n, _ := m.Update(cmd())
	m = n.(Model)
	row := -1
	for y, index := range m.thread.hitRows {
		if index == 0 {
			row = y
			break
		}
	}
	if row < 0 {
		t.Fatal("original header not clickable")
	}
	top := m.readerBodyTop()
	n, cmd = m.Update(tea.MouseMsg{X: m.width - 10, Y: top + row - m.viewport.YOffset, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	m = n.(Model)
	if cmd == nil || m.thread.active != 0 || m.busy {
		t.Fatal("header click did not preview original")
	}
}

func TestCachedConversationAndOlderRepliesWorkOffline(t *testing.T) {
	m := cachedStartup(t)
	all, _ := mailbox.NewDemo().Thread("All", "900", 0, 0)
	m.store.SaveThread("All", "900", 0, mailbox.Thread{Entries: all.Entries[2:], Total: 3, NextBefore: 1003, Validity: 1})
	m.store.SaveThread("All", "900", 1003, mailbox.Thread{Entries: all.Entries[:2], Total: 3, Validity: 1})
	first, _ := mailbox.NewDemo().Read(context.Background(), "All", all.Entries[0].Message)
	m.store.SaveLetter("All", first)
	_ = m.openThread()
	if !m.thread.open || len(m.thread.entries) != 1 {
		t.Fatal("cached thread did not open offline")
	}
	m, cmd := key(m, "o")
	if cmd != nil || len(m.thread.entries) != 3 {
		t.Fatal("older cached headers not loaded offline")
	}
	m, cmd = key(m, "g")
	if cmd == nil {
		t.Fatal("original body was not requested")
	}
	n, _ := m.Update(cmd())
	m = n.(Model)
	if m.visibleLetter() == nil || !strings.Contains(m.visibleLetter().Body, "quiet cabin") {
		t.Fatal("cached original not readable offline")
	}
}
func TestFormattedQuotesKeepOriginalText(t *testing.T) {
	body := "New reply\n\nOn Monday, Mira wrote:\n> Original words\n>\n> On Sunday, You wrote:\n>> Earlier words"
	view := renderReply(body, 30, false)
	if strings.Contains(view, ">>") || !strings.Contains(view, "Original words") || !strings.Contains(view, "Earlier words") {
		t.Fatal("original history lost or still nested")
	}
	folded := renderReply(body, 30, true)
	if !strings.Contains(folded, "New reply") || strings.Contains(folded, "Original words") || !strings.Contains(folded, "v expand") {
		t.Fatal("quoted history fold failed")
	}
}
