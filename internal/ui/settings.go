package ui

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/account"
	"poste/internal/background"
)

func onOff(v bool) string {
	if v {
		return "On"
	}
	return "Off"
}
func remoteImageMode(value string) string {
	switch value {
	case "trusted":
		return "Trusted senders"
	case "never":
		return "Never"
	default:
		return "Ask"
	}
}

// Settings and the command palette enumerate this same catalog. Setting IDs
// are namespaced in the palette so they cannot collide with mail commands.
var settingsSections = []struct{ id, title, detail string }{
	{"accounts", "Accounts", "Switch, add, rename, reconnect, signatures"},
	{"appearance", "Appearance", "Theme, pane width, density, hide email addresses"},
	{"reading", "Reading", "Read state, quoted history, HTML, remote images"},
	{"sync", "Sync & storage", "Refresh, startup, cache"},
	{"notifications", "Notifications", "Desktop alerts, sound, quiet hours, per-account mute"},
	{"composing", "Composing", "Send delay and sending identity"},
	{"dictation", "Dictation", "Voxtype voice input and push-to-talk behavior"},
}

func settingsDictationModeLabel(value string) string {
	switch value {
	case "toggle":
		return "Alt+D toggle"
	case "off":
		return "Off"
	default:
		return "Hold Space"
	}
}

// settingCommands offers every setting row as a palette command. IDs are
// namespaced so they cannot collide with mail commands.
func (m Model) settingCommands() []command {
	var list []command
	for _, section := range settingsSections {
		m.menu.kind = section.id
		for _, item := range m.settingItems() {
			_, numeric := m.numberSetting(item.id)
			// While composing, expose only in-place preferences. Navigation and
			// service actions must not interrupt or switch the active draft.
			if m.mode == modeCompose && !numeric && !isCycleSetting(item.id) && !isDictationModelSetting(item.id) {
				continue
			}
			sectionID, setting := section.id, item.id
			list = append(list, command{
				id:     "setting:" + sectionID + ":" + setting,
				group:  "PERSONALIZE",
				title:  item.title,
				detail: section.title + " · " + item.detail,
				key:    item.key,
				run:    func(m *Model) tea.Cmd { return m.runSettingCommand(sectionID, setting) },
			})
		}
	}
	return list
}

// runSettingCommand changes a setting from the palette. A number needs its
// settings section on screen to be edited in place.
func (m *Model) runSettingCommand(section, setting string) tea.Cmd {
	if _, numeric := m.numberSetting(setting); numeric {
		m.openMenu(section)
		for i, option := range m.settingItems() {
			if option.id == setting {
				m.menu.cursor = i
				break
			}
		}
	}
	return m.changeSetting(setting)
}

func (m Model) settingItems() []menuItem {
	p := m.prefs
	option := func(id, title, detail, value string) menuItem {
		return menuItem{id, "", title, detail, value}
	}
	number := func(id, title, detail, value string) menuItem {
		return menuItem{id, "", title, detail, value}
	}
	action := func(id, title, detail, key string) menuItem {
		return menuItem{id, "", title, detail, key}
	}
	switch m.menu.kind {
	case "appearance":
		width := "automatic"
		if p.ListWidth != 0 {
			width = fmt.Sprintf("%d%%", p.ListWidth)
		}
		return []menuItem{
			action("theme", "Theme", "Open the theme picker.", themeStyles().theme.Name),
			number("width", "Message list width", "Share of the window for the message list · 0 = automatic, or 25–50%", width),
			option("density", "Compact message rows", "Drop the blank line between messages to fit more on screen.", onOff(p.Compact)),
			{"hide-emails", "", "Hide email addresses", "Mask addresses on screen for streaming; hides image previews too. Mail is unchanged.", onOff(p.HideEmailAddresses)},
			{"unread-counts", "", "Show unread counts", "Unread totals beside folders and accounts. Per-message unread markers always show.", onOff(p.ShowUnreadCounts)},
		}
	case "reading":
		return []menuItem{
			option("mark", "Mark read when previewed", "Mark a message read as soon as it shows in the reader.", onOff(p.MarkRead)),
			option("quotes", "Expand quoted history", "Show earlier quoted replies in full instead of collapsed.", onOff(p.ExpandQuotes)),
			option("render-images", "Image rendering", "Inline images and file previews in a direct Kitty terminal.", onOff(p.RenderImages)),
			option("html", "Prefer original HTML in Kitty", "Open HTML mail in the sender's design; H switches back to text.", onOff(p.OriginalHTML)),
			{"images", "", "Remote images", "Requires Image rendering. Ask loads with i; trusted senders load automatically.", remoteImageMode(p.RemoteImages)},
		}
	case "sync":
		refresh := fmt.Sprintf("%d sec", p.RefreshSeconds)
		if p.RefreshSeconds == 0 {
			refresh = "manual"
		}
		startup := "Last used"
		if p.Startup == "default" {
			startup = "Default sender"
		}
		serviceDetail, serviceAction := "Fetch recent Inbox mail even while Poste is closed", "Install…"
		if background.Installed() {
			serviceDetail, serviceAction = "Installed · Keeps recent mail cached for all saved accounts", "Remove…"
		}
		return []menuItem{number("refresh", "Background refresh", "How often to check for new mail · 0 = manual, up to 3600 seconds", refresh), action("background", "Background mail sync", serviceDetail, serviceAction), option("startup", "Startup account", "Open on the account you used last, or on the default sender.", startup), number("cache", "Cache budget per account", "Disk space for cached mail per account · 32–1024 MiB", fmt.Sprintf("%d MiB", p.CacheMB)), action("clear", "Clear this account's disk cache", "Keeps credentials, drafts and current view", "Clear…")}
	case "composing":
		return []menuItem{number("delay", "Undo-send delay", "Time to cancel with z after sending · 0–30 seconds", fmt.Sprintf("%d sec", p.SendDelay)), option("vim", "Vim composer bindings", "Edit drafts with Vim keys. Starts in Insert mode; Esc for Normal.", onOff(p.VimBindings)), option("sync-drafts", "Sync drafts with mail provider", "Keep drafts in Gmail or Outlook too, so other mail apps see them.", onOff(p.SyncDrafts)), action("identities", "Sending accounts & signatures", "Account selection and individual signatures", "Open ›")}
	case "dictation":
		model := "Voxtype config"
		if p.DictationModel != "" {
			model = p.DictationModel
		}
		return []menuItem{
			option("dictation-mode", "Dictation mode", "Hold Space requires a physical keyboard; if unavailable, Space remains ordinary input. Alt+D is always available when dictation is enabled.", settingsDictationModeLabel(p.DictationMode)),
			number("dictation-hold", "Hold delay", "Delay before hold-to-talk begins · 200–1500 milliseconds", fmt.Sprintf("%d ms", p.DictationHoldMS)),
			number("dictation-timeout", "Dictation timeout", "Maximum recording time · 15–300 seconds", fmt.Sprintf("%d sec", p.DictationTimeoutSeconds)),
			action("dictation-model", "Voxtype model", "Optional model name; it must already be installed with Voxtype. Empty uses the daemon configuration.", model),
		}
	case "notifications":
		return []menuItem{
			{"notify", "", "Desktop notifications", "Local alerts for new mail. Needs Background mail sync to alert while Poste is closed.", onOff(p.NotificationsEnabled)},
			option("notify-sound", "Notification sound", "Play a sound with new-mail alerts.", onOff(p.NotificationSound)),
			option("notify-quiet", "Quiet hours", "Silence alerts during the quiet hours window below.", onOff(p.NotificationQuietHours)),
			{"notify-hours", "", "Quiet hours window", "Local time, written HH:MM-HH:MM, for example 22:00-08:00.", p.NotificationQuietStart + "–" + p.NotificationQuietEnd},
			{"notify-account", "", "Mute this account", "Suppress new-mail alerts for the current account.", onOff(p.MutedNotificationAccounts[strings.ToLower(m.email)])},
		}
	}
	return nil
}

type numberSetting struct {
	title, unit     string
	value, min, max int
	allowZero       bool
}

func (m Model) numberSetting(id string) (numberSetting, bool) {
	switch id {
	case "width":
		return numberSetting{"Message list width", "%", m.prefs.ListWidth, 25, 50, true}, true
	case "refresh":
		return numberSetting{"Background refresh", "seconds", m.prefs.RefreshSeconds, 0, 3600, true}, true
	case "cache":
		return numberSetting{"Cache budget per account", "MiB", m.prefs.CacheMB, 32, 1024, false}, true
	case "delay":
		return numberSetting{"Undo-send delay", "seconds", m.prefs.SendDelay, 0, 30, true}, true
	case "dictation-hold":
		return numberSetting{"Hold delay", "milliseconds", m.prefs.DictationHoldMS, 200, 1500, false}, true
	case "dictation-timeout":
		return numberSetting{"Dictation timeout", "seconds", m.prefs.DictationTimeoutSeconds, 15, 300, false}, true
	}
	return numberSetting{}, false
}

func isCycleSetting(id string) bool {
	switch id {
	case "density", "hide-emails", "unread-counts", "mark", "quotes", "html", "images", "render-images", "startup", "vim", "sync-drafts", "notify", "notify-sound", "notify-quiet", "notify-account", "dictation-mode":
		return true
	}
	return false
}

func isDictationModelSetting(id string) bool {
	return id == "dictation-model"
}

func (m *Model) openNumberSetting(id string) {
	spec, ok := m.numberSetting(id)
	if !ok {
		return
	}
	input := textinput.New()
	styles := themeStyles()
	input.Prompt = ""
	input.Placeholder = strconv.Itoa(spec.value)
	input.CharLimit = 4
	input.Width = max(1, len(input.Placeholder))
	input.TextStyle, input.PlaceholderStyle = styles.strong, styles.quiet
	input.Cursor.Style = styles.accent
	input.Focus()
	m.menu.numberInput = input
	m.menu.editingNumber = true
	m.menu.target = id
}

func (m *Model) saveNumberSetting() tea.Cmd {
	spec, ok := m.numberSetting(m.menu.target)
	if !ok {
		return nil
	}
	raw := strings.TrimSpace(m.menu.numberInput.Value())
	value, err := strconv.Atoi(raw)
	if raw == "" {
		value, err = spec.value, nil
	}
	valid := err == nil && value >= spec.min && value <= spec.max
	if spec.allowZero && value == 0 && err == nil {
		valid = true
	}
	if !valid {
		rangeText := fmt.Sprintf("%d–%d %s", spec.min, spec.max, spec.unit)
		if spec.allowZero && spec.min > 0 {
			rangeText = "0 or " + rangeText
		}
		m.setStatus("Enter "+rangeText, true)
		return nil
	}
	before := m.prefs
	switch m.menu.target {
	case "width":
		m.prefs.ListWidth = value
	case "refresh":
		m.prefs.RefreshSeconds = value
	case "cache":
		m.prefs.CacheMB = value
	case "delay":
		m.prefs.SendDelay = value
	case "dictation-hold":
		m.prefs.DictationHoldMS = value
	case "dictation-timeout":
		m.prefs.DictationTimeoutSeconds = value
	}
	id := m.menu.target
	cmd := m.persistSettings(before, id)
	if m.failure {
		return cmd
	}
	m.menu.editingNumber = false
	m.menu.numberInput.Blur()
	m.menu.target = ""
	m.setStatus("Saved", false)
	return cmd
}

func (m *Model) openDictationModel() {
	m.openMenu("edit-dictation-model")
	m.menu.filter.Placeholder = "Voxtype model name (empty = daemon config)"
	m.menu.filter.CharLimit = 200
	m.menu.filter.SetValue(m.prefs.DictationModel)
	m.menu.filter.Focus()
}

func (m *Model) saveDictationModel() tea.Cmd {
	before := m.prefs
	m.prefs.DictationModel = strings.TrimSpace(m.menu.filter.Value())
	cmd := m.persistSettings(before, "dictation-model")
	if m.failure {
		return cmd
	}
	m.openMenu("dictation")
	return cmd
}
func (m *Model) changeSetting(id string) tea.Cmd {
	if _, ok := m.numberSetting(id); ok {
		m.openNumberSetting(id)
		return nil
	}
	if id == "dictation-model" {
		m.openDictationModel()
		return nil
	}
	before := m.prefs
	switch id {
	case "vim":
		m.vimFinishInsert()
		m.prefs.VimBindings = !m.prefs.VimBindings
		m.vim = composerVim{}
	case "sync-drafts":
		m.prefs.SyncDrafts = !m.prefs.SyncDrafts
	case "notify":
		m.prefs.NotificationsEnabled = !m.prefs.NotificationsEnabled
	case "notify-sound":
		m.prefs.NotificationSound = !m.prefs.NotificationSound
	case "notify-quiet":
		m.prefs.NotificationQuietHours = !m.prefs.NotificationQuietHours
	case "notify-hours":
		m.openMenu("edit-notify-hours")
		m.menu.filter.SetValue(m.prefs.NotificationQuietStart + "-" + m.prefs.NotificationQuietEnd)
		return nil
	case "notify-account":
		if m.email == allAccountsKey || m.email == "" {
			m.setStatus("Choose one account before changing its notifications", false)
			return nil
		}
		muted := make(map[string]bool, len(m.prefs.MutedNotificationAccounts)+1)
		for key, value := range m.prefs.MutedNotificationAccounts {
			muted[key] = value
		}
		key := strings.ToLower(m.email)
		muted[key] = !muted[key]
		m.prefs.MutedNotificationAccounts = muted
	case "theme":
		m.menu = overlay{}
		m.openThemes()
		return nil
	case "unread-counts":
		m.prefs.ShowUnreadCounts = !m.prefs.ShowUnreadCounts
	case "density":
		m.prefs.Compact = !m.prefs.Compact
	case "hide-emails":
		m.prefs.HideEmailAddresses = !m.prefs.HideEmailAddresses
	case "mark":
		m.prefs.MarkRead = !m.prefs.MarkRead
	case "quotes":
		m.prefs.ExpandQuotes = !m.prefs.ExpandQuotes
	case "html":
		m.prefs.OriginalHTML = !m.prefs.OriginalHTML
	case "render-images":
		m.prefs.RenderImages = !m.prefs.RenderImages
	case "images":
		switch m.prefs.RemoteImages {
		case "ask":
			m.prefs.RemoteImages = "trusted"
		case "trusted":
			m.prefs.RemoteImages = "never"
		default:
			m.prefs.RemoteImages = "ask"
		}
	case "dictation-mode":
		switch m.prefs.DictationMode {
		case "hold":
			m.prefs.DictationMode = "toggle"
		case "toggle":
			m.prefs.DictationMode = "off"
		default:
			m.prefs.DictationMode = "hold"
		}
		if m.prefs.DictationMode == "hold" {
			m.enableSpaceHold()
		}
	case "startup":
		if m.prefs.Startup == "last" {
			m.prefs.Startup = "default"
		} else {
			m.prefs.Startup = "last"
		}
	case "identities":
		m.openMenu("accounts")
		return nil
	case "background":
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
	case "clear":
		if m.store != nil {
			if err := m.store.Clear(); err != nil {
				m.setStatus(err.Error(), true)
				return nil
			}
		}
		m.setStatus("Disk cache removed; open mail remains in memory", false)
		return nil
	}
	return m.persistSettings(before, id)
}

func (m *Model) persistSettings(before account.Preferences, id string) tea.Cmd {
	m.prefs.Theme = themeStyles().theme.ID
	if err := account.SavePreferences(m.prefs); err != nil {
		m.prefs = before
		m.setStatus("Could not save settings: "+err.Error(), true)
		return nil
	}
	if m.store != nil {
		m.store.SetBudget(m.prefs.CacheMB)
	}
	if id == "render-images" && !m.prefs.RenderImages {
		m.resetRemoteImages()
		m.imageToken++
		m.imageContent = ""
		if !m.html.original || m.attachments.open {
			m.imageProtocol = ClearImages()
		}
	}
	if id == "quotes" {
		m.showQuotes = m.prefs.ExpandQuotes
	}
	if id == "images" && m.prefs.RemoteImages == "never" {
		m.remoteImages.token++
		m.remoteImages.loading = false
		m.remoteImages.rendered = nil
		m.remoteImages.protocol = ""
		m.remoteImages.loadedOnce = false
	}
	var privacyCmd tea.Cmd
	if id == "hide-emails" {
		privacyCmd = m.resetPrivacyPreviews()
	}
	m.ensureVisible()
	m.updateBody()
	m.setStatus("Saved", false)
	if id == "hide-emails" {
		return tea.Batch(privacyCmd, m.renderImages(), m.loadRemoteImages(false))
	}
	if id == "refresh" {
		m.refreshEpoch++
		return m.refreshTimer()
	}
	if id == "render-images" {
		if m.attachments.open {
			return m.loadAttachment()
		}
		if m.html.original {
			return nil
		}
		return tea.Batch(m.renderImages(), m.loadRemoteImages(false))
	}
	if id == "images" && m.prefs.RemoteImages == "trusted" {
		return m.loadRemoteImages(false)
	}
	return nil
}
func (m *Model) accountMenuKey(key string) tea.Cmd {
	if m.demo && key != "+" {
		m.setStatus("Demo accounts are synthetic; connect an account to manage identities", false)
		return nil
	}
	if key == "+" {
		return m.addAccount()
	}
	items := m.menuItems()
	if len(items) == 0 {
		return nil
	}
	email := items[min(m.menu.cursor, len(items)-1)].id
	if email == "add" || email == allAccountsKey {
		return nil
	}
	var identity account.Identity
	for _, a := range m.identities {
		if a.Key() == email {
			identity = a
		}
	}
	switch key {
	case "r", "s":
		kind, value := "edit-name", identity.Name
		if key == "s" {
			kind, value = "edit-signature", identity.Signature
		}
		m.openMenu(kind)
		m.menu.target = email
		m.menu.filter.SetValue(value)
		m.menu.filter.CharLimit = 2000
		m.menu.filter.Focus()
	case "x":
		m.openMenu("remove")
		m.menu.target = email
	case "d":
		r, err := account.Accounts()
		if err == nil {
			r.Default = email
			err = account.SaveAccounts(r)
		}
		if err != nil {
			m.setStatus(err.Error(), true)
		} else {
			m.setStatus("Default sender/startup account: "+identity.Label(), false)
		}
	case "R":
		if !strings.EqualFold(email, m.email) {
			return m.switchAccount(email)
		}
		m.menu = overlay{}
		m.restoring = true
		m.syncing = true
		return restoreAccount(email)
	}
	return nil
}
func (m *Model) saveIdentityEdit() tea.Cmd {
	for _, a := range m.identities {
		if a.Key() == m.menu.target {
			if m.menu.kind == "edit-name" {
				a.Name = strings.TrimSpace(m.menu.filter.Value())
			} else {
				a.Signature = m.menu.filter.Value()
			}
			if err := account.UpdateIdentity(a); err != nil {
				m.setStatus(err.Error(), true)
				return nil
			}
			r, _ := account.Accounts()
			m.identities = r.Accounts
			m.openMenu("accounts")
			m.setStatus("Account updated", false)
			return nil
		}
	}
	return nil
}

type backgroundServiceResult struct {
	installed bool
	err       error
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
