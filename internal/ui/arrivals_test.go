package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/hacke-rc/poste/internal/mailbox"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// A refresh of the Inbox that brings newer mail announces it in a toast; a
// refresh with nothing newer, such as a message coming back after an undo,
// announces nothing.
func TestInboxRefreshAnnouncesNewMail(t *testing.T) {
	m := fixture(t)
	if !m.inboxOpen() {
		t.Fatal("setup: the fixture does not open an Inbox")
	}
	m.displayedKey = m.pageKey()
	m.pendingKey = m.displayedKey
	m.loadToken = 7
	refresh := func(m Model, messages []mailbox.Message) Model {
		next, _ := m.Update(loaded{
			token:   m.loadToken,
			request: pageRequest{token: m.loadToken, folder: m.folderPath(), key: m.pendingKey},
			page:    mailbox.Page{Messages: messages, Total: len(messages)},
		})
		return next.(Model)
	}
	old := append([]mailbox.Message(nil), m.messages...)
	newest := old[0].Date
	for _, msg := range old {
		if msg.Date.After(newest) {
			newest = msg.Date
		}
	}

	// An older message coming back is not new mail.
	back := old[len(old)-1]
	back.UID, back.GmailID, back.RemoteID = 9001, "back", ""
	back.Date = newest.Add(-time.Hour)
	if m = refresh(m, append([]mailbox.Message{back}, old...)); len(m.toasts) != 0 {
		t.Fatalf("an older message was announced: %+v", m.toasts)
	}

	arrival := old[0]
	arrival.UID, arrival.GmailID, arrival.RemoteID = 9002, "new", ""
	arrival.From, arrival.Subject, arrival.Date = "Mira Chen", "Lunch?", newest.Add(time.Minute)
	m = refresh(m, append([]mailbox.Message{arrival, back}, old...))
	if len(m.toasts) != 1 || m.toasts[0].text != "Mira Chen · Lunch?" || m.toasts[0].kind != toastMail {
		t.Fatalf("one arrival showed %+v", m.toasts)
	}

	// Clicking it opens that message in the reader.
	m.width, m.height = 120, 34
	m.toasts[0].born = time.Now().Add(-time.Second)
	m.focus, m.cursor = paneList, len(m.messages)-1
	frame := strings.Split(ansi.Strip(m.frame()), "\n")
	y, x := -1, -1
	for i, line := range frame {
		if j := strings.Index(line, "Mira Chen · Lunch?"); j >= 0 {
			y, x = i, ansi.StringWidth(line[:j])
		}
	}
	if y < 0 {
		t.Fatalf("the toast is not on screen:\n%s", strings.Join(frame, "\n"))
	}
	next, cmd := m.Update(mouseMsg{X: x, Y: y, Button: tea.MouseLeft, Action: mousePress})
	m = runCmds(next.(Model), cmd)
	if item, ok := m.selected(); !ok || item.GmailID != "new" || m.focus != paneReader || len(m.toasts) != 0 {
		t.Fatalf("clicking the toast selected %+v, focus %v, toasts %d", item, m.focus, len(m.toasts))
	}

	// The same list again is not new mail; two arrivals are counted.
	m.toasts = nil
	if m = refresh(m, m.messages); len(m.toasts) != 0 {
		t.Fatalf("an unchanged refresh was announced: %+v", m.toasts)
	}
	second, third := arrival, arrival
	second.UID, second.GmailID, second.Date = 9003, "n2", arrival.Date.Add(time.Minute)
	third.UID, third.GmailID, third.Date = 9004, "n3", arrival.Date.Add(2*time.Minute)
	m.prefs.HideEmailAddresses = true
	if m = refresh(m, append([]mailbox.Message{third, second}, m.messages...)); len(m.toasts) != 1 || m.toasts[0].text != "2 new messages" {
		t.Fatalf("two arrivals showed %+v", m.toasts)
	}
	if strings.Contains(m.toasts[0].text, "Mira") {
		t.Fatal("a hidden sender was shown")
	}

	// Another folder is not announced.
	m.toasts = nil
	for i, f := range m.folders {
		if f.Role != mailbox.FolderInbox {
			m.folder = i
			break
		}
	}
	m.displayedKey = m.pageKey()
	m.pendingKey = m.displayedKey
	fourth := third
	fourth.UID, fourth.GmailID, fourth.Date = 9005, "n4", third.Date.Add(time.Minute)
	if m = refresh(m, append([]mailbox.Message{fourth}, m.messages...)); len(m.toasts) != 0 {
		t.Fatalf("a refresh outside the Inbox was announced: %+v", m.toasts)
	}
}
