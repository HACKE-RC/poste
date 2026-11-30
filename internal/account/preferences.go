package account

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"sync"

	"github.com/hacke-rc/poste/internal/localfs"
)

type StartupPolicy string

const (
	StartupLast    StartupPolicy = "last"
	StartupDefault StartupPolicy = "default"
)

type DictationMode string

const (
	DictationHold   DictationMode = "hold"
	DictationToggle DictationMode = "toggle"
	DictationOff    DictationMode = "off"
)

type Preferences struct {
	Theme                     string          `json:"theme"`
	ListWidth                 int             `json:"list_width"`
	Compact                   bool            `json:"compact"`
	HideEmailAddresses        bool            `json:"hide_email_addresses"`
	ShowUnreadCounts          bool            `json:"show_unread_counts"`
	HoverHighlight            bool            `json:"hover_highlight"`
	MarkRead                  bool            `json:"mark_read_on_preview"`
	ExpandQuotes              bool            `json:"expand_quotes"`
	RenderImages              bool            `json:"render_images"`
	OriginalHTML              bool            `json:"original_html"`
	RenderMarkdown            bool            `json:"render_markdown"`
	LiveSearch                bool            `json:"live_search"`
	RefreshSeconds            int             `json:"refresh_seconds"`
	CacheMB                   int             `json:"cache_mb"`
	Startup                   StartupPolicy   `json:"startup"`
	SendDelay                 int             `json:"send_delay_seconds"`
	VimBindings               bool            `json:"vim_bindings"`
	SyncDrafts                bool            `json:"sync_drafts"`
	Editor                    string          `json:"editor,omitempty"`
	SpellCheck                bool            `json:"spell_check"`
	NotificationsEnabled      bool            `json:"notifications_enabled"`
	NotificationSound         bool            `json:"notification_sound"`
	MailToasts                bool            `json:"mail_toasts"`
	NotificationQuietHours    bool            `json:"notification_quiet_hours"`
	NotificationQuietStart    string          `json:"notification_quiet_start"`
	NotificationQuietEnd      string          `json:"notification_quiet_end"`
	MutedNotificationAccounts map[string]bool `json:"muted_notification_accounts,omitempty"`
	DictationMode             DictationMode   `json:"dictation_mode"`
	DictationHoldMS           int             `json:"dictation_hold_ms"`
	DictationTimeoutSeconds   int             `json:"dictation_timeout_seconds"`
	DictationModel            string          `json:"dictation_model"`
	OnboardingDone            bool            `json:"onboarding_done,omitempty"`
}

const (
	defaultDictationHoldMS         = 500
	defaultDictationTimeoutSeconds = 120
)

func DefaultPreferences() Preferences {
	return Preferences{
		Theme:                   "poste",
		RenderImages:            true,
		RefreshSeconds:          120,
		CacheMB:                 128,
		Startup:                 StartupLast,
		SendDelay:               10,
		SyncDrafts:              true,
		HoverHighlight:          true,
		RenderMarkdown:          true,
		LiveSearch:              true,
		SpellCheck:              true,
		MailToasts:              true,
		NotificationQuietStart:  "22:00",
		NotificationQuietEnd:    "08:00",
		DictationMode:           DictationHold,
		DictationHoldMS:         defaultDictationHoldMS,
		DictationTimeoutSeconds: defaultDictationTimeoutSeconds,
	}
}

type cachedPreferences struct {
	path  string
	info  os.FileInfo
	prefs Preferences
}

var (
	prefsCacheMu sync.RWMutex
	prefsCache   cachedPreferences
)

func clonePreferences(p Preferences) Preferences {
	if p.MutedNotificationAccounts != nil {
		p.MutedNotificationAccounts = maps.Clone(p.MutedNotificationAccounts)
	}
	return p
}

func LoadPreferences() (Preferences, error) {
	d, err := localfs.ConfigDir()
	if err != nil {
		return Preferences{}, err
	}
	path := filepath.Join(d, preferencesFile)
	info, statErr := os.Stat(path)
	if errors.Is(statErr, os.ErrNotExist) {
		return DefaultPreferences(), nil
	}
	if statErr != nil {
		return Preferences{}, statErr
	}
	prefsCacheMu.RLock()
	if prefsCache.path == path && prefsCache.info != nil && os.SameFile(prefsCache.info, info) &&
		prefsCache.info.Size() == info.Size() && prefsCache.info.ModTime().Equal(info.ModTime()) {
		p := clonePreferences(prefsCache.prefs)
		prefsCacheMu.RUnlock()
		return p, nil
	}
	prefsCacheMu.RUnlock()

	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return DefaultPreferences(), nil
	}
	if err != nil {
		return Preferences{}, err
	}
	// Corrupt JSON is reported, but whatever decoded is still returned over the
	// defaults and normalized, so callers that ignore the error stay usable.
	p := DefaultPreferences()
	err = json.Unmarshal(data, &p)
	normalizePreferences(&p)
	if err == nil {
		if after, sErr := os.Stat(path); sErr == nil && os.SameFile(info, after) && info.Size() == after.Size() && info.ModTime().Equal(after.ModTime()) {
			prefsCacheMu.Lock()
			prefsCache = cachedPreferences{path: path, info: after, prefs: clonePreferences(p)}
			prefsCacheMu.Unlock()
		}
	}
	return p, err
}

func normalizePreferences(p *Preferences) {
	if p.Theme == "" {
		p.Theme = "poste"
	}
	if p.ListWidth != 0 && (p.ListWidth < 25 || p.ListWidth > 50) {
		p.ListWidth = 0
	}
	if p.RefreshSeconds < 0 || p.RefreshSeconds > 3600 {
		p.RefreshSeconds = 120
	}
	if p.CacheMB < 32 || p.CacheMB > 1024 {
		p.CacheMB = 128
	}
	if p.SendDelay < 0 || p.SendDelay > 30 {
		p.SendDelay = 10
	}
	if p.Startup != StartupDefault {
		p.Startup = StartupLast
	}
	switch p.DictationMode {
	case DictationHold, DictationToggle, DictationOff:
	default:
		p.DictationMode = DictationHold
	}
	if p.DictationHoldMS < 200 || p.DictationHoldMS > 1500 {
		p.DictationHoldMS = defaultDictationHoldMS
	}
	if p.DictationTimeoutSeconds < 15 || p.DictationTimeoutSeconds > 300 {
		p.DictationTimeoutSeconds = defaultDictationTimeoutSeconds
	}
}

func SavePreferences(p Preferences) error {
	err := writeJSON(preferencesFile, p)
	prefsCacheMu.Lock()
	prefsCache = cachedPreferences{}
	prefsCacheMu.Unlock()
	return err
}
