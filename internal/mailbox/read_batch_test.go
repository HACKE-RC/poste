package mailbox

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

func fetchCommands(commands []string) []string {
	var fetches []string
	for _, command := range commands {
		if strings.HasPrefix(command, "UID FETCH") {
			fetches = append(fetches, command)
		}
	}
	return fetches
}

// Gmail takes a third of a second per command however little it asks for.
func TestGmailReadsABatchWithOneCommand(t *testing.T) {
	g, _, sent := listingFixture(t, uidRun(1, 30, 1))
	page, err := g.ListPage(context.Background(), "INBOX", "", 0, 0, 20)
	if err != nil {
		t.Fatal(err)
	}
	sent.since()
	results := ReadMany(context.Background(), g, "INBOX", page.Messages[:8])
	for i, result := range results {
		if result.Err != nil || !strings.Contains(result.Letter.Body, "Body") || result.Letter.UID != page.Messages[i].UID {
			t.Fatalf("message %d of the batch: uid=%d %q %v", i, result.Letter.UID, result.Letter.Body, result.Err)
		}
	}
	if fetches := fetchCommands(sent.since()); len(fetches) != 1 {
		t.Fatalf("eight small messages took %d fetches: %q", len(fetches), fetches)
	}
}

func TestGmailBatchAnswersEachMessageOnItsOwn(t *testing.T) {
	g, _, sent := listingFixture(t, uidRun(1, 30, 1))
	page, err := g.ListPage(context.Background(), "INBOX", "", 0, 0, 20)
	if err != nil {
		t.Fatal(err)
	}
	present, twice := page.Messages[0], page.Messages[0]
	gone := Message{UID: 9999, Validity: page.Validity}
	stale := page.Messages[1]
	stale.Validity++
	oversized := page.Messages[2]
	oversized.Size = maxMessage + 1
	// The provider says this one is large; it must not hold up the small ones.
	large := page.Messages[3]
	large.Size = batchBodyLimit + 1
	sent.since()
	results := ReadMany(context.Background(), g, "INBOX", []Message{present, gone, stale, oversized, large, twice, page.Messages[4]})
	if results[0].Err != nil || results[4].Err != nil || results[5].Err != nil || results[6].Err != nil {
		t.Fatalf("readable messages failed: %v %v %v %v", results[0].Err, results[4].Err, results[5].Err, results[6].Err)
	}
	if results[5].Letter.UID != present.UID || results[5].Letter.Body != results[0].Letter.Body {
		t.Fatal("a message asked for twice was answered once")
	}
	if results[1].Err == nil || !errors.Is(results[2].Err, ErrMailboxChanged) || results[3].Err == nil {
		t.Fatalf("missing=%v stale=%v oversized=%v", results[1].Err, results[2].Err, results[3].Err)
	}
	if results[1].Letter.Body != "" || results[2].Letter.Body != "" {
		t.Fatal("a failed message carries a letter")
	}
	fetches := fetchCommands(sent.since())
	alone := false
	for _, fetch := range fetches {
		if strings.HasPrefix(fetch, "UID FETCH "+uidText(large.UID)+" ") {
			alone = true
		}
	}
	if !alone {
		t.Fatalf("large message did not travel by itself: %q", fetches)
	}
	// The session survives the messages that could not be read.
	if result := ReadMany(context.Background(), g, "INBOX", page.Messages[5:6]); result[0].Err != nil {
		t.Fatal(result[0].Err)
	}
}

func uidText(uid uint32) string {
	digits := ""
	for ; uid > 0; uid /= 10 {
		digits = string(rune('0'+uid%10)) + digits
	}
	return digits
}

// A message opened while a listing is stuck must not wait for it to end.
func TestGmailReadDoesNotWaitForAStuckListing(t *testing.T) {
	g, conns, abandon, stuck := stalledSearch(t, time.Minute)
	defer func() {
		abandon()
		(*conns)[0].resume()
		<-stuck
	}()
	read := make(chan error, 1)
	go func() { read <- readFirstMessage(g) }()
	select {
	case err := <-read:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("read waited behind the stuck listing")
	}
}

// With the listing stuck and no way to sign another session in, the read must
// say so instead of waiting for either.
func TestGmailReadReportsAReaderThatCannotSignIn(t *testing.T) {
	g, conns, abandon, stuck := stalledSearch(t, time.Minute)
	defer func() {
		abandon()
		(*conns)[0].resume()
		<-stuck
	}()
	offline := errors.New("network is unreachable")
	g.dialTLS = func(string) (net.Conn, error) { return nil, offline }
	read := make(chan error, 1)
	go func() { read <- readFirstMessage(g) }()
	select {
	case err := <-read:
		if !errors.Is(err, offline) {
			t.Fatalf("read returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("read kept waiting for a session")
	}
}

// batchProvider reads batches in one exchange and counts what it is asked.
type batchProvider struct {
	Service
	mu       sync.Mutex
	batches  [][]uint32
	singles  []uint32
	started  chan struct{}
	release  chan struct{}
	failures map[uint32]error
	early    map[uint32]bool // answered at once; the others wait for release
}

func newBatchProvider() *batchProvider {
	return &batchProvider{started: make(chan struct{}, 8), release: make(chan struct{})}
}

func (p *batchProvider) ReadEach(ctx context.Context, _ string, msgs []Message, each func(int, ReadResult)) {
	var uids []uint32
	for _, msg := range msgs {
		uids = append(uids, msg.UID)
	}
	p.mu.Lock()
	p.batches = append(p.batches, uids)
	p.mu.Unlock()
	p.started <- struct{}{}
	answer := func(i int) {
		if err := p.failures[msgs[i].UID]; err != nil {
			each(i, ReadResult{Err: err})
			return
		}
		each(i, ReadResult{Letter: Letter{Message: msgs[i], Body: "body", HTMLKnown: true}})
	}
	var held []int
	for i, msg := range msgs {
		if p.early[msg.UID] {
			answer(i)
		} else {
			held = append(held, i)
		}
	}
	select {
	case <-p.release:
	case <-ctx.Done():
		for _, i := range held {
			each(i, ReadResult{Err: ctx.Err()})
		}
		return
	}
	for _, i := range held {
		answer(i)
	}
}

func (p *batchProvider) Read(_ context.Context, _ string, msg Message) (Letter, error) {
	p.mu.Lock()
	p.singles = append(p.singles, msg.UID)
	p.mu.Unlock()
	return Letter{Message: msg, Body: "body", HTMLKnown: true}, nil
}

func (p *batchProvider) asked() (batches [][]uint32, singles []uint32) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([][]uint32(nil), p.batches...), append([]uint32(nil), p.singles...)
}

func batchOf(uids ...uint32) []Message {
	var msgs []Message
	for _, uid := range uids {
		msgs = append(msgs, Message{UID: uid, Validity: 1})
	}
	return msgs
}

// The reader opens a message whose speculative batch is already on its way.
func TestMessageOpenedDuringABatchSharesItsAnswer(t *testing.T) {
	provider := newBatchProvider()
	cache := NewCache(provider)
	batch := make(chan []ReadResult, 1)
	go func() { batch <- ReadMany(context.Background(), cache, "INBOX", batchOf(1, 2, 3)) }()
	<-provider.started
	opened := readAsync(cache, context.Background(), Message{UID: 2, Validity: 1})
	select {
	case a := <-opened:
		t.Fatalf("message answered before its batch: %v", a.err)
	case <-time.After(50 * time.Millisecond):
	}
	close(provider.release)
	if a := requireAnswer(t, opened, "opened message"); a.err != nil || a.letter.Body != "body" {
		t.Fatalf("opened message got %q, %v", a.letter.Body, a.err)
	}
	for i, result := range <-batch {
		if result.Err != nil || result.Letter.UID != uint32(i+1) {
			t.Fatalf("batch message %d: %v", i, result.Err)
		}
	}
	if batches, singles := provider.asked(); len(batches) != 1 || len(singles) != 0 {
		t.Fatalf("provider was asked %v and %v", batches, singles)
	}
	// What the batch read is now in memory.
	results := ReadMany(context.Background(), cache, "INBOX", batchOf(1, 2, 3))
	if batches, _ := provider.asked(); len(batches) != 1 || results[2].Letter.Body != "body" {
		t.Fatal("cached batch was read again")
	}
}

// One of a batch's messages may be a large attachment, a command of its own
// that takes seconds. A message that has arrived is the reader's at once.
func TestMessageOpenedDuringABatchDoesNotWaitForTheOthers(t *testing.T) {
	provider := newBatchProvider()
	provider.early = map[uint32]bool{1: true}
	cache := NewCache(provider)
	batch := make(chan []ReadResult, 1)
	go func() { batch <- ReadMany(context.Background(), cache, "INBOX", batchOf(1, 2, 3)) }()
	<-provider.started
	opened := readAsync(cache, context.Background(), Message{UID: 1, Validity: 1})
	if a := requireAnswer(t, opened, "message that has arrived"); a.err != nil || a.letter.Body != "body" {
		t.Fatalf("opened message got %q, %v", a.letter.Body, a.err)
	}
	select {
	case <-batch:
		t.Fatal("the batch was over before its other messages arrived")
	default:
	}
	close(provider.release)
	for i, result := range <-batch {
		if result.Err != nil || result.Letter.UID != uint32(i+1) {
			t.Fatalf("batch message %d: %v", i, result.Err)
		}
	}
	if batches, singles := provider.asked(); len(batches) != 1 || len(singles) != 0 {
		t.Fatalf("provider was asked %v and %v", batches, singles)
	}
}

// Leaving the mailbox abandons its speculative batch; the message the reader
// opened from it is still wanted.
func TestMessageOpenedDuringAnAbandonedBatchIsReadAnyway(t *testing.T) {
	provider := newBatchProvider()
	cache := NewCache(provider)
	speculative, abandon := context.WithCancel(context.Background())
	batch := make(chan []ReadResult, 1)
	go func() { batch <- ReadMany(speculative, cache, "INBOX", batchOf(1, 2, 3)) }()
	<-provider.started
	opened := readAsync(cache, context.Background(), Message{UID: 2, Validity: 1})
	time.Sleep(20 * time.Millisecond) // let the read join the batch
	abandon()
	for _, result := range <-batch {
		if !errors.Is(result.Err, context.Canceled) {
			t.Fatalf("abandoned batch reported %v", result.Err)
		}
	}
	if a := requireAnswer(t, opened, "opened message"); a.err != nil || a.letter.Body != "body" {
		t.Fatalf("opened message got %q, %v", a.letter.Body, a.err)
	}
	if _, singles := provider.asked(); len(singles) != 1 || singles[0] != 2 {
		t.Fatalf("opened message was read as %v", singles)
	}
}

func TestBatchReadsOnlyWhatTheDiskCacheLacks(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store, err := OpenStore("person@example.com")
	if err != nil {
		t.Fatal(err)
	}
	store.SaveLetter("INBOX", Letter{Message: Message{UID: 2, Validity: 1}, Body: "from disk", HTMLKnown: true})
	store.SaveLetter("INBOX", Letter{Message: Message{UID: 4, Validity: 1}, Body: "older copy", HTMLKnown: true})
	provider := newBatchProvider()
	provider.failures = map[uint32]error{4: ErrOffline, 5: ErrOffline}
	close(provider.release)
	service := WithStore(provider, store)
	msgs := batchOf(1, 2, 3, 4, 5)
	msgs[3].IsDraft = true // a draft is always read again
	results := ReadMany(context.Background(), service, "INBOX", msgs)
	if batches, _ := provider.asked(); len(batches) != 1 || len(batches[0]) != 4 {
		t.Fatalf("provider was asked for %v", batches)
	}
	if results[1].Letter.Body != "from disk" || results[0].Err != nil || results[2].Err != nil {
		t.Fatalf("cached=%q fresh errors=%v %v", results[1].Letter.Body, results[0].Err, results[2].Err)
	}
	if results[3].Err != nil || results[3].Letter.Body != "older copy" {
		t.Fatalf("draft the provider could not read lost its saved copy: %q %v", results[3].Letter.Body, results[3].Err)
	}
	if !errors.Is(results[4].Err, ErrOffline) {
		t.Fatalf("message with no copy anywhere reported %v", results[4].Err)
	}
	if saved, err := store.Letter("INBOX", msgs[0]); err != nil || saved.Body != "body" {
		t.Fatalf("fetched message was not saved: %v", err)
	}
}

func TestProvidersWithoutBatchesReadAFewSideBySide(t *testing.T) {
	provider := newSlowReader()
	if BatchesReads(NewCache(provider)) || !BatchesReads(NewCache(newBatchProvider())) {
		t.Fatal("batching provider misidentified")
	}
	done := make(chan []ReadResult, 1)
	go func() { done <- ReadMany(context.Background(), NewCache(provider), "INBOX", batchOf(1, 2, 3, 4, 5)) }()
	for range sideBySideReads {
		requireStarted(t, provider)
	}
	select {
	case <-provider.started:
		t.Fatalf("more than %d reads ran at once", sideBySideReads)
	case <-time.After(50 * time.Millisecond):
	}
	close(provider.release)
	for i, result := range <-done {
		if result.Err != nil || result.Letter.UID != uint32(i+1) {
			t.Fatalf("message %d: %v", i, result.Err)
		}
	}
}

// unevenReader reads message 1 at once and the others only when released.
type unevenReader struct {
	Service
	mu      sync.Mutex
	asked   map[uint32]int
	started chan uint32
	release chan struct{}
}

func (u *unevenReader) Read(ctx context.Context, _ string, m Message) (Letter, error) {
	u.mu.Lock()
	u.asked[m.UID]++
	u.mu.Unlock()
	u.started <- m.UID
	if m.UID != 1 {
		select {
		case <-u.release:
		case <-ctx.Done():
			return Letter{}, ctx.Err()
		}
	}
	return Letter{Message: m, Body: "body", HTMLKnown: true}, nil
}

// The same holds for a provider that reads side by side: the message that has
// come in is not held back for its neighbours.
func TestMessageReadSideBySideDoesNotWaitForTheOthers(t *testing.T) {
	provider := &unevenReader{asked: map[uint32]int{}, started: make(chan uint32, 8), release: make(chan struct{})}
	cache := NewCache(provider)
	batch := make(chan []ReadResult, 1)
	go func() { batch <- ReadMany(context.Background(), cache, "INBOX", batchOf(1, 2, 3)) }()
	for range 3 {
		select {
		case <-provider.started:
		case <-time.After(5 * time.Second):
			t.Fatal("side-by-side reads never started")
		}
	}
	opened := readAsync(cache, context.Background(), Message{UID: 1, Validity: 1})
	if a := requireAnswer(t, opened, "message that has arrived"); a.err != nil || a.letter.Body != "body" {
		t.Fatalf("opened message got %q, %v", a.letter.Body, a.err)
	}
	close(provider.release)
	<-batch
	provider.mu.Lock()
	defer provider.mu.Unlock()
	if provider.asked[1] != 1 {
		t.Fatalf("the message was read %d times", provider.asked[1])
	}
}
