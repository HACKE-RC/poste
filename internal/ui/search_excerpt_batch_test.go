package ui

import (
	"context"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/hacke-rc/poste/internal/mailbox"
)

type excerptProviderCall struct {
	folder   string
	messages []mailbox.Message
	batch    bool
	ctx      context.Context
}

type excerptBatchMailbox struct {
	mailbox.Service
	mu          sync.Mutex
	calls       []excerptProviderCall
	hold        <-chan struct{}
	holdSingles bool
}

func (s *excerptBatchMailbox) record(ctx context.Context, folder string, messages []mailbox.Message, batch bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, excerptProviderCall{folder, append([]mailbox.Message(nil), messages...), batch, ctx})
}

func (s *excerptBatchMailbox) asked() []excerptProviderCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]excerptProviderCall(nil), s.calls...)
}

func excerptTestLetter(message mailbox.Message) mailbox.Letter {
	return mailbox.Letter{Message: message, Body: fmt.Sprintf("Speaker %d headshot", message.UID), HTMLKnown: true}
}

func (s *excerptBatchMailbox) Read(ctx context.Context, folder string, message mailbox.Message) (mailbox.Letter, error) {
	s.record(ctx, folder, []mailbox.Message{message}, false)
	if s.hold != nil && s.holdSingles {
		select {
		case <-s.hold:
		case <-ctx.Done():
			return mailbox.Letter{}, ctx.Err()
		}
	}
	return excerptTestLetter(message), nil
}

func (s *excerptBatchMailbox) ReadEach(ctx context.Context, folder string, messages []mailbox.Message, each func(int, mailbox.ReadResult)) {
	s.record(ctx, folder, messages, true)
	if s.hold != nil {
		select {
		case <-s.hold:
		case <-ctx.Done():
			for i := range messages {
				each(i, mailbox.ReadResult{Err: ctx.Err()})
			}
			return
		}
	}
	for i, message := range messages {
		each(i, mailbox.ReadResult{Letter: excerptTestLetter(message)})
	}
}

func excerptBatchFixture(t *testing.T) (Model, *excerptBatchMailbox) {
	t.Helper()
	m := fixture(t)
	m.demo, m.online = false, true
	m.query = "headshot"
	m.width, m.height = 140, 36
	m.letter = nil
	m.messages = make([]mailbox.Message, 24)
	for i := range m.messages {
		m.messages[i] = mailbox.Message{UID: uint32(100 + i), Validity: 7, RemoteID: fmt.Sprintf("native-%d", i)}
	}
	service := &excerptBatchMailbox{Service: m.service}
	m.service = service
	return m, service
}

func finishVisibleExcerpts(t *testing.T, m *Model) {
	t.Helper()
	for range len(m.messages) + 1 {
		cmd := m.requestSearchExcerpts()
		if cmd == nil {
			return
		}
		result, ok := cmd().(searchExcerptResult)
		if !ok {
			t.Fatal("excerpt command did not return an account-scopable result")
		}
		m.acceptSearchExcerpt(result)
	}
	t.Fatal("visible excerpt work did not settle")
}

func TestSearchExcerptsReadSelectionThenOnlyVisibleBatches(t *testing.T) {
	m, service := excerptBatchFixture(t)
	m.cursor, m.offset = 11, 8
	m.ensureVisible()
	first := m.requestSearchExcerpts()
	if first == nil {
		t.Fatal("selection did not start a read")
	}
	m.acceptSearchExcerpt(first().(searchExcerptResult))
	calls := service.asked()
	if len(calls) != 1 || calls[0].batch || len(calls[0].messages) != 1 || calls[0].messages[0].UID != m.messages[m.cursor].UID {
		t.Fatalf("selection waited behind other rows: %+v", calls)
	}
	if !m.searchExcerpts.rows[m.searchExcerptKey(m.messages[m.cursor])].done {
		t.Fatal("selected excerpt waited for the visible batch to finish")
	}
	finishVisibleExcerpts(t, &m)
	wanted := map[uint32]bool{}
	for i := m.offset; i < min(len(m.messages), m.offset+m.listCapacity()); i++ {
		wanted[m.messages[i].UID] = true
	}
	seen := map[uint32]bool{}
	calls = service.asked()
	for i, call := range calls {
		if i > 0 && (!call.batch || len(call.messages) > searchExcerptBatchSize) {
			t.Fatalf("visible reads were not bounded batches: %+v", call)
		}
		for _, message := range call.messages {
			if !wanted[message.UID] || seen[message.UID] {
				t.Fatalf("unseen or duplicate message read solely for an excerpt: %d", message.UID)
			}
			seen[message.UID] = true
		}
	}
	if len(seen) != len(wanted) || len(calls) != 1+(len(wanted)-1+searchExcerptBatchSize-1)/searchExcerptBatchSize || len(calls) >= len(wanted) {
		t.Fatalf("wanted %d visible rows with fewer exchanges, got %d rows in %d calls", len(wanted), len(seen), len(calls))
	}
	if m.requestSearchExcerpts() != nil {
		t.Fatal("settled visible rows were queued again")
	}
}

func TestSearchExcerptsUseCompleteDiskCopiesBeforeBatchingMissingRows(t *testing.T) {
	m, service := excerptBatchFixture(t)
	m.messages = m.messages[:4]
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store, err := mailbox.OpenStore("snippet-cache@example.test")
	if err != nil {
		t.Fatal(err)
	}
	m.store = store
	store.SaveLetter(m.folderPath(), excerptTestLetter(m.messages[0]))
	store.SaveLetter(m.folderPath(), excerptTestLetter(m.messages[2]))
	incomplete := excerptTestLetter(m.messages[3])
	incomplete.HTMLKnown = false
	store.SaveLetter(m.folderPath(), incomplete)
	m.service = mailbox.NewCache(mailbox.WithStore(service, store))
	cmd := m.requestSearchExcerpts()
	if !m.searchExcerpts.rows[m.searchExcerptKey(m.messages[0])].done || !m.searchExcerpts.rows[m.searchExcerptKey(m.messages[2])].done {
		t.Fatal("complete cached excerpts waited for the provider")
	}
	if cmd == nil {
		t.Fatal("missing visible bodies were not requested")
	}
	m.acceptSearchExcerpt(cmd().(searchExcerptResult))
	finishVisibleExcerpts(t, &m)
	calls := service.asked()
	if len(calls) != 1 || !calls[0].batch || len(calls[0].messages) != 2 || calls[0].messages[0].UID != m.messages[1].UID || calls[0].messages[1].UID != m.messages[3].UID {
		t.Fatalf("cached bodies reached the provider or missing rows were not batched: %+v", calls)
	}
	// A new query reuses both the selected body and the earlier batch bodies.
	m.query = "speaker"
	finishVisibleExcerpts(t, &m)
	if len(service.asked()) != 1 {
		t.Fatal("a new query fetched immutable bodies a second time")
	}
}

func TestSearchExcerptsReprioritizeSelectionAndScrollingDuringBatch(t *testing.T) {
	for _, position := range []struct{ cursor, offset int }{{4, 0}, {18, 0}, {3, 3}} {
		t.Run(fmt.Sprintf("cursor-%d-offset-%d", position.cursor, position.offset), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, service := excerptBatchFixture(t)
				release := make(chan struct{})
				service.hold = release
				first := m.requestSearchExcerpts()
				m.acceptSearchExcerpt(first().(searchExcerptResult))
				batchCmd := m.requestSearchExcerpts()
				oldBatch := m.searchExcerpts.pending
				results := make(chan searchExcerptResult, 1)
				go func() { results <- batchCmd().(searchExcerptResult) }()
				synctest.Wait()
				if calls := service.asked(); len(calls) != 2 || !calls[1].batch {
					t.Fatalf("visible batch did not start: %+v", calls)
				}
				m.cursor, m.offset = position.cursor, position.offset
				m.ensureVisible()
				next := m.requestSearchExcerpts()
				if next == nil || oldBatch.ctx.Err() == nil {
					t.Fatal("new selection remained blocked behind the prior visible rows")
				}
				current := m.searchExcerpts.pending
				synctest.Wait()
				late := <-results
				if !late.abandoned {
					t.Fatal("canceled batch was reported as a completed excerpt")
				}
				// Even a success already queued by the old command is stale.
				late.abandoned = false
				late.rows = []searchExcerptAnswer{{oldBatch.targets[0].key, searchExcerpt{done: true, downloadOK: true}}}
				m.acceptSearchExcerpt(late)
				if m.searchExcerpts.pending != current || m.searchExcerpts.rows[oldBatch.targets[0].key].done {
					t.Fatal("late batch response changed the current queue or filled a stale row")
				}
				m.acceptSearchExcerpt(next().(searchExcerptResult))
				calls := service.asked()
				if len(calls) != 3 || calls[2].batch || calls[2].messages[0].UID != m.messages[position.cursor].UID {
					t.Fatal("newly selected message was not the next provider read")
				}
				close(release)
				finishVisibleExcerpts(t, &m)
				for i := m.offset; i < min(len(m.messages), m.offset+m.listCapacity()); i++ {
					if !m.searchExcerpts.rows[m.searchExcerptKey(m.messages[i])].done {
						t.Fatalf("visible row %d starved after reprioritizing", i)
					}
				}
			})
		})
	}
}

func TestSearchExcerptCancellationDoesNotTakeForegroundSharedRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, service := excerptBatchFixture(t)
		m.messages = m.messages[:1]
		release := make(chan struct{})
		service.hold, service.holdSingles = release, true
		m.service = mailbox.NewCache(service)
		cmd := m.requestSearchExcerpts()
		excerpts := make(chan searchExcerptResult, 1)
		go func() { excerpts <- cmd().(searchExcerptResult) }()
		synctest.Wait()
		opened := make(chan mailbox.ReadResult, 1)
		go func() {
			letter, err := m.service.Read(context.Background(), m.folderPath(), m.messages[0])
			opened <- mailbox.ReadResult{Letter: letter, Err: err}
		}()
		synctest.Wait()
		m.query = ""
		m.requestSearchExcerpts()
		synctest.Wait()
		result := <-excerpts
		if !result.abandoned {
			t.Fatal("clearing search did not abandon its excerpt")
		}
		if calls := service.asked(); len(calls) != 1 || calls[0].ctx.Err() != nil {
			t.Fatalf("excerpt cancellation interrupted or duplicated the shared provider read: %+v", calls)
		}
		close(release)
		synctest.Wait()
		read := <-opened
		if read.Err != nil || read.Letter.UID != m.messages[0].UID || read.Letter.Body == "" || len(service.asked()) != 1 {
			t.Fatalf("foreground reader lost its coalesced answer: %+v", read)
		}
		m.acceptSearchExcerpt(result)
		if m.searchExcerpts.rows[m.searchExcerptKey(m.messages[0])].done {
			t.Fatal("abandoned snippet was displayed after its foreground reader finished")
		}
	})
}

func TestSearchExcerptCommandsAbandonChangedViewsBeforeProviderWork(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Model)
	}{
		{"query", func(m *Model) { m.query = "different" }},
		{"clear", func(m *Model) { m.query = "" }},
		{"account", func(m *Model) { m.email = "other@example.test" }},
		{"folder", func(m *Model) { m.folder = (m.folder + 1) % len(m.folders) }},
		{"compose", func(m *Model) { m.mode = modeCompose }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, service := excerptBatchFixture(t)
			old := m.requestSearchExcerpts()
			batch := m.searchExcerpts.pending
			tc.change(&m)
			m.requestSearchExcerpts()
			current := m.searchExcerpts.pending
			result := old().(searchExcerptResult)
			m.acceptSearchExcerpt(result)
			if !result.abandoned || batch.ctx.Err() == nil || len(service.asked()) != 0 || m.searchExcerpts.pending != current {
				t.Fatal("a command from the old view reached the provider or changed the new queue")
			}
		})
	}
}

func TestSearchExcerptsPreserveUnifiedNativeAndDraftIdentities(t *testing.T) {
	m, first := excerptBatchFixture(t)
	second := &excerptBatchMailbox{Service: first.Service}
	opens := 0
	open := func() (mailbox.Service, error) {
		opens++
		return nil, fmt.Errorf("unexpected sign-in")
	}
	unified := mailbox.NewUnified([]*mailbox.UnifiedSource{
		{Key: "first", Service: mailbox.NewCache(first), Open: open},
		{Key: "second", Service: mailbox.NewCache(second), Open: open},
	})
	one := mailbox.Message{UID: 901, Validity: 71, RemoteID: "native-draft", GmailID: "native-gmail", IsDraft: true}
	two := mailbox.Message{UID: 901, Validity: 71, RemoteID: "native-message", GmailID: "other-gmail"}
	m.service = unified
	m.messages = []mailbox.Message{unified.Wrap("first", "NativeDrafts", one), unified.Wrap("second", "NativeArchive", two)}
	finishVisibleExcerpts(t, &m)
	for i, tc := range []struct {
		service *excerptBatchMailbox
		folder  string
		message mailbox.Message
	}{{first, "NativeDrafts", one}, {second, "NativeArchive", two}} {
		calls := tc.service.asked()
		if len(calls) != 1 || calls[0].folder != tc.folder || len(calls[0].messages) != 1 || !reflect.DeepEqual(calls[0].messages[0], tc.message) {
			t.Fatalf("provider %d received a merged or changed identity: %+v", i, calls)
		}
		if excerpt := m.searchExcerpts.rows[m.searchExcerptKey(m.messages[i])]; !excerpt.done || !excerpt.found {
			t.Fatalf("native result %d did not retain its excerpt: %+v", i, excerpt)
		}
	}
	if opens != 0 {
		t.Fatal("snippet work introduced another sign-in")
	}
	// Merged UIDs may change when a local preview is replaced by a live page.
	remapped := m.messages[0]
	remapped.UID += 1000
	if m.searchExcerptKey(remapped) != m.searchExcerptKey(m.messages[0]) {
		t.Fatal("excerpt cache used a synthetic row UID instead of native identity")
	}
	otherFolder := remapped
	source := *otherFolder.Source
	source.Folder = "AnotherNativeFolder"
	otherFolder.Source = &source
	if m.searchExcerptKey(otherFolder) == m.searchExcerptKey(remapped) {
		t.Fatal("native identities in different source folders shared an excerpt")
	}
}

func TestSearchExcerptAbandonedBatchStillAnswersForegroundReader(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, service := excerptBatchFixture(t)
		m.messages = m.messages[:4]
		release := make(chan struct{})
		service.hold = release
		m.service = mailbox.NewCache(service)
		first := m.requestSearchExcerpts()
		m.acceptSearchExcerpt(first().(searchExcerptResult))
		cmd := m.requestSearchExcerpts()
		excerpts := make(chan searchExcerptResult, 1)
		go func() { excerpts <- cmd().(searchExcerptResult) }()
		synctest.Wait()
		opened := make(chan mailbox.ReadResult, 1)
		go func() {
			letter, err := m.service.Read(context.Background(), m.folderPath(), m.messages[1])
			opened <- mailbox.ReadResult{Letter: letter, Err: err}
		}()
		synctest.Wait()
		if calls := service.asked(); len(calls) != 2 || !calls[1].batch {
			t.Fatalf("foreground read did not join the visible batch: %+v", calls)
		}
		m.mode = modeCompose
		m.requestSearchExcerpts()
		synctest.Wait()
		result, read := <-excerpts, <-opened
		if !result.abandoned || read.Err != nil || read.Letter.UID != m.messages[1].UID || read.Letter.Body == "" {
			t.Fatal("abandoning a visible snippet batch stranded its foreground reader")
		}
		calls := service.asked()
		if len(calls) != 3 || calls[1].ctx.Err() == nil || calls[2].batch || len(calls[2].messages) != 1 || calls[2].messages[0].UID != m.messages[1].UID {
			t.Fatalf("abandoned batch retried anything except the still-wanted foreground message: %+v", calls)
		}
		close(release)
	})
}
