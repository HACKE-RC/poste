package ui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/background"
)

type settingsSection struct {
	id            menuKind
	title, detail string
}

// The Settings popup lists these sections. Accounts opens the account
// switcher; every other section lists the settings returned by Model.settings.
var settingsSections = []settingsSection{
	{menuAccounts, "Accounts", "Switch, add, rename, reconnect, signatures"},
	{menuAppearance, "Appearance", "Theme, pane width, density, hover, hide email addresses"},
	{menuReading, "Reading", "Read state, quotes, Markdown, live search, HTML, images"},
	{menuSync, "Sync & storage", "Refresh, startup, cache"},
	{menuNotifications, "Notifications", "Desktop alerts, new-mail toasts, sound, quiet hours"},
	{menuComposing, "Composing", "Send delay, editor, spelling, sending identity"},
	{menuDictation, "Dictation", "Voxtype voice input and push-to-talk behavior"},
}

func settingsSectionFor(kind menuKind) (settingsSection, bool) {
	for _, section := range settingsSections {
		if section.id == kind && kind != menuAccounts {
			return section, true
		}
	}
	return settingsSection{}, false
}

// setting is one row of a settings section: what it shows and what happens
// when it is chosen. Exactly one of toggle, number, edit and run is set.
type setting struct {
	id, title, detail string
	value             string

	toggle func(*Model) bool    // change the value in m.prefs; ←/→ do the same. False: nothing to save.
	number *numberField         // edit the number in place
	edit   func(*Model)         // edit text in a prompt
	run    func(*Model) tea.Cmd // open another screen or start a service action

	// A saved change redraws the screen. reset drops what the old value left
	// on it before that; reload starts what the new value needs after it.
	reset  func(*Model) tea.Cmd
	reload func(*Model) tea.Cmd
}

// inPlace reports a setting that changes without leaving the screen it was
// chosen from, which makes it safe to offer while composing.
func (s setting) inPlace() bool { return s.run == nil }

type numberField struct {
	unit      string
	min, max  int
	allowZero bool
	at        func(*account.Preferences) *int
}

func onOff(v bool) string {
	if v {
		return "On"
	}
	return "Off"
}

func (m *Model) onOffSetting(id, title, detail string, field func(*account.Preferences) *bool) setting {
	return setting{
		id: id, title: title, detail: detail,
		value: onOff(*field(&m.prefs)),
		toggle: func(m *Model) bool {
			value := field(&m.prefs)
			*value = !*value
			return true
		},
	}
}

func (m *Model) numberSetting(id, title, detail, value string, field numberField) setting {
	return setting{id: id, title: title, detail: detail, value: value, number: &field}
}

// settings lists a section's rows with their current values.
func (m Model) settings(section menuKind) []setting {
	p := m.prefs
	switch section {
	case menuAppearance:
		width := "automatic"
		if p.ListWidth != 0 {
			width = fmt.Sprintf("%d%%", p.ListWidth)
		}
		hideEmails := m.onOffSetting("hide-emails", "Hide email addresses", "Mask addresses on screen for streaming; hides image previews too. Mail is unchanged.", func(p *account.Preferences) *bool { return &p.HideEmailAddresses })
		hideEmails.reset = (*Model).resetPrivacyPreviews
		hideEmails.reload = func(m *Model) tea.Cmd { return tea.Batch(m.renderImages(), m.loadRemoteImages(false)) }
		return []setting{
			{id: "theme", title: "Theme", detail: "Open the theme picker.", value: themeStyles().theme.Name, run: (*Model).pickTheme},
			m.numberSetting("width", "Message list width", "Share of the window for the message list · 0 = automatic, or 25–50% · or drag the border", width,
				numberField{unit: "%", min: 25, max: 50, allowZero: true, at: func(p *account.Preferences) *int { return &p.ListWidth }}),
			m.onOffSetting("density", "Compact message rows", "Drop the blank line between messages to fit more on screen.", func(p *account.Preferences) *bool { return &p.Compact }),
			hideEmails,
			m.onOffSetting("hover", "Hover highlight and previews", "Tint what a click would hit; preview mail the pointer rests on.", func(p *account.Preferences) *bool { return &p.HoverHighlight }),
			m.onOffSetting("unread-counts", "Show unread counts", "Unread totals beside folders and accounts. Per-message unread markers always show.", func(p *account.Preferences) *bool { return &p.ShowUnreadCounts }),
		}
	case menuReading:
		quotes := m.onOffSetting("quotes", "Expand quoted history", "Show earlier quoted replies in full instead of collapsed.", func(p *account.Preferences) *bool { return &p.ExpandQuotes })
		quotes.reset = func(m *Model) tea.Cmd {
			m.showQuotes = m.prefs.ExpandQuotes
			return nil
		}
		renderImages := m.onOffSetting("render-images", "Image rendering", "Inline images and file previews in a direct Kitty terminal.", func(p *account.Preferences) *bool { return &p.RenderImages })
		renderImages.reset = (*Model).imageRenderingChanged
		renderImages.reload = (*Model).reloadImages
		return []setting{
			m.onOffSetting("mark", "Mark read when previewed", "Mark a message read as soon as it shows in the reader.", func(p *account.Preferences) *bool { return &p.MarkRead }),
			quotes,
			renderImages,
			m.onOffSetting("html", "Prefer original HTML in Kitty", "Open HTML mail in the sender's design; H switches back to text.", func(p *account.Preferences) *bool { return &p.OriginalHTML }),
			{
				id: "images", title: "Remote images", detail: "Requires Image rendering. Always loads them; Ask waits for i; Trusted senders loads only theirs.",
				value:  remoteImageMode(p.RemoteImages),
				toggle: (*Model).cycleRemoteImages,
				reset:  (*Model).remoteImagePolicyChanged,
				reload: func(m *Model) tea.Cmd {
					if m.prefs.RemoteImages == account.RemoteImagesTrusted || m.prefs.RemoteImages == account.RemoteImagesAlways {
						return m.loadRemoteImages(false)
					}
					return nil
				},
			},
			m.onOffSetting("markdown", "Format Markdown in plain-text mail", "Draw headings, lists, code and links in plain-text mail written in Markdown.", func(p *account.Preferences) *bool { return &p.RenderMarkdown }),
			m.onOffSetting("live-search", "Live search matches", "The search popup lists cached mail that matches while you type.", func(p *account.Preferences) *bool { return &p.LiveSearch }),
		}
	case menuSync:
		refresh := fmt.Sprintf("%d sec", p.RefreshSeconds)
		if p.RefreshSeconds == 0 {
			refresh = "manual"
		}
		startup := "Last used"
		if p.Startup == account.StartupDefault {
			startup = "Default sender"
		}
		serviceDetail, serviceAction := "Fetch recent Inbox mail even while Poste is closed", "Install…"
		if background.Installed() {
			serviceDetail, serviceAction = "Installed · Keeps recent mail cached for all saved accounts", "Remove…"
		}
		refreshSetting := m.numberSetting("refresh", "Background refresh", "How often to check for new mail · 0 = manual, up to 3600 seconds", refresh,
			numberField{unit: "seconds", min: 0, max: 3600, allowZero: true, at: func(p *account.Preferences) *int { return &p.RefreshSeconds }})
		refreshSetting.reload = func(m *Model) tea.Cmd {
			m.refreshEpoch++
			return m.refreshTimer()
		}
		return []setting{
			refreshSetting,
			{id: "background", title: "Background mail sync", detail: serviceDetail, value: serviceAction, run: (*Model).toggleBackgroundService},
			{id: "startup", title: "Startup account", detail: "Open on the account you used last, or on the default sender.", value: startup, toggle: (*Model).cycleStartupAccount},
			m.numberSetting("cache", "Cache budget per account", "Disk space for cached mail per account · 32–1024 MiB", fmt.Sprintf("%d MiB", p.CacheMB),
				numberField{unit: "MiB", min: 32, max: 1024, at: func(p *account.Preferences) *int { return &p.CacheMB }}),
			{id: "clear", title: "Clear this account's disk cache", detail: "Keeps credentials, drafts and current view", value: "Clear…", run: (*Model).clearDiskCache},
		}
	case menuComposing:
		spelling := m.onOffSetting("spelling", "Underline misspelled words", "Check the message body with the system spell checker after a pause in typing.", func(p *account.Preferences) *bool { return &p.SpellCheck })
		spelling.reset = func(m *Model) tea.Cmd {
			m.misspelled = nil
			return nil
		}
		spelling.reload = func(m *Model) tea.Cmd {
			if m.mode == modeCompose {
				return m.checkSpelling()
			}
			return nil
		}
		editor := strings.Join(m.editorCommand(), " ")
		if p.Editor == "" {
			editor += " (from environment)"
		}
		return []setting{
			m.numberSetting("delay", "Undo-send delay", "Time to cancel with z after sending · 0–30 seconds", fmt.Sprintf("%d sec", p.SendDelay),
				numberField{unit: "seconds", min: 0, max: 30, allowZero: true, at: func(p *account.Preferences) *int { return &p.SendDelay }}),
			{id: "vim", title: "Vim composer bindings", detail: "Edit drafts with Vim keys. Starts in Insert mode; Esc for Normal.", value: onOff(p.VimBindings), toggle: (*Model).toggleVimBindings},
			{id: "editor", title: "External editor", detail: "Editor command for writing the message body. Empty uses $VISUAL, then $EDITOR, then vi.", value: editor, edit: (*Model).openEditorSetting},
			spelling,
			m.onOffSetting("sync-drafts", "Sync drafts with mail provider", "Keep drafts in Gmail or Outlook too, so other mail apps see them.", func(p *account.Preferences) *bool { return &p.SyncDrafts }),
			{id: "identities", title: "Sending accounts & signatures", detail: "Account selection and individual signatures", value: "Open ›", run: opens(menuAccounts)},
		}
	case menuDictation:
		model := "Voxtype config"
		if p.DictationModel != "" {
			model = p.DictationModel
		}
		return []setting{
			{id: "dictation-mode", title: "Dictation mode", detail: "Hold Space requires a physical keyboard; if unavailable, Space remains ordinary input. Alt+D is always available when dictation is enabled.", value: dictationModeLabel(p.DictationMode), toggle: (*Model).cycleDictationMode},
			m.numberSetting("dictation-hold", "Hold delay", "Delay before hold-to-talk begins · 200–1500 milliseconds", fmt.Sprintf("%d ms", p.DictationHoldMS),
				numberField{unit: "milliseconds", min: 200, max: 1500, at: func(p *account.Preferences) *int { return &p.DictationHoldMS }}),
			m.numberSetting("dictation-timeout", "Dictation timeout", "Maximum recording time · 15–300 seconds", fmt.Sprintf("%d sec", p.DictationTimeoutSeconds),
				numberField{unit: "seconds", min: 15, max: 300, at: func(p *account.Preferences) *int { return &p.DictationTimeoutSeconds }}),
			{id: "dictation-model", title: "Voxtype model", detail: "Optional model name; it must already be installed with Voxtype. Empty uses the daemon configuration.", value: model, edit: (*Model).openDictationModel},
		}
	case menuNotifications:
		return []setting{
			m.onOffSetting("notify", "Desktop notifications", "Local alerts for new mail. Needs Background mail sync to alert while Poste is closed.", func(p *account.Preferences) *bool { return &p.NotificationsEnabled }),
			m.onOffSetting("notify-sound", "Notification sound", "Play a sound with new-mail alerts.", func(p *account.Preferences) *bool { return &p.NotificationSound }),
			m.onOffSetting("mail-toasts", "New-mail toasts", "A corner notice for new Inbox mail; click it to open the message.", func(p *account.Preferences) *bool { return &p.MailToasts }),
			m.onOffSetting("notify-quiet", "Quiet hours", "Silence alerts during the quiet hours window below.", func(p *account.Preferences) *bool { return &p.NotificationQuietHours }),
			{id: "notify-hours", title: "Quiet hours window", detail: "Local time, written HH:MM-HH:MM, for example 22:00-08:00.", value: p.NotificationQuietStart + "–" + p.NotificationQuietEnd, run: (*Model).openQuietHours},
			{id: "notify-account", title: "Mute this account", detail: "Suppress new-mail alerts for the current account.", value: onOff(p.MutedNotificationAccounts[strings.ToLower(m.email)]), toggle: (*Model).toggleAccountNotifications},
		}
	}
	return nil
}

func remoteImageMode(value account.RemoteImagePolicy) string {
	switch value {
	case account.RemoteImagesAlways:
		return "Always"
	case account.RemoteImagesTrusted:
		return "Trusted senders"
	case account.RemoteImagesNever:
		return "Never"
	default:
		return "Ask"
	}
}

func dictationModeLabel(value account.DictationMode) string {
	switch value {
	case account.DictationToggle:
		return "Alt+D toggle"
	case account.DictationOff:
		return "Off"
	default:
		return "Hold Space"
	}
}

func (m Model) settingItems(section menuKind) []menuItem {
	var items []menuItem
	for _, s := range m.settings(section) {
		items = append(items, menuItem{s.id, "", s.title, s.detail, s.value})
	}
	return items
}

func (m Model) findSetting(id string) (setting, bool) {
	for _, section := range settingsSections {
		for _, s := range m.settings(section.id) {
			if s.id == id {
				return s, true
			}
		}
	}
	return setting{}, false
}

func (m *Model) changeSetting(id string) tea.Cmd {
	s, ok := m.findSetting(id)
	switch {
	case !ok:
		return nil
	case s.number != nil:
		m.openNumberSetting(s)
		return nil
	case s.edit != nil:
		s.edit(m)
		return nil
	case s.run != nil:
		return s.run(m)
	}
	before := m.prefs
	if !s.toggle(m) {
		return nil
	}
	return m.persistSettings(before, s)
}

// persistSettings saves the preferences after s changed them and brings the
// screen in line; a failed save restores the previous preferences.
func (m *Model) persistSettings(before account.Preferences, s setting) tea.Cmd {
	m.prefs.Theme = themeStyles().theme.ID
	if err := account.SavePreferences(m.prefs); err != nil {
		m.prefs = before
		m.setStatus("Could not save settings: "+err.Error(), true)
		return nil
	}
	if m.store != nil {
		m.store.SetBudget(m.prefs.CacheMB)
	}
	var reset, reload tea.Cmd
	if s.reset != nil {
		reset = s.reset(m)
	}
	m.ensureVisible()
	m.updateBody()
	m.setStatus("Saved", false)
	if s.reload != nil {
		reload = s.reload(m)
	}
	return tea.Batch(reset, reload)
}

// What choosing the other settings does.

func (m *Model) pickTheme() tea.Cmd {
	m.menu = overlay{}
	m.openThemes()
	return nil
}

func (m *Model) toggleVimBindings() bool {
	m.vimFinishInsert()
	m.prefs.VimBindings = !m.prefs.VimBindings
	m.vim = composerVim{}
	return true
}

func (m *Model) cycleRemoteImages() bool {
	switch m.prefs.RemoteImages {
	case account.RemoteImagesAlways:
		m.prefs.RemoteImages = account.RemoteImagesTrusted
	case account.RemoteImagesTrusted:
		m.prefs.RemoteImages = account.RemoteImagesAsk
	case account.RemoteImagesAsk:
		m.prefs.RemoteImages = account.RemoteImagesNever
	default:
		m.prefs.RemoteImages = account.RemoteImagesAlways
	}
	return true
}

func (m *Model) cycleDictationMode() bool {
	switch m.prefs.DictationMode {
	case account.DictationHold:
		m.prefs.DictationMode = account.DictationToggle
	case account.DictationToggle:
		m.prefs.DictationMode = account.DictationOff
	default:
		m.prefs.DictationMode = account.DictationHold
	}
	if m.prefs.DictationMode == account.DictationHold {
		m.enableSpaceHold()
	}
	return true
}

func (m *Model) cycleStartupAccount() bool {
	if m.prefs.Startup == account.StartupLast {
		m.prefs.Startup = account.StartupDefault
	} else {
		m.prefs.Startup = account.StartupLast
	}
	return true
}

func (m *Model) toggleAccountNotifications() bool {
	if m.email == allAccountsKey || m.email == "" {
		m.setStatus("Choose one account before changing its notifications", false)
		return false
	}
	muted := make(map[string]bool, len(m.prefs.MutedNotificationAccounts)+1)
	for key, value := range m.prefs.MutedNotificationAccounts {
		muted[key] = value
	}
	key := strings.ToLower(m.email)
	muted[key] = !muted[key]
	m.prefs.MutedNotificationAccounts = muted
	return true
}

// imageRenderingChanged drops inline images from the screen when image
// rendering was just turned off.
func (m *Model) imageRenderingChanged() tea.Cmd {
	if m.prefs.RenderImages {
		return nil
	}
	m.resetRemoteImages()
	m.imageToken++
	m.imageContent = ""
	if !m.html.original || m.attachments.open {
		m.imageProtocol = ClearImages()
	}
	return nil
}

// reloadImages redraws whatever shows images under the new setting.
func (m *Model) reloadImages() tea.Cmd {
	if m.attachments.open {
		return m.loadAttachment()
	}
	if m.html.original {
		return nil
	}
	return tea.Batch(m.renderImages(), m.loadRemoteImages(false))
}

// remoteImagePolicyChanged removes loaded remote images once the policy
// forbids them.
func (m *Model) remoteImagePolicyChanged() tea.Cmd {
	if m.prefs.RemoteImages != account.RemoteImagesNever {
		return nil
	}
	m.remoteImages.token++
	m.remoteImages.loading = false
	m.remoteImages.rendered = nil
	m.remoteImages.protocol = ""
	m.remoteImages.loadedOnce = false
	return nil
}

type backgroundServiceResult struct {
	installed bool
	err       error
}

func (m *Model) toggleBackgroundService() tea.Cmd {
	installed := background.Installed()
	m.busy = true
	if installed {
		m.setStatus("Removing background mail sync…", false)
	} else {
		m.setStatus("Installing background mail sync…", false)
	}
	return func() tea.Msg {
		var err error
		if installed {
			err = background.Remove()
		} else {
			err = background.InstallCurrent()
		}
		return backgroundServiceResult{installed: !installed, err: err}
	}
}

func (m *Model) acceptBackgroundService(v backgroundServiceResult) tea.Cmd {
	m.busy = false
	switch {
	case v.err != nil:
		m.setStatus("Background sync: "+v.err.Error(), true)
	case v.installed:
		m.setStatus("Background mail sync installed and running", false)
	default:
		m.setStatus("Background mail sync removed", false)
	}
	return nil
}

func (m *Model) clearDiskCache() tea.Cmd {
	if m.store != nil {
		if err := m.store.Clear(); err != nil {
			m.setStatus(err.Error(), true)
			return nil
		}
	}
	m.setStatus("Disk cache removed; open mail remains in memory", false)
	return nil
}
