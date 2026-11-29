package ui

import (
	"context"
	"strings"
	"testing"

	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
	"github.com/hacke-rc/poste/internal/notify"
)

type notificationReaderFixture struct {
	mailbox.Service
	letter mailbox.Letter
}

func (f notificationReaderFixture) ListPage(context.Context, string, string, uint32, uint32, int) (mailbox.Page, error) {
	return mailbox.Page{Messages: []mailbox.Message{f.letter.Message}, Total: 1, Validity: f.letter.Validity}, nil
}

func (f notificationReaderFixture) Read(context.Context, string, mailbox.Message) (mailbox.Letter, error) {
	return f.letter, nil
}

func TestNotificationOpenClearsPreviousReaderSurface(t *testing.T) {
	for _, surface := range []string{"conversation", "attachment", "original HTML"} {
		t.Run(surface, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			t.Setenv("XDG_CACHE_HOME", t.TempDir())
			t.Setenv("POSTE_NO_IMAGES", "1")
			m := fixture(t)
			m.demo, m.online = false, true
			m.prefs.RenderImages, m.prefs.OriginalHTML, m.prefs.MarkRead = false, false, false
			m.prefs.RemoteImages = account.RemoteImagesNever
			m.email = "reader@example.test"
			m.folders = []mailbox.Folder{{Path: "INBOX", Role: mailbox.FolderInbox}}
			m.folder = 0
			target := mailbox.Letter{
				Message: mailbox.Message{UID: 31, Validity: 7, GmailID: "clicked", From: "Clicked sender", Address: "clicked@example.test", Subject: "Clicked subject"},
				Body:    "The clicked notification message.", HTMLKnown: true,
			}
			m.service = notificationReaderFixture{Service: mailbox.NewDemo(), letter: target}
			old := mailbox.Letter{Message: mailbox.Message{UID: 99, Validity: 7}, Body: "OLD READER CONTENT"}
			m.letter = &old
			var cancelled context.Context
			switch surface {
			case "conversation":
				m.thread = conversationView{open: true, readToken: 23, token: 22, letter: &old}
			case "attachment":
				var cancel context.CancelFunc
				cancelled, cancel = context.WithCancel(context.Background())
				m.attachments = attachmentView{open: true, reading: true, token: 24, parts: []mailbox.Attachment{{Name: "old.txt"}}, cancel: cancel}
			case "original HTML":
				var cancel context.CancelFunc
				cancelled, cancel = context.WithCancel(context.Background())
				m.html = htmlView{original: true, loading: true, token: 25, content: old.Body, cancel: cancel}
			}
			m.readerFind.editing, m.readerFind.query = true, "OLD"
			m.readerFind.input.SetValue("OLD")
			m.selection = readerSelection{active: true, dragged: true, rows: []string{old.Body}}
			threadToken, attachmentToken, htmlToken := m.thread.readToken, m.attachments.token, m.html.token
			cmd := m.acceptNotificationTarget(&notify.Target{AccountID: m.email, Folder: "INBOX", Message: mailbox.Message{UID: 31, Validity: 7, GmailID: "clicked"}})
			if cmd == nil {
				t.Fatal("click did not start opening the requested message")
			}
			if m.visibleLetter() != nil || m.attachments.open || m.html.original || m.readerFind.editing || m.readerFind.query != "" || m.selection.active {
				t.Fatal("old reader surface remained active while opening notification")
			}
			if cancelled != nil && cancelled.Err() == nil {
				t.Fatal("previous reader work was not cancelled")
			}
			next, _ := m.Update(cmd())
			m = next.(Model)
			// Results already in flight must not restore an old reader surface.
			m.acceptThreadRead(threadReadResult{token: threadToken, letter: old})
			m.acceptAttachment(attachmentResult{token: attachmentToken, body: old.Body})
			m.acceptHTML(htmlResult{token: htmlToken, content: old.Body})
			visible := m.visibleLetter()
			if visible == nil || visible.GmailID != target.GmailID || visible.Address != target.Address || visible.Body != target.Body {
				t.Fatalf("notification did not become the visible reply target: %+v", visible)
			}
			if body := m.viewport.View(); !strings.Contains(body, target.Body) || strings.Contains(body, old.Body) {
				t.Fatalf("reader displayed the wrong message: %s", body)
			}
			if m.attachments.open || m.html.original || m.thread.open {
				t.Fatal("late response restored the previous reader mode")
			}
		})
	}
}

type notificationNativeFixture struct {
	notificationReaderFixture
	pages int
}

func (f *notificationNativeFixture) Folders() ([]mailbox.Folder, error) {
	return []mailbox.Folder{{Path: "INBOX", Role: mailbox.FolderInbox}}, nil
}

func (f *notificationNativeFixture) ListPage(ctx context.Context, folder, query string, before, validity uint32, limit int) (mailbox.Page, error) {
	f.pages++
	return f.notificationReaderFixture.ListPage(ctx, folder, query, before, validity, limit)
}

func TestUnifiedNotificationCheckScansEveryNativeInbox(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	m := fixture(t)
	m.demo, m.online, m.email = false, true, allAccountsKey
	m.identities = []account.Identity{{Email: "a@example.test"}, {Email: "b@example.test", Provider: account.MicrosoftProvider}}
	first := &notificationNativeFixture{notificationReaderFixture: notificationReaderFixture{letter: mailbox.Letter{Message: mailbox.Message{UID: 1, Validity: 1, GmailID: "a"}}}}
	second := &notificationNativeFixture{notificationReaderFixture: notificationReaderFixture{letter: mailbox.Letter{Message: mailbox.Message{UID: 1, Validity: 1, RemoteID: "b"}}}}
	m.service = mailbox.NewUnified([]*mailbox.UnifiedSource{{Key: m.identities[0].Key(), Service: first}, {Key: m.identities[1].Key(), Service: second}})
	m.folders = []mailbox.Folder{{Path: "inbox", Role: mailbox.FolderInbox}}
	m.loadToken = 4
	cmd := m.checkNotificationPage(loaded{token: 4, request: pageRequest{folder: "inbox"}})
	if cmd == nil {
		t.Fatal("unified Inbox skipped notifications")
	}
	result := cmd().(notificationCheckResult)
	if result.err != nil || first.pages != 1 || second.pages != 1 {
		t.Fatalf("native scans: first=%d second=%d error=%v", first.pages, second.pages, result.err)
	}
}
