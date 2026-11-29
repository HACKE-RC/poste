package ui

import (
	"context"
	"errors"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/mailbox"
	"github.com/hacke-rc/poste/internal/notify"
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

// heldReads is a provider whose message reads wait until the test releases
// them or their caller abandons them.
type heldReads struct {
	mailbox.Service
	started chan heldRead
	release chan struct{}
}

type heldRead struct {
	uid uint32
	ctx context.Context
}

func (h *heldReads) Read(ctx context.Context, folder string, message mailbox.Message) (mailbox.Letter, error) {
	h.started <- heldRead{message.UID, ctx}
	select {
	case <-h.release:
		return h.Service.Read(ctx, folder, message)
	case <-ctx.Done():
		return mailbox.Letter{}, ctx.Err()
	}
}

// holdReads puts a connected account whose reads never finish by themselves
// behind the fixture's mailbox.
func holdReads(t *testing.T) (Model, *heldReads) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("POSTE_NO_IMAGES", "1")
	m := fixture(t)
	m.demo, m.online = false, true
	provider := &heldReads{Service: m.service, started: make(chan heldRead, 32), release: make(chan struct{})}
	t.Cleanup(func() { close(provider.release) })
	m.service = provider
	return m, provider
}

// start runs cmd and every command it batches, as the Bubble Tea runtime does.
func start(cmd tea.Cmd, results chan<- tea.Msg) {
	if cmd == nil {
		return
	}
	go func() {
		msg := cmd()
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, each := range batch {
				start(each, results)
			}
			return
		}
		results <- msg
	}()
}

// startedReads waits for count provider reads and returns their contexts by UID.
func startedReads(t *testing.T, provider *heldReads, count int) map[uint32]context.Context {
	t.Helper()
	reads := map[uint32]context.Context{}
	for range count {
		select {
		case read := <-provider.started:
			reads[read.uid] = read.ctx
		case <-time.After(5 * time.Second):
			t.Fatalf("only %d of %d reads reached the provider", len(reads), count)
		}
	}
	return reads
}

func TestMessageReadIsAbandonedWhenTheReaderLeavesIt(t *testing.T) {
	m, provider := holdReads(t)
	results := make(chan tea.Msg, 32)
	open := func() map[uint32]context.Context {
		m.preview()
		next, cmd := m.Update(previewTick(m.previewToken))
		m = next.(Model)
		start(cmd, results)
		return startedReads(t, provider, 4) // the message and the three after it
	}
	shown, following := m.messages[0].UID, m.messages[1].UID
	first := open()
	// A refresh asks for the message that is already loading.
	again := open()
	if first[shown].Err() != nil || again[shown].Err() != nil {
		t.Fatal("asking again for the loading message abandoned its read")
	}
	m, _ = key(m, "j")
	if first[shown].Err() == nil || again[shown].Err() == nil {
		t.Fatal("provider still reads a message the reader moved away from")
	}
	if first[following].Err() != nil {
		t.Fatal("moving onto a message abandoned its speculative read")
	}
	m.folder = 1
	next, _ := m.Update(tea.WindowSizeMsg{Width: 110, Height: 34})
	m = next.(Model)
	if first[following].Err() == nil {
		t.Fatal("speculative reads outlived the mailbox they were for")
	}
}

// The unread filter replaces the listing while the same message stays selected.
func TestReadTakenByAListingChangeIsStartedAgain(t *testing.T) {
	m, provider := holdReads(t)
	m.messages = m.messages[:1]
	uid := m.messages[0].UID
	results := make(chan tea.Msg, 4)
	m.preview()
	next, read := m.Update(previewTick(m.previewToken))
	m = next.(Model)
	start(read, results)
	first := startedReads(t, provider, 1)[uid]

	m.unreadFilter = true
	next, _ = m.Update(tea.WindowSizeMsg{Width: 110, Height: 34})
	m = next.(Model)
	next, retry := m.Update(<-results)
	m = next.(Model)
	if first.Err() == nil || m.failure || !m.reading {
		t.Fatalf("abandoned=%v, reader shows failure=%v %q, still loading=%v", first.Err() != nil, m.failure, m.status, m.reading)
	}
	start(retry, results)
	if again := startedReads(t, provider, 1)[uid]; again.Err() != nil {
		t.Fatal("message was read again on the abandoned context")
	}
}

func TestConversationReadIsAbandonedWhenTheConversationCloses(t *testing.T) {
	m := fixture(t)
	next, _ := m.Update(m.openThread()())
	m = next.(Model)
	provider := &heldReads{Service: m.service, started: make(chan heldRead, 4), release: make(chan struct{})}
	defer close(provider.release)
	m.service = provider
	m, read := key(m, "{")
	results := make(chan tea.Msg, 4)
	start(read, results)
	earlier := startedReads(t, provider, 1)
	var ctx context.Context
	for _, ctx = range earlier {
	}
	if ctx.Err() != nil {
		t.Fatal("conversation message was abandoned while it is being opened")
	}
	m, _ = key(m, "t")
	if m.thread.open || ctx.Err() == nil {
		t.Fatalf("closed conversation still reads its message: open=%v", m.thread.open)
	}
}

func TestAbandonedExcerptReadIsAskedAgainWhenTheSearchReturns(t *testing.T) {
	m, provider := holdReads(t)
	m.query = "headshot"
	m.messages = m.messages[:1]
	row := m.searchExcerptKey(m.messages[0])
	results := make(chan tea.Msg, 4)
	start(m.requestSearchExcerpts(), results)
	read := startedReads(t, provider, 1)[m.messages[0].UID]

	m.query = ""
	next, _ := m.Update(tea.WindowSizeMsg{Width: 110, Height: 34})
	m = next.(Model)
	if read.Err() == nil {
		t.Fatal("excerpt read kept running after the search was cleared")
	}
	next, _ = m.Update(<-results)
	m = next.(Model)

	m.query = "headshot"
	next, retry := m.Update(tea.WindowSizeMsg{Width: 110, Height: 34})
	m = next.(Model)
	if excerpt, recorded := m.searchExcerpts.rows[row]; recorded && excerpt.done {
		t.Fatalf("abandoned read was recorded as the message's excerpt: %+v", excerpt)
	}
	start(retry, results)
	if again := startedReads(t, provider, 1)[m.messages[0].UID]; again.Err() != nil {
		t.Fatal("returning search read its message on the abandoned context")
	}
}
