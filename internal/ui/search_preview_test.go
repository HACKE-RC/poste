package ui

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/mailbox"
)

type previewSearchMailbox struct {
	mailbox.Service
	local func(context.Context) (mailbox.Page, error)
	live  func(context.Context) (mailbox.Page, error)
	reads atomic.Int32
	flags atomic.Int32
}

func (p *previewSearchMailbox) SearchPreview(ctx context.Context, _, _ string, _ int) (mailbox.Page, error) {
	return p.local(ctx)
}

func (p *previewSearchMailbox) ListPage(ctx context.Context, _, _ string, _, _ uint32, _ int) (mailbox.Page, error) {
	return p.live(ctx)
}

func (p *previewSearchMailbox) Read(context.Context, string, mailbox.Message) (mailbox.Letter, error) {
	p.reads.Add(1)
	return mailbox.Letter{}, errors.New("unexpected speculative provider read")
}

func (p *previewSearchMailbox) Flag(string, mailbox.Message, mailbox.Flag, bool) error {
	p.flags.Add(1)
	return nil
}

func localPreviewFixture(t *testing.T) (Model, *previewSearchMailbox) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	m := fixture(t)
	m.demo = false // demo reader shortcuts are synchronous; this tests async live flow
	m.online = true
	m.query = "alpha"
	m.search.SetValue(m.query)
	m.prefs.MarkRead = true
	store, err := mailbox.OpenStore(m.email)
	if err != nil {
		t.Fatal(err)
	}
	m.store = store
	p := &previewSearchMailbox{Service: m.service}
	m.service = p
	return m, p
}

func awaitSearchResult[T any](t *testing.T, results <-chan tea.Msg) T {
	t.Helper()
	select {
	case msg := <-results:
		if result, ok := msg.(T); ok {
			return result
		}
		t.Fatalf("unexpected search response %T", msg)
	case <-time.After(5 * time.Second):
		t.Fatal("search response did not arrive")
	}
	var zero T
	return zero
}

// Only used for cached excerpt commands, which must not contain provider work.
func settleLocalPreview(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	queue := []tea.Cmd{cmd}
	for steps := 0; len(queue) > 0; steps++ {
		if steps > 64 {
			t.Fatal("cached preview commands did not settle")
		}
		next := queue[0]
		queue = queue[1:]
		if next == nil {
			continue
		}
		msg := next()
		if batch, ok := msg.(tea.BatchMsg); ok {
			queue = append(queue, batch...)
			continue
		}
		updated, follow := m.Update(msg)
		m = updated.(Model)
		queue = append(queue, follow)
	}
	return m
}

func TestLocalSearchPreviewPaintsWithoutProviderReadsOrMarkingRead(t *testing.T) {
	m, provider := localPreviewFixture(t)
	cached := mailbox.Message{UID: 101, Validity: 7, RemoteID: "stable", Subject: "alpha", Unread: true}
	m.store.SaveLetter(m.folderPath(), mailbox.Letter{Message: cached, Body: "alpha from the cache", HTMLKnown: true})
	provider.local = func(context.Context) (mailbox.Page, error) {
		return mailbox.Page{Messages: []mailbox.Message{cached}, Total: 29, Validity: 7, NextBefore: 55}, nil
	}
	release := make(chan struct{})
	finish := sync.OnceFunc(func() { close(release) })
	t.Cleanup(finish)
	provider.live = func(ctx context.Context) (mailbox.Page, error) {
		select {
		case <-release:
			return mailbox.Page{Messages: []mailbox.Message{{UID: 33, Validity: 9, RemoteID: "other"}, {UID: 34, Validity: 9, RemoteID: "stable"}}, Total: 2, Validity: 9}, nil
		case <-ctx.Done():
			return mailbox.Page{}, ctx.Err()
		}
	}
	results := make(chan tea.Msg, 4)
	start(m.loadPage(true), results)
	local := awaitSearchResult[localSearchPreviewResult](t, results)
	next, cmd := m.Update(local)
	m = settleLocalPreview(t, next.(Model), cmd)
	if !m.localSearchPreviewVisible() || !m.syncing || m.nextBefore != 0 || m.searchPreviewNotice() == "" || m.total != 29 {
		t.Fatal("local results lost their incomplete, pending, non-pageable state")
	}
	if m.letter == nil || m.letter.Body != "alpha from the cache" || !m.letter.Unread || provider.reads.Load() != 0 || provider.flags.Load() != 0 {
		t.Fatal("painting cached matches caused a provider read or mark-read action")
	}
	if _, saved := m.preloaded[m.pendingKey]; saved || m.prefetchMessages() != nil {
		t.Fatal("provisional results became a provider page or scheduled lookahead")
	}
	finish()
	live := awaitSearchResult[loaded](t, results)
	next, _ = m.Update(live)
	m = next.(Model)
	selected, ok := m.selected()
	if !ok || selected.UID != 34 || selected.RemoteID != "stable" || m.localSearchPreviewVisible() || m.syncing || m.total != 2 {
		t.Fatal("provider result failed to replace preview while preserving native selection")
	}
}

func TestProviderSearchWinsOverLateLocalPreviewAndCancelsItsWork(t *testing.T) {
	m, provider := localPreviewFixture(t)
	entered := make(chan context.Context, 1)
	release := make(chan struct{})
	finish := sync.OnceFunc(func() { close(release) })
	t.Cleanup(finish)
	provider.local = func(ctx context.Context) (mailbox.Page, error) {
		entered <- ctx
		<-release // even a producer ignoring cancellation must not overwrite live data
		return mailbox.Page{Messages: []mailbox.Message{{UID: 100, Validity: 1}}, Total: 1}, nil
	}
	provider.live = func(context.Context) (mailbox.Page, error) {
		return mailbox.Page{Messages: []mailbox.Message{{UID: 200, Validity: 1}}, Total: 1, Validity: 1}, nil
	}
	results := make(chan tea.Msg, 4)
	start(m.loadPage(true), results)
	live := awaitSearchResult[loaded](t, results)
	next, _ := m.Update(live)
	m = next.(Model)
	select {
	case ctx := <-entered:
		if ctx.Err() == nil {
			t.Fatal("provider completion did not cancel local index work")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("local preview never started")
	}
	finish()
	local := awaitSearchResult[localSearchPreviewResult](t, results)
	next, _ = m.Update(local)
	m = next.(Model)
	if len(m.messages) != 1 || m.messages[0].UID != 200 || m.localSearchPreviewVisible() || m.syncing {
		t.Fatal("late local results replaced authoritative mail")
	}
}

func TestLocalSearchPreviewRejectsChangedViewOrGeneration(t *testing.T) {
	for _, change := range []struct {
		name  string
		apply func(*Model)
	}{
		{"query", func(m *Model) { m.query = "different" }},
		{"folder", func(m *Model) { m.folder = (m.folder + 1) % len(m.folders) }},
		{"account", func(m *Model) { m.email = "another@example.test" }},
		{"generation", func(m *Model) { m.generation++ }},
		{"page", func(m *Model) { m.pageIndex = 1 }},
	} {
		t.Run(change.name, func(t *testing.T) {
			m, provider := localPreviewFixture(t)
			provider.local = func(context.Context) (mailbox.Page, error) {
				return mailbox.Page{Messages: []mailbox.Message{{UID: 999, Validity: 1}}, Total: 1}, nil
			}
			m.messages = nil
			m.loadToken++
			m.pendingKey = m.pageKey()
			cmd := m.requestLocalSearchPreview()
			ctx := m.searchPreview.work.ctx
			change.apply(&m)
			next, _ := m.Update(cmd())
			m = next.(Model)
			if len(m.messages) != 0 || m.localSearchPreviewVisible() || ctx.Err() == nil {
				t.Fatal("obsolete cached search changed the view or retained work")
			}
		})
	}
}

func TestLocalSearchPreviewNeverRestoresCoincidentalUID(t *testing.T) {
	m, _ := localPreviewFixture(t)
	m.messages = []mailbox.Message{{UID: 4, Validity: 7}}
	m.restoreLocalSearchSelection(mailbox.Page{Messages: []mailbox.Message{{UID: 9, Validity: 8}, {UID: 4, Validity: 8}}})
	if m.restoreUID != 0 || m.cursor != 0 {
		t.Fatal("reused UID in another mailbox generation retained selection")
	}
	m.messages = []mailbox.Message{{UID: 4, Validity: 1, Source: &mailbox.Source{Account: "one@example.test", Folder: "INBOX", Message: mailbox.Message{UID: 8, Validity: 7}}}}
	m.restoreLocalSearchSelection(mailbox.Page{Messages: []mailbox.Message{{UID: 4, Validity: 1, Source: &mailbox.Source{Account: "two@example.test", Folder: "INBOX", Message: mailbox.Message{UID: 8, Validity: 7}}}}})
	if m.restoreUID != 0 {
		t.Fatal("same native UID in another account retained selection")
	}
}

func TestUnsupportedLocalSyntaxDoesNotFailProviderSearch(t *testing.T) {
	m, provider := localPreviewFixture(t)
	m.messages = nil
	m.syncing = true
	m.loadToken++
	m.pendingKey = m.pageKey()
	provider.local = func(context.Context) (mailbox.Page, error) {
		return mailbox.Page{}, errors.New("query needs provider grammar")
	}
	cmd := m.requestLocalSearchPreview()
	next, _ := m.Update(cmd())
	m = next.(Model)
	if m.failure || !m.syncing || m.localSearchPreviewVisible() {
		t.Fatal("unsupported local syntax interrupted provider search")
	}
	next, _ = m.Update(loaded{token: m.loadToken, page: mailbox.Page{Messages: []mailbox.Message{{UID: 8, Validity: 1}}, Total: 1, Validity: 1}})
	m = next.(Model)
	if len(m.messages) != 1 || m.messages[0].UID != 8 || m.syncing {
		t.Fatal("provider could not complete a locally unsupported query")
	}
}
