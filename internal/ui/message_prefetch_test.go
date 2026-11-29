package ui

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/hacke-rc/poste/internal/mailbox"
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
	lookahead := m.prefetchMessages()
	if lookahead == nil {
		t.Fatal("no lookahead started")
	}
	var wg sync.WaitGroup
	wg.Go(func() { lookahead() })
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

func TestMessageLookaheadFollowsNavigation(t *testing.T) {
	for _, tc := range []struct {
		name     string
		from, to int
		previous uint32
		want     []uint32
	}{
		{name: "down", from: 2, to: 3, want: []uint32{1, 2, 3}},
		{name: "up", from: 4, to: 3, want: []uint32{5, 6, 7}},
		{name: "previous page", from: 1, to: 0, previous: 7, want: []uint32{10, 11, 12}},
		{name: "old mailbox generation", from: 1, to: 0, previous: 8},
		{name: "first message", from: 1, to: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := privacyFixture(t)
			m.demo = false
			m.messages = nil
			for uid := uint32(7); uid > 0; uid-- {
				m.messages = append(m.messages, mailbox.Message{UID: uid, Validity: 7})
			}
			m.pageValidity = 7
			if tc.previous != 0 {
				m.pageIndex = 1
				m.anchors = []pageAnchor{{}, {10, 7}}
				m.preloaded = map[string]mailbox.Page{
					pageKey(m.folderPath(), m.effectiveQuery(), pageAnchor{}): {
						Validity: tc.previous,
						Messages: []mailbox.Message{{UID: 13, Validity: tc.previous}, {UID: 12, Validity: tc.previous}, {UID: 11, Validity: tc.previous}, {UID: 10, Validity: tc.previous}},
					},
				}
			}
			source := &prefetchReader{started: make(chan uint32, 16), release: make(chan struct{})}
			close(source.release)
			cache := mailbox.NewCache(source)
			m.service, m.online, m.cursor = cache, true, tc.from
			m.selectMessage(tc.to)
			if cmd := m.prefetchMessages(); cmd != nil {
				cmd()
			}
			var got []uint32
			for len(source.started) > 0 {
				got = append(got, <-source.started)
			}
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("prefetched UIDs = %v, want %v", got, tc.want)
			}
			for _, uid := range tc.want {
				if letter, err := cache.Read(context.Background(), m.folderPath(), mailbox.Message{UID: uid, Validity: 7}); err != nil || letter.Body != "Cached body" {
					t.Fatalf("message ahead of movement not cached: %v", err)
				}
			}
			if len(source.started) != 0 {
				t.Fatal("opening a prefetched message contacted the provider")
			}
		})
	}
}

func TestReversingLookaheadAbandonsReadsBehindTheCursor(t *testing.T) {
	m := privacyFixture(t)
	m.cursor = 3
	m.selectMessage(4)
	forward := m.lookahead.during(m.mailView())
	m.selectMessage(3)
	if forward.Err() != context.Canceled {
		t.Fatal("reversed movement left forward reads running")
	}
	backward := m.lookahead.during(m.mailView())
	m.selectMessage(2)
	if backward.Err() != nil {
		t.Fatal("continuing upward abandoned useful reads")
	}
	m.resetPages()
	if backward.Err() != context.Canceled {
		t.Fatal("new listing retained old-direction reads")
	}
	if m.lookaheadDirection < 0 {
		t.Fatal("new listing did not start looking below its first row")
	}
}

type cancellablePrefetchReader struct {
	mailbox.Service
	started, canceled chan uint32
	release           <-chan struct{}
}

func (r *cancellablePrefetchReader) Read(ctx context.Context, _ string, msg mailbox.Message) (mailbox.Letter, error) {
	r.started <- msg.UID
	select {
	case <-ctx.Done():
		r.canceled <- msg.UID
		return mailbox.Letter{}, ctx.Err()
	case <-r.release:
		return mailbox.Letter{Message: msg, Body: "Wanted body", HTMLKnown: true}, nil
	}
}

func TestReversedLookaheadStopsProviderReadsButKeepsTheForegroundRead(t *testing.T) {
	m := privacyFixture(t)
	m.demo = false
	release := make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	source := &cancellablePrefetchReader{started: make(chan uint32, 8), canceled: make(chan uint32, 8), release: release}
	cache := mailbox.NewCache(source)
	m.service, m.online, m.cursor = cache, true, 3
	m.selectMessage(4)
	wanted := m.messages[5]
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	foreground := make(chan mailbox.ReadResult, 1)
	go func() {
		letter, err := cache.Read(ctx, m.folderPath(), wanted)
		foreground <- mailbox.ReadResult{Letter: letter, Err: err}
	}()
	awaitUID := func(ch <-chan uint32) uint32 {
		t.Helper()
		select {
		case uid := <-ch:
			return uid
		case <-time.After(time.Second):
			t.Fatal("provider read did not reach its expected state")
			return 0
		}
	}
	if uid := awaitUID(source.started); uid != wanted.UID {
		t.Fatal("foreground did not start its own read")
	}
	cmd := m.prefetchMessages()
	prefetched := make(chan struct{})
	go func() { cmd(); close(prefetched) }()
	obsolete := map[uint32]bool{awaitUID(source.started): true, awaitUID(source.started): true}
	m.selectMessage(3)
	for range 2 {
		uid := awaitUID(source.canceled)
		if !obsolete[uid] || uid == wanted.UID {
			t.Fatal("reversal canceled the wanted foreground read")
		}
		delete(obsolete, uid)
	}
	select {
	case <-prefetched:
	case <-time.After(time.Second):
		t.Fatal("abandoned lookahead stayed blocked on the provider")
	}
	releaseOnce.Do(func() { close(release) })
	select {
	case read := <-foreground:
		if read.Err != nil || read.Letter.UID != wanted.UID || read.Letter.Body != "Wanted body" {
			t.Fatalf("foreground read was lost when direction reversed: %v", read.Err)
		}
	case <-time.After(time.Second):
		t.Fatal("foreground read did not finish")
	}
	if len(source.started) != 0 {
		t.Fatal("shared foreground message was fetched again")
	}
}
