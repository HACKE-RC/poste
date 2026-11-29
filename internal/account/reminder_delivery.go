package account

import (
	"context"
	"strings"
	"time"

	"github.com/hacke-rc/poste/internal/notify"
)

func DeliverDueReminders(ctx context.Context, now time.Time) (ReminderStats, error) {
	prefs, err := LoadPreferences()
	if err != nil {
		return ReminderStats{}, err
	}
	registry, err := Accounts()
	if err != nil {
		return ReminderStats{}, err
	}
	allowed := make(map[string]bool, len(registry.Accounts))
	for _, identity := range registry.Accounts {
		allowed[strings.ToLower(identity.Key())] = true
	}
	enabled := func(key string) bool {
		opts := NotificationOptions(prefs, key)
		quiet, err := opts.QuietHours.Contains(now)
		return allowed[strings.ToLower(key)] && opts.Enabled && !opts.Muted && !quiet && err == nil
	}
	return ProcessReminders(ctx, now, enabled, func(ctx context.Context, r Reminder) error {
		title, body := "Mail reminder", r.Message.Subject
		if r.Kind == ReminderSnooze {
			title = "Snoozed mail is ready"
		}
		if prefs.HideEmailAddresses {
			body = "Open Poste to review your reminder"
		}
		return notify.Deliver(ctx, notify.Notification{
			Key:     r.NotificationKey(),
			Summary: title,
			Body:    body,
			Sound:   prefs.NotificationSound,
			Action:  &notify.Target{AccountID: r.Account, Folder: r.Folder, Message: r.Message},
		})
	})
}
