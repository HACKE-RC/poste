package mailbox

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

// slowReader is a provider whose reads take until the test releases them, or
// until their context ends.
type slowReader struct {
	Service
	started chan context.Context
	release chan struct{}
}

func newSlowReader() *slowReader {
	return &slowReader{started: make(chan context.Context, 8), release: make(chan struct{})}
}

func (s *slowReader) Read(ctx context.Context, _ string, m Message) (Letter, error) {
	s.started <- ctx
	select {
	case <-s.release:
		return Letter{Message: m, Body: "body", HTMLKnown: true}, nil
	case <-ctx.Done():
		return Letter{}, ctx.Err()
	}
}

type readAnswer struct {
	letter Letter
	err    error
}

func readAsync(cache *Cached, ctx context.Context, m Message) <-chan readAnswer {
	answer := make(chan readAnswer, 1)
	go func() {
		letter, err := cache.Read(ctx, "INBOX", m)
		answer <- readAnswer{letter, err}
	}()
	return answer
}

func requireAnswer(t *testing.T, answer <-chan readAnswer, what string) readAnswer {
	t.Helper()
	select {
	case a := <-answer:
		return a
	case <-time.After(5 * time.Second):
		t.Fatalf("%s never returned", what)
		return readAnswer{}
	}
}

func requireStarted(t *testing.T, provider *slowReader) context.Context {
	t.Helper()
	select {
	case ctx := <-provider.started:
		return ctx
	case <-time.After(5 * time.Second):
		t.Fatal("provider read never started")
		return nil
	}
}

func TestAbandonedReadStopsAtTheProvider(t *testing.T) {
	provider := newSlowReader()
	cache := NewCache(provider)
	ctx, abandon := context.WithCancel(context.Background())
	answer := readAsync(cache, ctx, Message{UID: 1, Validity: 1})
	providerRead := requireStarted(t, provider)
	abandon()
	if a := requireAnswer(t, answer, "abandoned read"); !errors.Is(a.err, context.Canceled) {
		t.Fatalf("abandoned read reported %v", a.err)
	}
	select {
	case <-providerRead.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("provider kept reading a message nobody waits for")
	}
}

// The reader opens a message whose speculative read is already running; moving
// the speculation's cursor away must not take the message from the reader.
func TestSharedReadOutlivesTheCallerThatStartedIt(t *testing.T) {
	provider := newSlowReader()
	cache := NewCache(provider)
	message := Message{UID: 1, Validity: 1}
	speculative, abandon := context.WithCancel(context.Background())
	first := readAsync(cache, speculative, message)
	providerRead := requireStarted(t, provider)
	second := readAsync(cache, context.Background(), message)
	// The second caller joins the read already running instead of starting one.
	select {
	case <-provider.started:
		t.Fatal("second caller started its own provider read")
	case <-time.After(50 * time.Millisecond):
	}
	abandon()
	if a := requireAnswer(t, first, "abandoned caller"); !errors.Is(a.err, context.Canceled) {
		t.Fatalf("abandoned caller reported %v", a.err)
	}
	if providerRead.Err() != nil {
		t.Fatal("read was cut off while another caller still waits for it")
	}
	close(provider.release)
	if a := requireAnswer(t, second, "remaining caller"); a.err != nil || a.letter.Body != "body" {
		t.Fatalf("remaining caller got %q, %v", a.letter.Body, a.err)
	}
}

func TestReadAfterAbandonedReadGetsItsOwnAnswer(t *testing.T) {
	provider := newSlowReader()
	// The first provider read ignores its context for a while, as an IMAP
	// command does until its connection is cut.
	stubborn := &stubbornReader{slowReader: provider, cut: make(chan struct{})}
	cache := NewCache(stubborn)
	message := Message{UID: 1, Validity: 1}
	ctx, abandon := context.WithCancel(context.Background())
	first := readAsync(cache, ctx, message)
	requireStarted(t, provider)
	abandon()
	requireAnswer(t, first, "abandoned read")

	second := readAsync(cache, context.Background(), message)
	select {
	case a := <-second:
		t.Fatalf("new read answered from the abandoned one: %v", a.err)
	case <-time.After(50 * time.Millisecond):
	}
	close(stubborn.cut)
	live := requireStarted(t, provider)
	if live.Err() != nil {
		t.Fatal("new read inherited the abandoned read's context")
	}
	close(provider.release)
	if a := requireAnswer(t, second, "new read"); a.err != nil || a.letter.Body != "body" {
		t.Fatalf("new read got %q, %v", a.letter.Body, a.err)
	}
}

// stubbornReader's first read fails with its context's error only once cut is
// closed; later reads behave as slowReader.
type stubbornReader struct {
	*slowReader
	cut   chan struct{}
	first bool
}

func (s *stubbornReader) Read(ctx context.Context, folder string, m Message) (Letter, error) {
	if s.first {
		return s.slowReader.Read(ctx, folder, m)
	}
	s.first = true
	s.started <- ctx
	<-ctx.Done()
	<-s.cut
	return Letter{}, ctx.Err()
}

func TestAbandonedReadIsNotAnsweredFromTheDiskCache(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store, err := OpenStore("person@example.com")
	if err != nil {
		t.Fatal(err)
	}
	draft := Message{UID: 7, Validity: 1, IsDraft: true}
	store.SaveLetter("Drafts", Letter{Message: draft, Body: "older snapshot", HTMLKnown: true})
	provider := newSlowReader()
	service := WithStore(provider, store)
	ctx, abandon := context.WithCancel(context.Background())
	abandon()
	if letter, err := service.Read(ctx, "Drafts", draft); !errors.Is(err, context.Canceled) {
		t.Fatalf("abandoned read answered %q, %v", letter.Body, err)
	}
}

func TestAbandonedGraphReadStopsItsRequest(t *testing.T) {
	started, stopped := make(chan struct{}, 1), make(chan struct{})
	g, _ := graphFixture(t, func(_ http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-r.Context().Done()
		close(stopped)
	})
	abandon, done := abandonable(func(ctx context.Context) (Page, error) {
		_, err := g.Read(ctx, "inbox", Message{RemoteID: "large-message"})
		return Page{}, err
	})
	<-started
	abandon()
	requireAbandoned(t, done)
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("Graph download outlived its abandoned read")
	}
}
