package ui

import (
	"context"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/mailbox"
)

type prefetchReader struct {
	mailbox.Service
	started chan uint32
	release chan struct{}
}

func (r *prefetchReader) Read(_ context.Context, _ string, msg mailbox.Message) (mailbox.Letter, error) {
	r.started <- msg.UID
	<-r.release
	return mailbox.Letter{Message: msg, Body: "Cached body", HTMLKnown: true}, nil
}

func TestMessageLookaheadRunsThreeReadsConcurrentlyAndCaches(t *testing.T) {
	m := privacyFixture(t)
	source := &prefetchReader{started: make(chan uint32, 10), release: make(chan struct{})}
	cache := mailbox.NewCache(source)
	m.service, m.online = cache, true
	m.cursor = len(m.messages) - 2
	expected := []mailbox.Message{m.messages[m.cursor+1], {UID: 900, Validity: 1}, {UID: 901, Validity: 1}}
	m.nextBefore, m.pageValidity = 800, 1
	m.preloaded = map[string]mailbox.Page{pageKey(m.folderPath(), m.effectiveQuery(), pageAnchor{800, 1}): {Messages: expected[1:], Validity: 1}}
	commands := m.prefetchMessages()().(tea.BatchMsg)
	var wg sync.WaitGroup
	for _, cmd := range commands {
		wg.Add(1)
		go func() { defer wg.Done(); cmd() }()
	}
	released := false
	defer func() {
		if !released {
			close(source.release)
		}
		wg.Wait()
	}()
	seen := map[uint32]bool{}
	for range 3 {
		select {
		case uid := <-source.started:
			seen[uid] = true
		case <-time.After(time.Second):
			t.Fatal("next three reads were not started concurrently")
		}
	}
	close(source.release)
	released = true
	wg.Wait()
	for _, msg := range expected {
		if !seen[msg.UID] {
			t.Fatalf("missing next message %d", msg.UID)
		}
		letter, err := cache.Read(context.Background(), m.folderPath(), msg)
		if err != nil || letter.Body != "Cached body" {
			t.Fatalf("prefetched message not readable: %v", err)
		}
	}
	select {
	case uid := <-source.started:
		t.Fatalf("cached read refetched UID %d", uid)
	default:
	}
	if m.letter.UID == 900 || m.letter.UID == 901 {
		t.Fatal("prefetch replaced visible message")
	}
	m.online = false
	if m.prefetchMessages() != nil {
		t.Fatal("offline view started speculative reads")
	}
}
