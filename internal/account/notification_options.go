package account

import (
	"github.com/hacke-rc/poste/internal/notify"
	"strings"
)

func NotificationOptions(prefs Preferences, key string) notify.Options {
	muted := false
	for account, value := range prefs.MutedNotificationAccounts {
		if value && strings.EqualFold(account, key) {
			muted = true
			break
		}
	}
	return notify.Options{
		Enabled:            prefs.NotificationsEnabled,
		Sound:              prefs.NotificationSound,
		Muted:              muted,
		HideEmailAddresses: prefs.HideEmailAddresses,
		QuietHours: notify.QuietHours{
			Enabled: prefs.NotificationQuietHours,
			Start:   prefs.NotificationQuietStart,
			End:     prefs.NotificationQuietEnd,
		},
	}
}
