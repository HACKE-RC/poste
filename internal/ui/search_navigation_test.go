package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/mailbox"
	"github.com/hacke-rc/poste/internal/terminaltext"
)

func searchNavigationFixture(t *testing.T) Model {
	t.Helper()
	m := fixture(t)
	m.width, m.height = 140, 36
	m.query = `"alpha beta" OR gamma is:unread -ignore`
	m.letter.HTML = ""
	m.letter.Attachments = nil
	m.letter.Body = "Alpha beta near the start.\n" + strings.Repeat("Filler line.\n", 50) + "Gamma near the end.\n" + strings.Repeat("Filler line.\n", 10)
	m.nextBefore, m.pageValidity = 100, 1
	m.updateBody()
	return m
}

func TestMailboxSearchNavigatesWithinOpenEmail(t *testing.T) {
	for _, focus := range []pane{paneList, paneReader} {
		m := searchNavigationFixture(t)
		m.focus = focus
		uid := m.visibleLetter().UID
		m, _ = key(m, "n")
		if m.pageIndex != 0 || m.visibleLetter().UID != uid || m.readerFind.query != "" || len(m.readerFind.matches) != 2 || m.readerFind.current != 0 {
			t.Fatalf("first n did not select the first parsed search term: %+v", m.readerFind)
		}
		m, _ = key(m, "n")
		if m.readerFind.current != 1 || m.viewport.YOffset() == 0 || !strings.Contains(terminaltext.Plain(m.viewport.View()), "Gamma") {
			t.Fatal("second n did not scroll to the next match")
		}
		m, _ = key(m, "n")
		if m.readerFind.current != 0 || m.pageIndex != 0 {
			t.Fatal("n did not wrap within the same email")
		}
		m, _ = key(m, "N")
		if m.readerFind.current != 1 {
			t.Fatal("N did not wrap backwards")
		}
		m, _ = key(m, "esc")
		m, _ = key(m, "esc")
		if m.query != "" || m.readerFind.mailboxQuery != "" {
			t.Fatal("match navigation changed double-Esc search clearing")
		}
	}
}

func TestMatchNavigationRespectsFindAndInputPrecedence(t *testing.T) {
	m := searchNavigationFixture(t)
	m.focus = paneReader
	m.updateReaderFind("Filler", true)
	m, _ = key(m, "n")
	if m.readerFind.query != "Filler" || m.readerFind.mailboxQuery != "" || m.readerFind.current != 1 {
		t.Fatal("mailbox search replaced explicit find-in-message")
	}
	m.startSearch()
	m.search.SetValue("")
	m, _ = key(m, "n")
	if m.search.Value() != "n" || m.readerFind.mailboxQuery != "" {
		t.Fatal("n in a search input navigated the reader")
	}
	m, _ = key(m, "esc")
	m.confirm = confirmTrash
	m, _ = key(m, "n")
	if m.confirm != confirmNone || m.readerFind.mailboxQuery != "" {
		t.Fatal("n did not cancel the confirmation before match navigation")
	}
}

func TestHiddenOnlySearchDoesNotPageOrCloseConversation(t *testing.T) {
	m := searchNavigationFixture(t)
	m.query = "headshot"
	m.letter.Body = "Conference news"
	m.letter.HTML = `<p>Conference news</p><img alt="Dylan headshot">`
	m.thread.open, m.thread.letter = true, m.letter
	m.updateBody()
	m, _ = key(m, "n")
	if !m.thread.open || m.pageIndex != 0 || len(m.readerFind.matches) != 0 || !strings.Contains(m.status, "search-match note") {
		t.Fatal("a hidden-only match changed pages or lost its explanation")
	}
}

func TestPagingControlKeysDoNotOpenPalette(t *testing.T) {
	for _, thread := range []bool{false, true} {
		m := searchNavigationFixture(t)
		m.focus = paneReader
		m.thread.open, m.thread.letter = thread, m.letter
		m, _ = key(m, "ctrl+n")
		if m.pageIndex != 1 || m.menu.kind != menuNone || m.thread.open {
			t.Fatal("Ctrl+N did not advance the mailbox page")
		}
		m, _ = key(m, "p")
		if m.pageIndex != 1 || m.menu.kind != menuNone {
			t.Fatal("obsolete p shortcut still has a page action")
		}
		m, _ = key(m, "ctrl+p")
		if m.pageIndex != 0 || m.menu.kind != menuNone {
			t.Fatal("Ctrl+P did not return to the previous page")
		}
		m, _ = key(m, "ctrl+k")
		if m.menu.kind != menuCommands {
			t.Fatal("Ctrl+K no longer opens the command palette")
		}
	}
}

func TestComposerKeepsRecipientShortcut(t *testing.T) {
	m := fixture(t)
	m.openDraft(mailbox.Draft{To: "test@example.test", Subject: "Synthetic", Body: "Message"})
	next, _ := m.Update(tea.KeyPressMsg{Code: 'n', Mod: tea.ModCtrl})
	m = next.(Model)
	if m.mode != modeCompose || m.menu.kind != menuRecipients {
		t.Fatal("mailbox paging stole the composer's recipient shortcut")
	}
}
