package mailbox

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/emersion/go-imap"
)

type mutableDraftReader struct {
	Service
	body    string
	offline bool
	delay   time.Duration
}

func (s *mutableDraftReader) Read(_ context.Context, _ string, m Message) (Letter, error) {
	if s.offline {
		return Letter{}, ErrOffline
	}
	body := s.body
	time.Sleep(s.delay)
	return Parse(strings.NewReader("Subject: MIME subject\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n"+body), m)
}

func TestDraftCacheRefreshesSameIdentityAndRetainsOfflineBody(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store, err := OpenStore("draft-cache@example.test")
	if err != nil {
		t.Fatal(err)
	}
	source := &mutableDraftReader{}
	cache := NewCache(WithStore(source, store))
	msg := Message{UID: 7, Validity: 1, RemoteID: "stable-draft", IsDraft: true, Subject: "Earlier subject"}
	first, err := cache.Read(context.Background(), "Drafts", msg)
	if err != nil || first.Subject != msg.Subject || !first.HTMLKnown {
		t.Fatalf("empty draft read: %+v, %v", first, err)
	}
	source.body = "Keep this text"
	msg.Subject = "Final subject"
	updated, err := cache.Read(context.Background(), "Drafts", msg)
	if err != nil || updated.Body != source.body || updated.Subject != msg.Subject {
		t.Fatalf("same-ID draft remained stale: %+v, %v", updated, err)
	}

	// A new in-memory cache must not let the disk snapshot freeze the draft.
	cache = NewCache(WithStore(source, store))
	source.body = "Edited in another client"
	msg.Subject = "Latest subject"
	updated, err = cache.Read(context.Background(), "Drafts", msg)
	if err != nil || updated.Body != source.body || updated.Subject != msg.Subject {
		t.Fatalf("disk snapshot hid remote edit: %+v, %v", updated, err)
	}

	cache = NewCache(WithStore(Offline{}, store))
	cached, err := cache.Read(context.Background(), "Drafts", msg)
	if err != nil || cached.Body != updated.Body || cached.Subject != updated.Subject {
		t.Fatalf("offline draft snapshot lost: %+v, %v", cached, err)
	}
	cache = NewCache(WithStore(source, store))
	source.offline = true
	cached, err = cache.Read(context.Background(), "Drafts", msg)
	if err != nil || cached.Body != updated.Body {
		t.Fatalf("disconnected draft snapshot lost: %+v, %v", cached, err)
	}
	source.offline = false
	source.body = "After reconnect"
	updated, err = cache.Read(context.Background(), "Drafts", msg)
	if err != nil || updated.Body != source.body {
		t.Fatalf("offline snapshot stuck after reconnect: %+v, %v", updated, err)
	}
}

func TestDraftCacheDiscardsEarlierImmutableEntry(t *testing.T) {
	source := &mutableDraftReader{body: "Before draft flag"}
	cache := NewCache(source)
	msg := Message{UID: 7, Validity: 1}
	if _, err := cache.Read(context.Background(), "All Mail", msg); err != nil {
		t.Fatal(err)
	}
	msg.IsDraft = true
	source.body = "Current draft"
	letter, err := cache.Read(context.Background(), "All Mail", msg)
	if err != nil || letter.Body != source.body {
		t.Fatalf("draft flag reused immutable body: %+v, %v", letter, err)
	}
	msg.IsDraft = false
	source.body = "Sent body"
	letter, err = cache.Read(context.Background(), "All Mail", msg)
	if err != nil || letter.Body != source.body {
		t.Fatalf("old immutable entry survived draft read: %+v, %v", letter, err)
	}
}

func TestDraftCacheCoalescesOnlyInflightReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source := &countedReader{delay: time.Second}
		cache := NewCache(source)
		var wg sync.WaitGroup
		for _, subject := range []string{"Earlier subject", "Current subject"} {
			wg.Go(func() {
				msg := Message{UID: 7, Validity: 1, IsDraft: true, Subject: subject}
				letter, err := cache.Read(context.Background(), "Drafts", msg)
				if err != nil || letter.Subject != subject || letter.Body != "body" {
					t.Errorf("coalesced draft read: %+v, %v", letter, err)
				}
			})
		}
		wg.Wait()
		if source.calls != 1 {
			t.Fatalf("simultaneous draft reads made %d provider requests", source.calls)
		}
		if _, err := cache.Read(context.Background(), "Drafts", Message{UID: 7, Validity: 1, IsDraft: true}); err != nil {
			t.Fatal(err)
		}
		if source.calls != 2 {
			t.Fatal("completed draft read became a permanent cache entry")
		}
	})
}

func TestDraftCacheDoesNotCoalesceAcrossDraftFlagChange(t *testing.T) {
	for _, initiallyDraft := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			source := &mutableDraftReader{body: "Earlier body", delay: time.Second}
			cache := NewCache(source)
			var wg sync.WaitGroup
			wg.Go(func() {
				letter, err := cache.Read(context.Background(), "All Mail", Message{UID: 7, Validity: 1, IsDraft: initiallyDraft})
				if err != nil || letter.Body != "Earlier body" {
					t.Errorf("first read: %+v, %v", letter, err)
				}
			})
			synctest.Wait()
			source.body = "Current body"
			wg.Go(func() {
				letter, err := cache.Read(context.Background(), "All Mail", Message{UID: 7, Validity: 1, IsDraft: !initiallyDraft})
				if err != nil || letter.Body != "Current body" {
					t.Errorf("draft flag change reused old inflight body: %+v, %v", letter, err)
				}
			})
			wg.Wait()
		})
	}
}

func TestGmailEnvelopeRecognizesDraftFlag(t *testing.T) {
	msg := envelope(&imap.Message{Uid: 7, Envelope: &imap.Envelope{Subject: "Draft"}, Flags: []string{imap.DraftFlag, imap.SeenFlag, imap.FlaggedFlag}}, 1)
	if !msg.IsDraft || msg.Unread || !msg.Starred {
		t.Fatalf("draft flags not preserved: %+v", msg)
	}
	msg = envelope(&imap.Message{Uid: 8, Envelope: &imap.Envelope{Subject: "Sent"}, Flags: []string{imap.SeenFlag}}, 1)
	if msg.IsDraft {
		t.Fatal("ordinary message marked as draft")
	}
}

func TestMicrosoftDraftListingRefreshesSameIdentity(t *testing.T) {
	body, subject := "", "Earlier subject"
	g, _ := graphFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/$value") {
			io.WriteString(w, "Content-Type: text/plain; charset=utf-8\r\n\r\n"+body)
			return
		}
		message := map[string]any{"id": "stable-draft", "subject": subject}
		// Graph only returns the draft flag when the listing requests it.
		for _, field := range strings.Split(r.URL.Query().Get("$select"), ",") {
			if field == "isDraft" {
				message[field] = true
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"value": []any{message, map[string]any{"id": "sent", "subject": "Sent", "isDraft": false}}})
	})
	cache := NewCache(g)
	page, err := cache.List("graph:all", "", 20)
	if err != nil || len(page.Messages) != 2 {
		t.Fatalf("list: %+v, %v", page, err)
	}
	msg := page.Messages[0]
	if !msg.IsDraft || page.Messages[1].IsDraft {
		t.Fatalf("Graph draft flags not preserved: %+v", page.Messages)
	}
	if _, err = cache.Read(context.Background(), "graph:all", msg); err != nil {
		t.Fatal(err)
	}
	body, subject = "Keep this text", "Final subject"
	page, err = cache.List("graph:all", "", 20)
	if err != nil || len(page.Messages) != 2 {
		t.Fatalf("refresh: %+v, %v", page, err)
	}
	if page.Messages[0].UID != msg.UID {
		t.Fatal("fixture edit did not retain message identity")
	}
	letter, err := cache.Read(context.Background(), "graph:all", page.Messages[0])
	if err != nil || letter.Body != body || letter.Subject != subject {
		t.Fatalf("Graph draft edit remained stale: %+v, %v", letter, err)
	}
}
