package background

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
)

func TestSyncInboxWarmsPagesAndBodiesOnce(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store, err := mailbox.OpenStore("demo@example.com")
	if err != nil {
		t.Fatal(err)
	}
	service := mailbox.NewCache(mailbox.WithStore(mailbox.NewDemo(), store))
	folders, err := service.Folders()
	if err != nil {
		t.Fatal(err)
	}
	inbox := ""
	for _, folder := range folders {
		if folder.Role == mailbox.FolderInbox {
			inbox = folder.Path
		}
	}
	first, err := syncInbox(context.Background(), service, store, inbox, defaultBodyBudget, nil)
	if err != nil || first.Messages == 0 || first.Downloaded == 0 || first.Failed != 0 {
		t.Fatalf("first sync=%#v err=%v", first, err)
	}
	page, _, err := store.Page(inbox, "", 0)
	if err != nil || len(page.Messages) == 0 {
		t.Fatal("recent page was not cached")
	}
	letter, err := store.Letter(inbox, page.Messages[0])
	if err != nil || !letter.HTMLKnown {
		t.Fatal("recent body was not cached")
	}
	second, err := syncInbox(context.Background(), service, store, inbox, defaultBodyBudget, nil)
	if err != nil || second.Downloaded != 0 || second.Cached != second.Messages {
		t.Fatalf("repeat sync=%#v err=%v", second, err)
	}
}

// lockedBuffer is a log sink a worker may still write to while the test reads it.
type lockedBuffer struct {
	mu   sync.Mutex
	data bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.data.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.data.String()
}

func stopDaemon(t *testing.T, d daemon, output *lockedBuffer, running <-chan struct{}) time.Duration {
	t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.run(ctx, output) }()
	select {
	case <-running:
	case <-time.After(5 * time.Second):
		t.Fatal("account worker never started")
	}
	asked := time.Now()
	stop()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("daemon did not stop")
	}
	return time.Since(asked)
}

// A worker inside a provider or keyring exchange that cannot be interrupted
// once kept the service from stopping until systemd killed it.
func TestDaemonStopsWithoutAWorkerThatCannotBeInterrupted(t *testing.T) {
	running := make(chan struct{})
	stuck := make(chan struct{})
	defer close(stuck)
	d := daemon{
		accounts: func() (map[string]rememberedAccount, error) {
			return map[string]rememberedAccount{"person@example.com": {key: "person@example.com"}}, nil
		},
		runAccount: func(context.Context, string, *log.Logger) { close(running); <-stuck },
		reminders:  func(ctx context.Context, _ *log.Logger) { <-ctx.Done() },
		scan:       time.Hour,
		grace:      50 * time.Millisecond,
	}
	var output lockedBuffer
	stopDaemon(t, d, &output, running)
	if !strings.Contains(output.String(), "did not end") {
		t.Fatalf("leaving work behind was not logged: %q", output.String())
	}
}

func TestDaemonStopsAsSoonAsItsWorkersDo(t *testing.T) {
	running := make(chan struct{})
	d := daemon{
		accounts: func() (map[string]rememberedAccount, error) {
			return map[string]rememberedAccount{"person@example.com": {key: "person@example.com"}}, nil
		},
		runAccount: func(ctx context.Context, _ string, _ *log.Logger) { close(running); <-ctx.Done() },
		reminders:  func(ctx context.Context, _ *log.Logger) { <-ctx.Done() },
		scan:       time.Hour,
		grace:      time.Minute,
	}
	var output lockedBuffer
	if took := stopDaemon(t, d, &output, running); took > 5*time.Second || output.String() != "" {
		t.Fatalf("clean stop took %s and logged %q", took, output.String())
	}
}

// waitingReads is an account whose message downloads never finish by themselves.
type waitingReads struct {
	mailbox.Service
	started chan struct{}
}

func (w *waitingReads) Read(ctx context.Context, _ string, _ mailbox.Message) (mailbox.Letter, error) {
	w.started <- struct{}{}
	<-ctx.Done()
	return mailbox.Letter{}, ctx.Err()
}

func TestStoppingAbandonsTheInboxDownload(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store, err := mailbox.OpenStore("demo@example.com")
	if err != nil {
		t.Fatal(err)
	}
	provider := &waitingReads{Service: mailbox.NewDemo(), started: make(chan struct{}, 64)}
	service := mailbox.NewCache(mailbox.WithStore(provider, store))
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := syncInbox(ctx, service, store, "INBOX", defaultBodyBudget, nil)
		done <- err
	}()
	select {
	case <-provider.started:
	case <-time.After(5 * time.Second):
		t.Fatal("no message download started")
	}
	stop()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("stopped sync reported %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("sync kept downloading after it was told to stop")
	}
	if more := len(provider.started); more != 0 {
		t.Fatalf("sync started %d more downloads after it was told to stop", more)
	}
}

// batchingProvider fetches a batch of bodies in one exchange, as Gmail does.
type batchingProvider struct {
	mailbox.Service
	mu      sync.Mutex
	batches []int
	singles int
}

func (p *batchingProvider) ReadEach(ctx context.Context, folder string, msgs []mailbox.Message, each func(int, mailbox.ReadResult)) {
	p.mu.Lock()
	p.batches = append(p.batches, len(msgs))
	p.mu.Unlock()
	for i, msg := range msgs {
		letter, err := p.Service.Read(ctx, folder, msg)
		each(i, mailbox.ReadResult{Letter: letter, Err: err})
	}
}

func (p *batchingProvider) Read(ctx context.Context, folder string, msg mailbox.Message) (mailbox.Letter, error) {
	p.mu.Lock()
	p.singles++
	p.mu.Unlock()
	return p.Service.Read(ctx, folder, msg)
}

// Each provider exchange costs Gmail a third of a second, so the bodies of a
// sync travel in batches instead of one by one.
func TestInboxDownloadTravelsInBatches(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store, err := mailbox.OpenStore("demo@example.com")
	if err != nil {
		t.Fatal(err)
	}
	provider := &batchingProvider{Service: mailbox.NewDemo()}
	service := mailbox.NewCache(mailbox.WithStore(provider, store))
	stats, err := syncInbox(context.Background(), service, store, "INBOX", defaultBodyBudget, nil)
	if err != nil || stats.Downloaded == 0 || stats.Failed != 0 {
		t.Fatalf("sync=%#v err=%v", stats, err)
	}
	fetched := 0
	for _, size := range provider.batches {
		if size > downloadBatch {
			t.Fatalf("a batch carried %d bodies", size)
		}
		fetched += size
	}
	if provider.singles != 0 || fetched != stats.Downloaded || len(provider.batches) != (stats.Downloaded+downloadBatch-1)/downloadBatch {
		t.Fatalf("%d bodies took %d batches and %d single reads", stats.Downloaded, len(provider.batches), provider.singles)
	}
	again, err := syncInbox(context.Background(), service, store, "INBOX", defaultBodyBudget, nil)
	if err != nil || again.Downloaded != 0 || again.Cached != again.Messages {
		t.Fatalf("repeat sync=%#v err=%v", again, err)
	}
}

// thirtyBodies is an Inbox of thirty small messages fetched in batches, whose
// first failing exchanges answer for none of their messages.
type thirtyBodies struct {
	mailbox.Service
	failing int
}

var errExchange = errors.New("connection reset")

func (b *thirtyBodies) ListPage(_ context.Context, _, _ string, before, _ uint32, limit int) (mailbox.Page, error) {
	page := mailbox.Page{Total: 30, Validity: 1}
	uid := uint32(30)
	if before != 0 {
		uid = before - 1
	}
	for ; uid >= 1 && len(page.Messages) < limit; uid-- {
		page.Messages = append(page.Messages, mailbox.Message{UID: uid, Validity: 1, Size: 100})
	}
	if uid >= 1 {
		page.NextBefore = uid + 1
	}
	return page, nil
}

func (b *thirtyBodies) ReadEach(_ context.Context, _ string, msgs []mailbox.Message, each func(int, mailbox.ReadResult)) {
	failed := b.failing > 0
	if failed {
		b.failing--
	}
	for i, msg := range msgs {
		if failed {
			each(i, mailbox.ReadResult{Err: errExchange})
			continue
		}
		each(i, mailbox.ReadResult{Letter: mailbox.Letter{Message: msg, Body: "body", HTMLKnown: true}})
	}
}

// One exchange that fails takes every message it carried with it. That is one
// failure, not ten: the worker must not give the account up over it.
func TestOneFailedBatchDoesNotEndTheInboxDownload(t *testing.T) {
	for failing, want := range map[int]SyncStats{
		1: {Messages: 30, Downloaded: 20, Failed: 10},
		2: {Messages: 30, Downloaded: 10, Failed: 20},
	} {
		t.Setenv("XDG_CACHE_HOME", t.TempDir())
		store, err := mailbox.OpenStore("demo@example.com")
		if err != nil {
			t.Fatal(err)
		}
		service := mailbox.NewCache(mailbox.WithStore(&thirtyBodies{failing: failing}, store))
		if stats, err := syncInbox(context.Background(), service, store, "INBOX", defaultBodyBudget, nil); err != nil || stats != want {
			t.Fatalf("%d failed exchanges, then working ones: sync=%#v err=%v", failing, stats, err)
		}
	}
	// Three in a row is an account that is not answering.
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store, err := mailbox.OpenStore("demo@example.com")
	if err != nil {
		t.Fatal(err)
	}
	service := mailbox.NewCache(mailbox.WithStore(&thirtyBodies{failing: 3}, store))
	if _, err := syncInbox(context.Background(), service, store, "INBOX", defaultBodyBudget, nil); !errors.Is(err, errExchange) {
		t.Fatalf("three failed exchanges in a row: %v", err)
	}
}

type offlineSendTrap struct {
	mailbox.Offline
	sends int
}

func (p *offlineSendTrap) Send(mailbox.Draft) error {
	p.sends++
	return mailbox.ErrOffline
}

func TestBackgroundSessionDoesNotFlushWaitingSendsWhileOffline(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	const email = "offline@example.com"
	store, err := mailbox.OpenStore(email)
	if err != nil {
		t.Fatal(err)
	}
	// Cached folders exist on disk, but the live provider is unreachable.
	store.SaveFolders([]mailbox.Folder{{Name: "Inbox", Path: "INBOX", Role: mailbox.FolderInbox}})
	waiting := account.DraftRecord{
		ID:    account.NewDraftID(),
		Email: email,
		State: account.DraftStateWaiting,
		Draft: mailbox.Draft{To: "friend@example.com", Subject: "later", Body: "send when online"},
	}
	if err := account.SaveDraftRecord(waiting); err != nil {
		t.Fatal(err)
	}
	trap := &offlineSendTrap{}
	logger := log.New(io.Discard, "", 0)
	err = (*startupBroker)(nil).runAccountWithService(context.Background(), email, trap, store, logger)
	if !errors.Is(err, mailbox.ErrOffline) {
		t.Fatalf("offline session error = %v, want ErrOffline", err)
	}
	if trap.sends != 0 {
		t.Fatalf("offline session attempted %d send(s) before verifying connectivity", trap.sends)
	}
	got, err := account.LoadDraftRecord(email, waiting.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != account.DraftStateWaiting {
		t.Fatalf("waiting draft state = %s, want waiting", got.State)
	}
}
