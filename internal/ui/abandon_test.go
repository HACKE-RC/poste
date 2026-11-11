package ui

import (
	"context"
	"errors"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/mailbox"
	"poste/internal/notify"
)

// searchProbe records the context of every search listing it is asked for.
type searchProbe struct {
	mailbox.Service
	searches []context.Context
}

func (p *searchProbe) ListPage(ctx context.Context, folder, query string, before, validity uint32, limit int) (mailbox.Page, error) {
	if query != "" {
		p.searches = append(p.searches, ctx)
	}
	return p.Service.ListPage(ctx, folder, query, before, validity, limit)
}

func TestSupersededSearchIsAbandoned(t *testing.T) {
	m := fixture(t)
	probe := &searchProbe{Service: m.service}
	m.service = probe
	m.query = "first"
	result := requireLoaded(t, m.loadPage(true))
	if len(probe.searches) != 1 || probe.searches[0].Err() != nil {
		t.Fatalf("search was not started with a live context: %d", len(probe.searches))
	}
	next, _ := m.Update(result)
	m = next.(Model)
	first := probe.searches[0]
	if first.Err() != nil {
		t.Fatal("displayed search was abandoned, stopping its later pages")
	}
	m.query = "second"
	requireLoaded(t, m.loadPage(true))
	second := probe.searches[len(probe.searches)-1]
	if first.Err() == nil || second.Err() != nil {
		t.Fatalf("replaced search still running=%v, current search abandoned=%v", first.Err() == nil, second.Err() != nil)
	}
	m, _ = key(m, "esc")
	m, _ = key(m, "esc")
	if m.query != "" || second.Err() == nil {
		t.Fatalf("search kept running after returning to the mailbox: query=%q", m.query)
	}
}

// endlessInbox never contains the message a notification points at. Its third
// page waits for the test before answering.
type endlessInbox struct {
	mailbox.Service
	pages   int
	reached chan struct{}
	resume  chan struct{}
}

func (f *endlessInbox) ListPage(_ context.Context, _, _ string, before, _ uint32, _ int) (mailbox.Page, error) {
	f.pages++
	if f.pages == 3 {
		close(f.reached)
		<-f.resume
	}
	next := uint32(1 << 20)
	if before != 0 {
		next = before - 1
	}
	return mailbox.Page{Messages: []mailbox.Message{{UID: next, Validity: 7, GmailID: "other"}}, Total: 1 << 20, NextBefore: next, Validity: 7}, nil
}

func TestAbandonedNotificationLookupStopsScanning(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("POSTE_NO_IMAGES", "1")
	m := fixture(t)
	m.demo, m.online = false, true
	m.email = "reader@example.test"
	m.folders = []mailbox.Folder{{Path: "INBOX", Role: mailbox.FolderInbox}}
	m.folder = 0
	inbox := &endlessInbox{Service: mailbox.NewDemo(), reached: make(chan struct{}), resume: make(chan struct{})}
	m.service = inbox
	lookup := m.acceptNotificationTarget(&notify.Target{AccountID: m.email, Folder: "INBOX", Message: mailbox.Message{UID: 31, Validity: 7, GmailID: "clicked"}})
	if lookup == nil {
		t.Fatal("click did not start locating its message")
	}
	found := make(chan tea.Msg, 1)
	go func() { found <- lookup() }()
	<-inbox.reached
	// The reader refreshes the mailbox instead of waiting for the message.
	m, _ = key(m, "R")
	close(inbox.resume)
	select {
	case msg := <-found:
		result, ok := msg.(notificationReadResult)
		if !ok || !errors.Is(result.err, context.Canceled) || inbox.pages != 3 {
			t.Fatalf("abandoned lookup read %d pages and ended with %#v", inbox.pages, msg)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("abandoned lookup kept paging through the mailbox")
	}
}
