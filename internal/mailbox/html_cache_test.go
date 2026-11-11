package mailbox

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type htmlSource struct {
	Service
	calls   int
	offline bool
	html    string
}

func (s *htmlSource) Read(_ context.Context, folder string, m Message) (Letter, error) {
	s.calls++
	if s.offline {
		return Letter{}, errors.New("offline")
	}
	return Letter{Message: m, Body: "upgraded text", HTML: s.html, HTMLKnown: true}, nil
}

func TestLegacyHTMLCacheUpgradesAfterReconnect(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store, _ := OpenStore("demo@example.com")
	m := Message{UID: 1, Validity: 1}
	store.SaveLetter("INBOX", Letter{Message: m, Body: "old cached text"})
	source := &htmlSource{offline: true, html: "<h1>New HTML</h1>"}
	cache := NewCache(WithStore(source, store))
	l, err := cache.Read(context.Background(), "INBOX", m)
	if err != nil || l.Body != "old cached text" {
		t.Fatal("legacy offline text disappeared")
	}
	source.offline = false
	l, err = cache.Read(context.Background(), "INBOX", m)
	if err != nil || !l.HTMLKnown || l.HTML != source.html || source.calls != 2 {
		t.Fatal("old body was stuck in cache after reconnect")
	}
	_, _ = cache.Read(context.Background(), "INBOX", m)
	if source.calls != 2 {
		t.Fatal("HTML was fetched again after upgrade")
	}
	l, err = store.Letter("INBOX", m)
	if err != nil || l.HTML != source.html || !l.HTMLKnown {
		t.Fatal("upgraded HTML not persisted")
	}
}

func TestHTMLCountsTowardMemoryBudget(t *testing.T) {
	source := &htmlSource{html: strings.Repeat("x", 10<<20)}
	cache := NewCache(source)
	for uid := uint32(1); uid <= 4; uid++ {
		_, _ = cache.Read(context.Background(), "INBOX", Message{UID: uid})
	}
	if cache.bytes > 32<<20 || cache.lru.Len() != 3 {
		t.Fatal("HTML bypassed cache budget")
	}
}
