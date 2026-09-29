package account

import (
	"encoding/json"
	"os"
	"path/filepath"
)

type Preferences struct {
	Theme                     string              `json:"theme"`
	ListWidth                 int                 `json:"list_width"`
	Compact                   bool                `json:"compact"`
	HideEmailAddresses        bool                `json:"hide_email_addresses"`
	ShowUnreadCounts          bool                `json:"show_unread_counts"`
	MarkRead                  bool                `json:"mark_read_on_preview"`
	ExpandQuotes              bool                `json:"expand_quotes"`
	RenderImages              bool                `json:"render_images"`
	OriginalHTML              bool                `json:"original_html"`
	RemoteImages              string              `json:"remote_images"`
	TrustedImageSenders       map[string][]string `json:"trusted_image_senders,omitempty"`
	RefreshSeconds            int                 `json:"refresh_seconds"`
	CacheMB                   int                 `json:"cache_mb"`
	Startup                   string              `json:"startup"`
	SendDelay                 int                 `json:"send_delay_seconds"`
	VimBindings               bool                `json:"vim_bindings"`
	SyncDrafts                bool                `json:"sync_drafts"`
	NotificationsEnabled      bool                `json:"notifications_enabled"`
	NotificationSound         bool                `json:"notification_sound"`
	NotificationQuietHours    bool                `json:"notification_quiet_hours"`
	NotificationQuietStart    string              `json:"notification_quiet_start"`
	NotificationQuietEnd      string              `json:"notification_quiet_end"`
	MutedNotificationAccounts map[string]bool     `json:"muted_notification_accounts,omitempty"`
	DictationMode             string              `json:"dictation_mode"`
	DictationHoldMS           int                 `json:"dictation_hold_ms"`
	DictationTimeoutSeconds   int                 `json:"dictation_timeout_seconds"`
	DictationModel            string              `json:"dictation_model"`
}

const (
	defaultDictationMode           = "hold"
	defaultDictationHoldMS         = 500
	defaultDictationTimeoutSeconds = 120
)

func normalizeDictation(p *Preferences) {
	switch p.DictationMode {
	case "hold", "toggle", "off":
	default:
		p.DictationMode = defaultDictationMode
	}
	if p.DictationHoldMS < 200 || p.DictationHoldMS > 1500 {
		p.DictationHoldMS = defaultDictationHoldMS
	}
	if p.DictationTimeoutSeconds < 15 || p.DictationTimeoutSeconds > 300 {
		p.DictationTimeoutSeconds = defaultDictationTimeoutSeconds
	}
}

func DefaultPreferences() Preferences {
	return Preferences{Theme: "poste", RemoteImages: "ask", RefreshSeconds: 120, CacheMB: 128, Startup: "last", SendDelay: 10, SyncDrafts: true, NotificationQuietStart: "22:00", NotificationQuietEnd: "08:00", DictationMode: defaultDictationMode, DictationHoldMS: defaultDictationHoldMS, DictationTimeoutSeconds: defaultDictationTimeoutSeconds}
}

func LoadPreferences() (Preferences, error) {
	d, err := dir()
	if err != nil {
		return Preferences{}, err
	}
	b, err := os.ReadFile(filepath.Join(d, "preferences.json"))
	if os.IsNotExist(err) {
		return DefaultPreferences(), nil
	}
	if err != nil {
		return Preferences{}, err
	}
	p := DefaultPreferences()
	err = json.Unmarshal(b, &p)
	if p.Theme == "" {
		p.Theme = "poste"
	}
	if p.RemoteImages != "never" && p.RemoteImages != "trusted" {
		p.RemoteImages = "ask"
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
	if p.Startup != "default" {
		p.Startup = "last"
	}
	normalizeDictation(&p)
	return p, err
}

func SavePreferences(p Preferences) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return write("preferences.json", b)
}
