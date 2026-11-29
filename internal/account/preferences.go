package account

import (
	"encoding/json"
	"errors"
	"os"
)

type RemoteImagePolicy string

const (
	RemoteImagesAlways  RemoteImagePolicy = "always"
	RemoteImagesAsk     RemoteImagePolicy = "ask"
	RemoteImagesNever   RemoteImagePolicy = "never"
	RemoteImagesTrusted RemoteImagePolicy = "trusted"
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
	Theme                     string              `json:"theme"`
	ListWidth                 int                 `json:"list_width"`
	Compact                   bool                `json:"compact"`
	HideEmailAddresses        bool                `json:"hide_email_addresses"`
	ShowUnreadCounts          bool                `json:"show_unread_counts"`
	HoverHighlight            bool                `json:"hover_highlight"`
	MarkRead                  bool                `json:"mark_read_on_preview"`
	ExpandQuotes              bool                `json:"expand_quotes"`
	RenderImages              bool                `json:"render_images"`
	OriginalHTML              bool                `json:"original_html"`
	RenderMarkdown            bool                `json:"render_markdown"`
	LiveSearch                bool                `json:"live_search"`
	RemoteImages              RemoteImagePolicy   `json:"remote_images"`
	TrustedImageSenders       map[string][]string `json:"trusted_image_senders,omitempty"`
	RefreshSeconds            int                 `json:"refresh_seconds"`
	CacheMB                   int                 `json:"cache_mb"`
	Startup                   StartupPolicy       `json:"startup"`
	SendDelay                 int                 `json:"send_delay_seconds"`
	VimBindings               bool                `json:"vim_bindings"`
	SyncDrafts                bool                `json:"sync_drafts"`
	Editor                    string              `json:"editor,omitempty"`
	SpellCheck                bool                `json:"spell_check"`
	NotificationsEnabled      bool                `json:"notifications_enabled"`
	NotificationSound         bool                `json:"notification_sound"`
	MailToasts                bool                `json:"mail_toasts"`
	NotificationQuietHours    bool                `json:"notification_quiet_hours"`
	NotificationQuietStart    string              `json:"notification_quiet_start"`
	NotificationQuietEnd      string              `json:"notification_quiet_end"`
	MutedNotificationAccounts map[string]bool     `json:"muted_notification_accounts,omitempty"`
	DictationMode             DictationMode       `json:"dictation_mode"`
	DictationHoldMS           int                 `json:"dictation_hold_ms"`
	DictationTimeoutSeconds   int                 `json:"dictation_timeout_seconds"`
	DictationModel            string              `json:"dictation_model"`
}

const (
	defaultDictationHoldMS         = 500
	defaultDictationTimeoutSeconds = 120
)

func DefaultPreferences() Preferences {
	return Preferences{
		Theme:                   "poste",
		RenderImages:            true,
		RemoteImages:            RemoteImagesAlways,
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

func LoadPreferences() (Preferences, error) {
	data, err := readFile(preferencesFile)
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
	return p, err
}

func normalizePreferences(p *Preferences) {
	if p.Theme == "" {
		p.Theme = "poste"
	}
	switch p.RemoteImages {
	case RemoteImagesAlways, RemoteImagesAsk, RemoteImagesNever, RemoteImagesTrusted:
	default:
		p.RemoteImages = RemoteImagesAlways
	}
	if p.TrustedImageSenders == nil {
		p.TrustedImageSenders = make(map[string][]string)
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
	return writeJSON(preferencesFile, p)
}
