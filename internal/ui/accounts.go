package ui

import (
	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/account"
	"strings"
	"time"
)

func (m Model) currentIdentity() account.Identity {
	for _, a := range m.identities {
		if strings.EqualFold(a.Key(), m.email) {
			return a
		}
	}
	if address, ok := strings.CutPrefix(m.email, "microsoft:"); ok {
		return account.Identity{Email: address, Provider: account.MicrosoftProvider}
	}
	return account.Identity{Email: m.email}
}
func (m Model) mailAddress() string { return m.currentIdentity().Email }
func (m Model) sharedAddress(identity account.Identity) bool {
	for _, other := range m.identities {
		if strings.EqualFold(identity.Email, other.Email) && !strings.EqualFold(identity.Key(), other.Key()) {
			return true
		}
	}
	return false
}
func (m Model) accountLabel() string {
	if m.email == allAccountsKey {
		return "All accounts"
	}
	a := m.currentIdentity()
	if m.sharedAddress(a) {
		return a.Label() + " · " + a.ProviderLabel()
	}
	return a.Label()
}
func (m Model) accountAddressLabel() string {
	if m.email == allAccountsKey {
		return "All accounts"
	}
	a := m.currentIdentity()
	if m.sharedAddress(a) {
		return a.Email + " · " + a.ProviderLabel()
	}
	return a.Email
}
func (m *Model) rememberView() {
	if m.email == "" || m.returnAccount != "" || m.mode == modeSetup {
		return
	}
	if m.accountViews == nil {
		m.accountViews = map[string]*Model{}
	}
	snapshot := *m
	snapshot.mailRange = mailRange{}
	snapshot.accountViews = nil
	snapshot.menu = overlay{}
	snapshot.returnAccount = ""
	m.accountViews[strings.ToLower(m.email)] = &snapshot
}
func (m *Model) switchAccount(email string) tea.Cmd {
	email = strings.TrimSpace(email)
	if email == allAccountsKey {
		return m.openAllAccounts()
	}
	if m.busy && !m.restoring {
		m.setStatus("Wait for the current operation to finish", true)
		return nil
	}
	savedDemo := m.accountViews[strings.ToLower(email)] != nil && m.accountViews[strings.ToLower(email)].demo
	if !m.demo && !savedDemo {
		if err := account.Activate(email); err != nil && m.accountViews[strings.ToLower(email)] == nil {
			m.setStatus(err.Error(), true)
			return nil
		}
	}
	m.rememberView()
	views, w, h, prefs, demo := m.accountViews, m.width, m.height, m.prefs, m.demo
	unread := m.unreadRegistry()
	var cmd tea.Cmd
	if saved := views[strings.ToLower(email)]; saved != nil {
		*m = *saved
		// A view saved before its first fetch finished can now have a complete
		// disk snapshot. Hydrate it before waiting on credentials or the network.
		if !m.hasSnapshot && !m.online && m.mode != modeCompose {
			m.hydrate()
		}
		m.generation = generation.Add(1)
		m.notificationOpening = false
		m.busy, m.reading, m.syncing = false, false, false
		m.attachments.reading = false
		m.html.loading = false
		m.thread.loading, m.thread.reading = false, false
		m.imageContent = ""
		m.imageProtocol = ClearImages()
		m.previewToken++
		m.imageToken++
		m.loadToken++
		if m.online {
			cmd = m.load()
		} else {
			m.restoring = true
			m.syncing = true
			cmd = restoreAccount(m.email)
		}
	} else {
		*m = newModelWithRuntime(demo, email, m.dictationRuntime)
		cmd = m.initialCommands()
	}
	privacyChanged := m.prefs.HideEmailAddresses != prefs.HideEmailAddresses
	m.accountViews, m.width, m.height, m.prefs = views, w, h, prefs
	m.unread = unread
	// The chosen identity owns both the cached view and the visible switcher.
	m.email = email
	if m.letter == nil && m.store != nil {
		if item, ok := m.selected(); ok {
			if letter, err := m.store.Letter(m.folderPath(), item); err == nil {
				m.letter = &letter
				m.reading = false
			}
		}
	}
	if m.store != nil {
		m.store.SetBudget(prefs.CacheMB)
	}
	m.menu = overlay{}
	m.returnAccount = ""
	if !m.demo {
		m.refreshIdentities(email)
	}
	var previewCmd tea.Cmd
	if privacyChanged || prefs.HideEmailAddresses {
		previewCmd = m.resetPrivacyPreviews()
	}
	m.refreshTheme()
	_ = m.loadReminders()
	reminderCmd := m.refreshReminderPresentation(time.Now())
	return tea.Batch(m.spin.Tick, cmd, previewCmd, reminderCmd, m.refreshTimer(), m.refreshUnread())
}

// Saved identities are authoritative; live session-only connections remain
// reachable even when the system keyring cannot remember their password.
func (m *Model) refreshIdentities(current string) {
	r, err := account.Accounts()
	if err != nil {
		return
	}
	identities := append([]account.Identity(nil), r.Accounts...)
	add := func(email string, source []account.Identity) {
		if email == "" {
			return
		}
		for _, a := range identities {
			if strings.EqualFold(a.Key(), email) {
				return
			}
		}
		identity := account.IdentityFor(email)
		for _, a := range source {
			if strings.EqualFold(a.Key(), email) {
				identity = a
				break
			}
		}
		identities = append(identities, identity)
	}
	for _, view := range m.accountViews {
		if !view.demo && view.email != allAccountsKey {
			add(view.email, view.identities)
		}
	}
	add(current, m.identities)
	m.identities = identities
}
func (m *Model) addAccount() tea.Cmd {
	m.openMenu("providers")
	return nil
}

func (m *Model) startAccountSetup(provider string) tea.Cmd {
	if m.busy && !m.restoring {
		m.setStatus("Wait for the current operation to finish", true)
		return nil
	}
	m.rememberView()
	fresh := blankModelWithRuntime(false, m.dictationRuntime)
	fresh.returnAccount = m.email
	fresh.accountViews, fresh.identities = m.accountViews, m.identities
	fresh.width, fresh.height, fresh.prefs = m.width, m.height, m.prefs
	fresh.unread = m.unread
	fresh.microsoftSetup = provider == account.MicrosoftProvider
	*m = fresh
	if !m.microsoftSetup {
		m.setStatus("Add another Gmail account · Esc returns to mail", false)
	}
	return m.Init()
}
