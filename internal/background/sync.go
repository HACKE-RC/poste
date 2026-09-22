package background

import (
	"context"
	"fmt"
	"io"
	"log"
	"strings"
	"sync"
	"time"

	"poste/internal/account"
	"poste/internal/mailbox"
)

const (
	pageCount           = 3
	maxBackgroundBody   = 8 << 20
	defaultBodyBudget   = 48 << 20
	idleRefreshWindow   = 20 * time.Minute
	idleReconnectWindow = 20 * time.Hour
	accountScanInterval = 30 * time.Second
)

type SyncStats struct {
	Messages, Cached, Downloaded, Skipped, Failed int
}

type accountWorker struct {
	cancel context.CancelFunc
}

// Run keeps every remembered account's recent Inbox cache warm. Account
// additions and removals are picked up without restarting the service.
func Run(ctx context.Context, output io.Writer) error {
	if output == nil {
		output = io.Discard
	}
	logger := log.New(output, "poste-sync: ", log.LstdFlags)
	workers := map[string]accountWorker{}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); runLocalReminders(ctx, logger) }()
	reconcile := func() {
		registry, err := account.Accounts()
		if err != nil {
			logger.Printf("accounts: %v", err)
			return
		}
		wanted := make(map[string]string, len(registry.Accounts))
		for _, identity := range registry.Accounts {
			key := strings.ToLower(identity.Key())
			if key != "" {
				wanted[key] = identity.Key()
			}
		}
		for key, worker := range workers {
			if _, ok := wanted[key]; !ok {
				worker.cancel()
				delete(workers, key)
			}
		}
		for key, email := range wanted {
			if _, ok := workers[key]; ok {
				continue
			}
			workerCtx, cancel := context.WithCancel(ctx)
			workers[key] = accountWorker{cancel: cancel}
			wg.Add(1)
			go func() {
				defer wg.Done()
				runAccount(workerCtx, email, logger)
			}()
		}
	}
	reconcile()
	ticker := time.NewTicker(accountScanInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			for _, worker := range workers {
				worker.cancel()
			}
			wg.Wait()
			return nil
		case <-ticker.C:
			reconcile()
		}
	}
}

func runAccount(ctx context.Context, email string, logger *log.Logger) {
	delay := time.Second
	for ctx.Err() == nil {
		err := runAccountSession(ctx, email, logger)
		if ctx.Err() != nil {
			return
		}
		logger.Printf("%s: %v; retrying in %s", email, err, delay)
		if !wait(ctx, delay) {
			return
		}
		delay = min(delay*2, 5*time.Minute)
	}
}

func runAccountSession(ctx context.Context, email string, logger *log.Logger) error {
	syncer, err := account.OpenService(email)
	if err != nil {
		return err
	}
	defer closeService(syncer)
	store, err := mailbox.OpenStore(email)
	if err != nil {
		return err
	}
	prefs, _ := account.LoadPreferences()
	store.SetBudget(prefs.CacheMB)
	service := mailbox.NewCache(mailbox.WithStore(syncer, store))
	account.AttachOperationJournal(service, email)
	runAccountWork(email, service, logger)
	folders, err := service.Folders()
	if err != nil {
		return err
	}
	inbox := ""
	for _, folder := range folders {
		if folder.Role == "inbox" {
			inbox = folder.Path
			break
		}
	}
	if inbox == "" {
		return fmt.Errorf("mail provider did not expose an Inbox")
	}
	bodyBudget := int64(defaultBodyBudget)
	if prefs.CacheMB > 0 {
		bodyBudget = min(bodyBudget, int64(prefs.CacheMB)<<19)
	}
	logger.Printf("%s: syncing recent Inbox mail", email)
	stats, err := syncInboxObserved(service, store, inbox, bodyBudget, func([]mailbox.Message) { checkArrivals(ctx, email, inbox, service, logger) })
	if err != nil {
		return err
	}
	logger.Printf("%s: %s", email, stats.String())
	watcher, err := account.OpenService(email)
	if err != nil {
		return err
	}
	defer func() { closeService(watcher) }()
	watcherStarted := time.Now()
	for ctx.Err() == nil {
		if time.Since(watcherStarted) >= idleReconnectWindow {
			closeService(watcher)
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
		if err = updates.WaitForMailboxUpdate(ctx, inbox, min(idleRefreshWindow, time.Minute)); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("mail updates: %w", err)
		}
		runAccountWork(email, service, logger)
		stats, err = syncInboxObserved(service, store, inbox, bodyBudget, func([]mailbox.Message) { checkArrivals(ctx, email, inbox, service, logger) })
		if err != nil {
			return err
		}
		if stats.Downloaded > 0 || stats.Failed > 0 {
			logger.Printf("%s: %s", email, stats.String())
		}
	}
	return nil
}

func closeService(service mailbox.Service) {
	switch s := service.(type) {
	case interface{ Close() }:
		s.Close()
	case io.Closer:
		_ = s.Close()
	}
}

func syncInbox(service mailbox.Service, store *mailbox.Store, inbox string, bodyBudget int64) (SyncStats, error) {
	return syncInboxObserved(service, store, inbox, bodyBudget, nil)
}

func syncInboxObserved(service mailbox.Service, store *mailbox.Store, inbox string, bodyBudget int64, arrived func([]mailbox.Message)) (SyncStats, error) {
	var stats SyncStats
	var messages []mailbox.Message
	var before, validity uint32
	live := true
	for pageIndex := 0; pageIndex < pageCount; pageIndex++ {
		page, err := service.ListPage(inbox, "", before, validity, mailbox.PageSize)
		if err != nil {
			return stats, err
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
		arrived(messages)
	}
	var used int64
	consecutiveFailures := 0
	for _, message := range messages {
		if cached, err := store.Letter(inbox, message); err == nil && cached.HTMLKnown {
			stats.Cached++
			continue
		}
		size := int64(message.Size)
		if size <= 0 {
			size = 64 << 10
		}
		if size > maxBackgroundBody || used+size > bodyBudget {
			stats.Skipped++
			continue
		}
		letter, err := service.Read(inbox, message)
		if err != nil {
			stats.Failed++
			consecutiveFailures++
			if consecutiveFailures >= 3 {
				return stats, fmt.Errorf("three consecutive message fetches failed: %w", err)
			}
			continue
		}
		consecutiveFailures = 0
		used += max(size, int64(letter.Size))
		stats.Downloaded++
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
