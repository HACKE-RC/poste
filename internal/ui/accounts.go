package ui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/hacke-rc/poste/internal/account"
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

// accountLabelWithin fits the open account's label to width cells. Accounts
// that share an address differ only in their provider, so the address gives
// way first and the provider always shows.
func (m Model) accountLabelWithin(width int) string {
	a := m.currentIdentity()
	if m.email == allAccountsKey || !m.sharedAddress(a) {
		return m.clip(m.accountAddressLabel(), width)
	}
	provider := " · " + a.ProviderLabel()
	room := width - ansi.StringWidth(provider)
	if room < 1 {
		return clip(a.ProviderLabel(), width)
	}
	return m.clip(a.Email, room) + provider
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
	snapshot.graphics = nil
	snapshot.menu = overlay{}
	snapshot.returnAccount = ""
	// Drop transient rendering, preview, and page buffers from background
	// accounts so switching accounts does not retain megabytes per account.
	if !snapshot.demo && snapshot.store != nil {
		snapshot.letter = nil
	}
	snapshot.thread = conversationView{}
	snapshot.html = htmlView{}
	snapshot.imageContent, snapshot.imageProtocol = "", ""
	snapshot.attachments = attachmentView{}
	snapshot.preloaded = nil
	snapshot.searchExcerpts = searchExcerptState{}
	snapshot.spot = spotlightState{}
	snapshot.peek = peekState{}
	snapshot.readerFind.source, snapshot.readerFind.matches = "", nil
	snapshot.readerLines, snapshot.readerLineWidths = nil, nil
	snapshot.viewport.SetContent("")
	snapshot.draftRecords = nil
	if snapshot.mode != modeCompose {
		snapshot.clearComposeBuffers()
		snapshot.body.SetValue("")
	}
	m.accountViews[strings.ToLower(m.email)] = &snapshot
}
func (m *Model) switchAccount(email string) tea.Cmd {
	m.stopBrowserOAuth()
	m.stopMicrosoft()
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
	views, w, h, prefs, demo, graphics := m.accountViews, m.width, m.height, m.prefs, m.demo, m.graphics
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
		m.busy, m.reading, m.syncing, m.listingFolders = false, false, false, false
		m.toastTicking = false
		m.attachments.reading = false
		m.html.loading = false
		m.thread.loading, m.thread.reading = false, false
		m.resetImages()
		m.previewToken++
		m.loadToken++
		if m.online {
			cmd = m.load()
		} else {
			m.restoring = true
			m.syncing = true
			cmd = restoreAccount(m.email, m.folders)
		}
	} else {
		*m = newModel(demo, email, m.dictationRuntime)
		cmd = m.initialCommands()
	}
	privacyChanged := m.prefs.HideEmailAddresses != prefs.HideEmailAddresses
	m.accountViews, m.width, m.height, m.prefs = views, w, h, prefs
	if graphics != nil {
		m.graphics = graphics
	}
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
	m.openMenu(menuProviders)
	return nil
}

func (m *Model) startAccountSetup(provider string) tea.Cmd {
	m.stopBrowserOAuth()
	m.stopMicrosoft()
	if m.busy && !m.restoring {
		m.setStatus("Wait for the current operation to finish", true)
		return nil
	}
	m.rememberView()
	fresh := m.freshView(false)
	fresh.returnAccount = m.email
	*m = fresh
	m.openSetupForm(provider)
	return m.Init()
}

func accountsMenu() menuSpec {
	return menuSpec{
		title: "Accounts",
		context: func(m Model, width int) string {
			styles := themeStyles()
			return styles.accent.Render("● ") + styles.strong.Render(m.accountLabelWithin(max(1, width-2)))
		},
		// Add account shows its + on its own row.
		hints: hints(
			keyHint{"Enter", "switch"}, keyHint{"r", "rename"}, keyHint{"x", "remove"}, keyHint{"s", "signature"},
			keyHint{"d", "default sender"}, keyHint{"R", "reconnect"}, keyHint{"Esc", "back"},
		),
		items: Model.accountItems,
		cursor: func(m Model) int {
			for i, identity := range m.identities {
				if strings.EqualFold(identity.Key(), m.email) {
					return i
				}
			}
			return 0
		},
		choose: func(m *Model, item menuItem) tea.Cmd {
			if item.id == "add" {
				return m.addAccount()
			}
			if m.mode == modeCompose {
				return m.switchComposeSender(item.id)
			}
			return m.switchAccount(item.id)
		},
		key: (*Model).accountMenuKey,
	}
}

// accountItems lists every identity, the combined inbox and the add entry.
// The right-hand column marks the open account and shows unread totals.
func (m Model) accountItems() []menuItem {
	registry, _ := account.Accounts()
	var items []menuItem
	for _, a := range m.identities {
		detail := a.Email
		marker := ""
		if strings.EqualFold(a.Key(), m.email) {
			marker = "●"
		}
		if m.sharedAddress(a) {
			marker = fmt.Sprintf("%-2s%s", marker, a.ProviderLabel())
		}
		if strings.EqualFold(a.Key(), registry.Default) {
			detail += " · default sender"
		}
		if m.prefs.ShowUnreadCounts {
			badge := m.accountUnreadBadge(a.Key())
			detail += " · Inbox unread " + badge
			marker = strings.TrimSpace(marker + " " + badge)
		}
		items = append(items, menuItem{a.Key(), "ACCOUNTS", a.Label(), detail, marker})
	}
	if m.mode != modeCompose {
		marker := ""
		if m.email == allAccountsKey {
			marker = "●"
		}
		if m.prefs.ShowUnreadCounts {
			marker = strings.TrimSpace(marker + " " + m.accountUnreadBadge(allAccountsKey))
		}
		items = append(items, menuItem{allAccountsKey, "ACCOUNTS", "All accounts", "Combined inboxes", marker})
	}
	return append(items, menuItem{"add", "ACCOUNTS", "Add account", "Connect another mailbox", "+"})
}

// accountMenuKey handles the account list's management keys. Any other key
// in the demo explains why its accounts cannot be managed.
func (m *Model) accountMenuKey(key string) tea.Cmd {
	if key == "+" {
		return m.addAccount()
	}
	if m.demo {
		m.setStatus("Demo accounts are synthetic; connect an account to manage identities", false)
		return nil
	}
	item, ok := m.menuSelection()
	if !ok || item.id == "add" || item.id == allAccountsKey {
		return nil
	}
	email := item.id
	var identity account.Identity
	for _, a := range m.identities {
		if a.Key() == email {
			identity = a
		}
	}
	switch key {
	case "r":
		m.openIdentityPrompt(menuEditName, email, identity.Name)
	case "s":
		m.openIdentityPrompt(menuEditSignature, email, identity.Signature)
	case "x":
		m.openMenu(menuRemoveAccount)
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
		return restoreAccount(email, m.folders)
	}
	return nil
}

func providersMenu() menuSpec {
	return menuSpec{
		title:   "Add account",
		context: func(Model, int) string { return themeStyles().quiet.Render("Choose your email provider") },
		hints:   hints(keyHint{"Enter", "continue"}, keyHint{"Esc", "back"}),
		parent:  menuAccounts,
		width:   60,
		items: func(Model) []menuItem {
			return []menuItem{
				{account.GmailProvider, "PROVIDER", "Gmail", "Google Mail with an app password", ""},
				{account.MicrosoftProvider, "PROVIDER", "Microsoft Outlook", "Outlook, Hotmail or Microsoft 365 · Sign in in your browser", ""},
				{account.ICloudProvider, "PROVIDER", "iCloud Mail", "@icloud.com, @me.com, @mac.com · App-specific password", ""},
				{account.FastmailProvider, "PROVIDER", "Fastmail", "Fastmail and its domains · App password", ""},
				{account.YahooProvider, "PROVIDER", "Yahoo Mail", "Yahoo and Ymail addresses · App password", ""},
				{account.ProtonProvider, "PROVIDER", "Proton Mail", "Through Proton Mail Bridge on this computer", ""},
				{account.CustomProvider, "PROVIDER", "Other IMAP server", "Any provider with IMAP and SMTP · Enter its servers", ""},
			}
		},
		choose: func(m *Model, item menuItem) tea.Cmd {
			if m.mode == modeSetup {
				// Chosen from the sign-in form: switch the form, keep the address.
				m.menu = overlay{}
				m.openSetupForm(item.id)
				m.setStatus("", false)
				return nil
			}
			return m.startAccountSetup(item.id)
		},
	}
}

func removeAccountMenu() menuSpec {
	return menuSpec{
		title: "Remove account",
		items: func(Model) []menuItem {
			return []menuItem{
				{"cancel", "ACCOUNT", "Keep account", "Return without changes", "Esc"},
				{"remove", "ACCOUNT", "Remove this account", "Credentials removed; local mail and drafts remain", ""},
			}
		},
		choose: (*Model).removeAccount,
	}
}

// removeAccount forgets the account named by the popup's target. Removing
// the open account moves to another one, or to setup when it was the last.
func (m *Model) removeAccount(item menuItem) tea.Cmd {
	if item.id == "cancel" {
		m.openMenu(menuAccounts)
		return nil
	}
	email := m.menu.target
	current := strings.EqualFold(email, m.email)
	pending := 0
	if current {
		pending = len(m.outbox)
	} else if view := m.accountViews[strings.ToLower(email)]; view != nil {
		pending = len(view.outbox)
	}
	if pending > 0 {
		m.setStatus("Cancel pending sends in this account before removing it", true)
		return nil
	}
	if m.busy {
		m.setStatus("Wait for the current operation to finish", true)
		return nil
	}
	if err := account.Remove(email); err != nil {
		m.setStatus(err.Error(), true)
		return nil
	}
	delete(m.accountViews, strings.ToLower(email))
	r, _ := account.Accounts()
	m.identities = r.Accounts
	if !current {
		m.openMenu(menuAccounts)
		return nil
	}
	m.email = ""
	m.busy = false
	if len(r.Accounts) > 0 {
		return m.switchAccount(r.Active)
	}
	fresh := m.freshView(false)
	if !fresh.prefs.OnboardingDone {
		fresh.startOnboarding(false)
	} else {
		fresh.showProviderChooser()
	}
	*m = fresh
	return m.Init()
}

func identityPrompt(title string) menuSpec {
	return menuSpec{title: title, parent: menuAccounts, save: (*Model).saveIdentityEdit}
}

func (m *Model) openIdentityPrompt(kind menuKind, email, value string) {
	m.openPrompt(kind, email, value)
	m.menu.filter.CharLimit = 2000
}

func (m *Model) saveIdentityEdit() tea.Cmd {
	for _, a := range m.identities {
		if a.Key() != m.menu.target {
			continue
		}
		if m.menu.kind == menuEditName {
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
		m.openMenu(menuAccounts)
		m.setStatus("Account updated", false)
		return nil
	}
	return nil
}
