package background

import (
	"bytes"
	"context"
	"errors"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"poste/internal/mailbox"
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
		accounts: func() (map[string]string, error) {
			return map[string]string{"person@example.com": "person@example.com"}, nil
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
		accounts: func() (map[string]string, error) {
			return map[string]string{"person@example.com": "person@example.com"}, nil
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

func (p *batchingProvider) ReadMany(ctx context.Context, folder string, msgs []mailbox.Message) []mailbox.ReadResult {
	p.mu.Lock()
	p.batches = append(p.batches, len(msgs))
	p.mu.Unlock()
	results := make([]mailbox.ReadResult, len(msgs))
	for i, msg := range msgs {
		results[i].Letter, results[i].Err = p.Service.Read(ctx, folder, msg)
	}
	return results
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
