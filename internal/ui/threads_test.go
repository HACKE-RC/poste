package ui

import (
	tea "charm.land/bubbletea/v2"
	"context"
	"github.com/hacke-rc/poste/internal/mailbox"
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
	m, _ = key(m, "r")
	if m.compose[0].Value() != "mira@example.com" || m.replyID != "first@example.com" {
		t.Fatal("reply targeted the wrong message")
	}
}

func TestConversationActionKeys(t *testing.T) {
	openConv := func(t *testing.T) Model {
		t.Helper()
		m := fixture(t)
		cmd := m.openThread()
		n, _ := m.Update(cmd())
		return n.(Model)
	}

	t.Run("compose", func(t *testing.T) {
		m := openConv(t)
		m, _ = key(m, "c")
		if m.mode != modeCompose || m.replyID != "" || m.compose[0].Value() != "" {
			t.Fatalf("c in conversation did not open new message composer: mode=%v replyID=%q to=%q", m.mode, m.replyID, m.compose[0].Value())
		}
	})

	t.Run("star and unread", func(t *testing.T) {
		m := openConv(t)
		wasStarred := m.messages[m.cursor].Starred
		m, cmd := key(m, "s")
		if cmd == nil || !m.thread.open {
			t.Fatal("s did not star active conversation message")
		}
		m = runCmds(m, cmd)
		if m.messages[m.cursor].Starred == wasStarred || m.thread.entries[m.thread.active].Starred == wasStarred || m.visibleLetter().Starred == wasStarred {
			t.Fatalf("s did not toggle star: list=%v thread=%v letter=%v", m.messages[m.cursor].Starred, m.thread.entries[m.thread.active].Starred, m.visibleLetter().Starred)
		}

		wasUnread := m.messages[m.cursor].Unread
		m, cmd = key(m, "u")
		if cmd == nil || !m.thread.open {
			t.Fatal("u did not toggle read state on active conversation message")
		}
		m = runCmds(m, cmd)
		if m.messages[m.cursor].Unread == wasUnread || m.thread.entries[m.thread.active].Unread == wasUnread || m.visibleLetter().Unread == wasUnread {
			t.Fatalf("u did not toggle unread: list=%v thread=%v letter=%v", m.messages[m.cursor].Unread, m.thread.entries[m.thread.active].Unread, m.visibleLetter().Unread)
		}
	})

	t.Run("star and unread target navigated conversation message", func(t *testing.T) {
		m := openConv(t)
		m, cmd := key(m, "{")
		if cmd == nil {
			t.Fatal("failed to navigate to earlier conversation message")
		}
		n, _ := m.Update(cmd())
		m = n.(Model)
		if sameMessage(m.thread.entries[m.thread.active].Message, m.messages[m.cursor]) {
			t.Fatal("active conversation message still matches selected list message")
		}

		selectedStarred := m.messages[m.cursor].Starred
		selectedUnread := m.messages[m.cursor].Unread
		activeStarred := m.thread.entries[m.thread.active].Starred
		activeUnread := m.thread.entries[m.thread.active].Unread

		m, cmd = key(m, "s")
		if cmd == nil || !m.thread.open {
			t.Fatal("s did not star navigated conversation message")
		}
		m = runCmds(m, cmd)
		if m.messages[m.cursor].Starred != selectedStarred {
			t.Fatal("s mutated selected inbox message instead of navigated conversation message")
		}
		if m.thread.entries[m.thread.active].Starred == activeStarred || m.visibleLetter().Starred == activeStarred {
			t.Fatalf("s did not toggle navigated message star: entry=%v letter=%v", m.thread.entries[m.thread.active].Starred, m.visibleLetter().Starred)
		}

		m, cmd = key(m, "u")
		if cmd == nil || !m.thread.open {
			t.Fatal("u did not toggle read state on navigated conversation message")
		}
		m = runCmds(m, cmd)
		if m.messages[m.cursor].Unread != selectedUnread {
			t.Fatal("u mutated selected inbox message instead of navigated conversation message")
		}
		if m.thread.entries[m.thread.active].Unread == activeUnread || m.visibleLetter().Unread == activeUnread {
			t.Fatalf("u did not toggle navigated message unread: entry=%v letter=%v", m.thread.entries[m.thread.active].Unread, m.visibleLetter().Unread)
		}
	})

	t.Run("archive", func(t *testing.T) {
		m := openConv(t)
		archivedUID := m.messages[m.cursor].UID
		m, cmd := key(m, "e")
		if cmd == nil {
			t.Fatal("e in Inbox conversation did not archive")
		}
		m = runCmds(m, cmd)
		if m.thread.open {
			t.Fatal("archiving did not close the conversation")
		}
		for _, item := range m.messages {
			if item.UID == archivedUID {
				t.Fatal("archived message still in Inbox")
			}
		}
	})

	t.Run("trash", func(t *testing.T) {
		m := openConv(t)
		trashedUID := m.messages[m.cursor].UID
		m, _ = key(m, "#")
		if m.confirm != confirmTrash {
			t.Fatalf("# in conversation did not open trash confirmation: confirm=%q", m.confirm)
		}
		// Cancelling keeps the conversation open.
		m, _ = key(m, "esc")
		if m.confirm != confirmNone || !m.thread.open {
			t.Fatal("cancelling trash closed the conversation")
		}
		// Confirming moves the message to Trash and closes the conversation.
		m, _ = key(m, "#")
		m, cmd := key(m, "enter")
		m = runCmds(m, cmd)
		if m.thread.open {
			t.Fatal("trashing did not close the conversation")
		}
		for _, item := range m.messages {
			if item.UID == trashedUID {
				t.Fatal("trashed message still in Inbox")
			}
		}
	})

	t.Run("respects busy", func(t *testing.T) {
		m := openConv(t)
		m.busy = true
		for _, k := range []string{"s", "u", "e", "#", "c"} {
			next, cmd := key(m, k)
			if cmd != nil || next.mode != modeMail || next.confirm != confirmNone {
				t.Fatalf("key %q acted while busy", k)
			}
		}
	})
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
	n, cmd = m.Update(mouseMsg{X: m.width - 10, Y: top + row - m.viewport.YOffset(), Action: mousePress, Button: tea.MouseLeft})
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

func TestAcceptThreadReadAppliesPendingFlags(t *testing.T) {
	t.Setenv("POSTE_NO_IMAGES", "1")
	m := fixture(t)
	cmd := m.openThread()
	n, _ := m.Update(cmd())
	m = n.(Model)

	m, cmd = key(m, "{")
	if cmd == nil {
		t.Fatal("failed to start reading earlier conversation message")
	}
	target := m.thread.entries[m.thread.active]
	m.pendingFlagValues = map[pendingFlag]bool{
		{uid: target.UID, flag: mailbox.FlagStarred}: true,
		{uid: target.UID, flag: mailbox.FlagSeen}:    false,
	}
	res := cmd().(threadReadResult)
	res.letter.Starred = false
	res.letter.Unread = false

	n, _ = m.Update(res)
	m = n.(Model)
	if m.thread.letter == nil {
		t.Fatal("thread letter not loaded")
	}
	if !m.thread.letter.Starred || !m.thread.letter.Unread {
		t.Fatalf("pending flags not applied to thread letter: starred=%v unread=%v", m.thread.letter.Starred, m.thread.letter.Unread)
	}
}
