package background

import (
	"context"
	"log"
	"time"

	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
	"github.com/hacke-rc/poste/internal/notify"
)

// Local deadlines are independent of network authentication and Inbox IDLE.
func runLocalReminders(ctx context.Context, logger *log.Logger) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		if _, err := account.DeliverDueReminders(ctx, time.Now()); err != nil {
			logger.Printf("reminders: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// runAccountWork brings the account up to date: queued actions, waiting sends,
// draft sync, unread totals. Each step runs to its end, because a change cut
// off mid-exchange has an unknown outcome; once ctx has ended the steps not
// yet begun are skipped.
func runAccountWork(ctx context.Context, email string, service mailbox.Service, logger *log.Logger) {
	steps := []func(){
		func() {
			if _, err := account.ReplayOperations(email, service); err != nil {
				logger.Printf("%s: queued actions: %v", email, err)
			}
		},
		func() {
			if _, err := account.FlushWaitingSends(email, service); err != nil {
				logger.Printf("%s: outbox: %v", email, err)
			}
		},
		func() {
			prefs, err := account.LoadPreferences()
			if err != nil {
				logger.Printf("settings: %v", err)
				return
			}
			if prefs.SyncDrafts {
				if err := account.SyncDrafts(service, email); err != nil {
					logger.Printf("%s: drafts: %v", email, err)
				}
			}
		},
		func() {
			if counter, ok := mailbox.As[mailbox.UnreadCounter](service); ok {
				if _, err := counter.UnreadCounts(); err != nil {
					logger.Printf("%s: unread totals: %v", email, err)
				}
			}
		},
	}
	for _, step := range steps {
		if ctx.Err() != nil {
			return
		}
		step()
	}
}

func checkArrivals(ctx context.Context, email, inbox string, service mailbox.Service, initial *mailbox.Page, logger *log.Logger) {
	prefs, err := account.LoadPreferences()
	if err != nil {
		logger.Printf("settings: %v", err)
		return
	}
	if _, err := notify.CheckInbox(ctx, email, inbox, service, initial, account.NotificationOptions(prefs, email)); err != nil {
		logger.Printf("%s: notifications: %v", email, err)
	}
}
