package background

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
)

const (
	pageCount           = 3
	maxBackgroundBody   = 8 << 20
	defaultBodyBudget   = 48 << 20
	idleRefreshWindow   = 20 * time.Minute
	idleReconnectWindow = 20 * time.Hour
	accountScanInterval = 30 * time.Second
	// shutdownGrace is how long Run waits for its workers once told to stop.
	// A worker can be inside a provider or keyring exchange that cannot be
	// interrupted. systemd kills the service 45 seconds after asking it to
	// stop, so Run leaves such a worker behind well before that.
	shutdownGrace = 10 * time.Second
)

type SyncStats struct {
	Messages, Cached, Downloaded, Skipped, Failed int
}

// rememberedAccount includes all connection-relevant identity fields
// (everything except display-only Name and Signature) so authorization or
// server changes replace the account's worker.
type rememberedAccount struct {
	key          string
	provider     string
	auth         string
	clientID     string
	tenant       string
	remoteID     string
	imapHost     string
	imapPort     int
	imapSecurity string
	imapUser     string
	smtpHost     string
	smtpPort     int
	smtpSecurity string
	smtpUser     string
	email        string
}

// daemon is the background service's supervisor: one worker per remembered
// account, plus the local reminder clock.
type daemon struct {
	accounts    func() (map[string]rememberedAccount, error)
	runAccount  func(ctx context.Context, email string, logger *log.Logger)
	reminders   func(ctx context.Context, logger *log.Logger)
	scan, grace time.Duration
}

// Run keeps every remembered account's recent Inbox cache warm. Account
// additions, removals and authorization changes are picked up without a restart.
func Run(ctx context.Context, output io.Writer) error {
	broker, err := startStartupBroker(ctx)
	if errors.Is(err, errStartupRunning) {
		return err
	}
	// IPC is an optimization: an unsupported platform or unavailable private
	// socket must not prevent background mail work or direct TUI connections.
	defer broker.close()
	return daemon{
		accounts:   rememberedAccounts,
		runAccount: broker.runAccount,
		reminders:  runLocalReminders,
		scan:       accountScanInterval,
		grace:      shutdownGrace,
	}.run(ctx, output)
}

// run returns once ctx ends and the workers have stopped, or after grace when
// one of them cannot be interrupted.
func (d daemon) run(ctx context.Context, output io.Writer) error {
	if output == nil {
		output = io.Discard
	}
	logger := log.New(output, "poste-sync: ", log.LstdFlags)
	type accountWorker struct {
		account rememberedAccount
		cancel  context.CancelFunc
		done    chan struct{}
	}
	workers := map[string]accountWorker{}
	stopping := map[string]chan struct{}{}
	var wg sync.WaitGroup
	wg.Go(func() { d.reminders(ctx, logger) })
	reconcile := func() {
		wanted, err := d.accounts()
		if err != nil {
			logger.Printf("accounts: %v", err)
			return
		}
		for key, done := range stopping {
			select {
			case <-done:
				delete(stopping, key)
			default:
			}
		}
		for key, worker := range workers {
			if wanted[key] != worker.account {
				worker.cancel()
				stopping[key] = worker.done
				delete(workers, key)
			}
		}
		for key, identity := range wanted {
			if _, ok := workers[key]; ok {
				continue
			}
			workerCtx, cancel := context.WithCancel(ctx)
			done := make(chan struct{})
			prev := stopping[key]
			delete(stopping, key)
			workers[key] = accountWorker{account: identity, cancel: cancel, done: done}
			wg.Go(func() {
				defer close(done)
				if prev != nil {
					select {
					case <-prev:
					case <-ctx.Done():
						return
					}
					if workerCtx.Err() != nil {
						return
					}
				}
				d.runAccount(workerCtx, identity.key, logger)
			})
		}
	}
	reconcile()
	ticker := time.NewTicker(d.scan)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			for _, worker := range workers {
				worker.cancel()
			}
			stopped := make(chan struct{})
			go func() { wg.Wait(); close(stopped) }()
			grace := time.NewTimer(d.grace)
			defer grace.Stop()
			select {
			case <-stopped:
			case <-grace.C:
				logger.Printf("stopping without work that did not end within %s", d.grace)
			}
			return nil
		case <-ticker.C:
			reconcile()
		}
	}
}

func rememberedAccountFor(identity account.Identity) rememberedAccount {
	return rememberedAccount{
		key:          identity.Key(),
		provider:     identity.Provider,
		auth:         identity.Auth,
		clientID:     identity.ClientID,
		tenant:       identity.Tenant,
		remoteID:     identity.RemoteID,
		imapHost:     identity.IMAPHost,
		imapPort:     identity.IMAPPort,
		imapSecurity: identity.IMAPSecurity,
		imapUser:     identity.IMAPUser,
		smtpHost:     identity.SMTPHost,
		smtpPort:     identity.SMTPPort,
		smtpSecurity: identity.SMTPSecurity,
		smtpUser:     identity.SMTPUser,
		email:        identity.Email,
	}
}

// rememberedAccounts maps case-folded keys to connection-relevant identity fields.
func rememberedAccounts() (map[string]rememberedAccount, error) {
	registry, err := account.Accounts()
	if err != nil {
		return nil, err
	}
	accounts := make(map[string]rememberedAccount, len(registry.Accounts))
	for _, identity := range registry.Accounts {
		if key := identity.Key(); key != "" {
			accounts[strings.ToLower(key)] = rememberedAccountFor(identity)
		}
	}
	return accounts, nil
}

func (broker *startupBroker) runAccount(ctx context.Context, email string, logger *log.Logger) {
	delay := time.Second
	for ctx.Err() == nil {
		started := time.Now()
		err := broker.runAccountSession(ctx, email, logger)
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) >= 30*time.Second {
			delay = time.Second
		}
		logger.Printf("%s: %v; retrying in %s", email, err, delay)
		if !wait(ctx, delay) {
			return
		}
		delay = min(delay*2, 5*time.Minute)
	}
}

func (broker *startupBroker) runAccountSession(ctx context.Context, email string, logger *log.Logger) error {
	syncer, err := account.OpenService(email)
	if err != nil {
		return err
	}
	defer closeService(syncer)
	store, err := mailbox.OpenStore(email)
	if err != nil {
		return err
	}
	return broker.runAccountWithService(ctx, email, syncer, store, logger)
}

func (broker *startupBroker) runAccountWithService(ctx context.Context, email string, syncer mailbox.Service, store *mailbox.Store, logger *log.Logger) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// The load error is ignored on purpose: whatever preferences came back,
	// saved or zero, only tune the budgets below.
	prefs, _ := account.LoadPreferences()
	store.SetBudget(prefs.CacheMB)
	persistent := mailbox.WithStore(syncer, store)
	account.AttachOperationJournal(persistent, email)
	// Confirm the provider is reachable before flushing queued sends or
	// replaying actions; persistent.Folders would silently fall back to cache.
	inbox, err := liveInboxPath(syncer, store)
	if err != nil {
		return err
	}
	runAccountWork(ctx, email, persistent, logger)

	bodyBudget := int64(defaultBodyBudget)
	if prefs.CacheMB > 0 {
		bodyBudget = min(bodyBudget, int64(prefs.CacheMB)<<19)
	}
	refresh := func() (SyncStats, bool, error) {
		live := false
		stats, err := syncInbox(ctx, persistent, store, inbox, bodyBudget, func(initial *mailbox.Page) {
			live = true
			checkArrivals(ctx, email, inbox, persistent, initial, logger)
		})
		return stats, live, err
	}
	logger.Printf("%s: syncing recent Inbox mail", email)
	stats, _, err := refresh()
	if err != nil {
		return err
	}
	logger.Printf("%s: %s", email, stats.String())
	// Register only after a successful warm-up. Remembered folders keep LIST
	// off the startup path; the broker always fetches a new provider page.
	if folders, err := store.Folders(); err == nil {
		unregister := broker.register(ctx, email, folders, inbox, persistent)
		defer unregister()
	}
	var sharedWatcher mailbox.Service
	if ms, ok := mailbox.As[*mailbox.Microsoft](syncer); ok {
		// Microsoft's WaitForMailboxUpdate only waits on a timer, so reusing
		// syncer avoids a redundant keyring read and bbolt open.
		sharedWatcher = ms
	}
	return watchInbox(ctx, email, inbox, sharedWatcher, logger, func() error {
		stats, live, err := refresh()
		if err != nil {
			return err
		}
		if !live {
			return mailbox.ErrOffline
		}
		runAccountWork(ctx, email, persistent, logger)
		if stats.Downloaded > 0 || stats.Failed > 0 {
			logger.Printf("%s: %s", email, stats.String())
		}
		return nil
	})
}

func liveInboxPath(service mailbox.Service, store *mailbox.Store) (string, error) {
	folders, err := service.Folders()
	if err != nil {
		return "", err
	}
	if store != nil {
		store.SaveFolders(folders)
	}
	for _, folder := range folders {
		if folder.Role != mailbox.FolderInbox {
			continue
		}
		if folder.Path == "" {
			break
		}
		return folder.Path, nil
	}
	return "", fmt.Errorf("mail provider did not expose an Inbox")
}

// watchInbox blocks on a dedicated provider connection (or sharedWatcher when
// provided) and calls changed after every Inbox update it reports. Dedicated
// connections are replaced once they are older than idleReconnectWindow.
func watchInbox(ctx context.Context, email, inbox string, sharedWatcher mailbox.Service, logger *log.Logger, changed func() error) error {
	watcher := sharedWatcher
	owned := watcher == nil
	if owned {
		var err error
		watcher, err = account.OpenService(email)
		if err != nil {
			return err
		}
		defer func() { closeService(watcher) }()
	}
	watcherStarted := time.Now()
	for ctx.Err() == nil {
		if owned && time.Since(watcherStarted) >= idleReconnectWindow {
			closeService(watcher)
			var err error
			watcher, err = account.OpenService(email)
			if err != nil {
				return err
			}
			watcherStarted = time.Now()
		}
		updates, ok := watcher.(interface {
			WaitForMailboxUpdate(context.Context, string, time.Duration) error
		})
		if !ok {
			return fmt.Errorf("background updates unavailable for this provider")
		}
		if err := updates.WaitForMailboxUpdate(ctx, inbox, idleRefreshWindow); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("mail updates: %w", err)
		}
		if err := changed(); err != nil {
			return err
		}
	}
	return nil
}

// Gmail's Close reports nothing while Microsoft's returns an error, so neither
// signature alone covers every provider.
func closeService(service mailbox.Service) {
	switch s := service.(type) {
	case interface{ Close() }:
		s.Close()
	case io.Closer:
		_ = s.Close()
	}
}

// downloadBatch is how many bodies one provider exchange carries when the
// provider fetches batches. Others are read one at a time, as before.
const downloadBatch = 10

// syncInbox lists the recent Inbox pages and downloads bodies that are not yet
// cached. arrived, when set, runs once the listing is known to be a live snapshot.
// It stops with ctx.Err() as soon as ctx ends.
func syncInbox(ctx context.Context, service mailbox.Service, store *mailbox.Store, inbox string, bodyBudget int64, arrived func(*mailbox.Page)) (SyncStats, error) {
	var stats SyncStats
	var messages []mailbox.Message
	var before, validity uint32
	var firstPage *mailbox.Page
	live := true
	for i := range pageCount {
		page, err := service.ListPage(ctx, inbox, "", before, validity, mailbox.PageSize)
		if err != nil {
			return stats, err
		}
		if i == 0 {
			copyPage := page
			firstPage = &copyPage
		}
		live = live && page.Notice == ""
		messages = append(messages, page.Messages...)
		before, validity = page.NextBefore, page.Validity
		if before == 0 {
			break
		}
	}
	stats.Messages = len(messages)
	if live && arrived != nil {
		arrived(firstPage)
	}
	group := 1
	if mailbox.BatchesReads(service) {
		group = downloadBatch
	}
	// used counts what was downloaded; planned, the estimate for the batch
	// being gathered, which its real sizes replace once it has been read.
	var used, planned int64
	var batch []mailbox.Message
	var estimates []int64
	consecutiveFailures := 0
	download := func() error {
		results := mailbox.ReadMany(ctx, service, inbox, batch)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// A failed exchange fails every message it carried, so what is
		// counted is exchanges from which nothing arrived.
		arrived := 0
		var failure error
		for n, read := range results {
			if read.Err != nil {
				stats.Failed++
				failure = read.Err
				continue
			}
			arrived++
			used += max(estimates[n], int64(read.Letter.Size))
			stats.Downloaded++
		}
		if arrived > 0 {
			consecutiveFailures = 0
		} else if failure != nil {
			consecutiveFailures++
			if consecutiveFailures >= 3 {
				return fmt.Errorf("three consecutive message fetches failed: %w", failure)
			}
		}
		batch, estimates, planned = batch[:0], estimates[:0], 0
		return nil
	}
	for _, message := range messages {
		if store.HasCompleteLetter(inbox, message) {
			stats.Cached++
			continue
		}
		size := int64(message.Size)
		if size <= 0 {
			size = 64 << 10
		}
		if size > maxBackgroundBody || used+planned+size > bodyBudget {
			stats.Skipped++
			continue
		}
		batch, estimates, planned = append(batch, message), append(estimates, size), planned+size
		if len(batch) == group {
			if err := download(); err != nil {
				return stats, err
			}
		}
	}
	if len(batch) > 0 {
		if err := download(); err != nil {
			return stats, err
		}
	}
	return stats, nil
}

func (s SyncStats) String() string {
	return fmt.Sprintf("%d recent messages · %d already cached · %d fetched · %d skipped · %d failed", s.Messages, s.Cached, s.Downloaded, s.Skipped, s.Failed)
}

func wait(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
