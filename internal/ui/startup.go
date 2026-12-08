package ui

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/background"
	"github.com/hacke-rc/poste/internal/mailbox"

	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

type connected struct {
	identity       account.Identity
	signInRequired bool
	service        mailbox.Service
	email          string
	folders        []mailbox.Folder
	remembered     bool // folders are those of an earlier session, not listed yet
	startup        *background.StartupPage
	notice         string
	err            error
}

func New(demo bool) Model { return newModel(demo, "", nil) }

// blankModel is a view with no account: the setup screen. A nil runtime
// creates the dictation runtime that every later view of this process shares.
func blankModel(demo bool, runtime *dictationRuntime) Model {
	if runtime == nil {
		runtime = newDictationRuntime()
	}
	spin := spinner.New()
	spin.Spinner = spinner.Dot
	spin.Style = themeStyles().accent

	search := textinput.New()
	search.Placeholder = "Search this mailbox…"
	search.Prompt = "/ "
	search.CharLimit = 250
	readerSearch := textinput.New()
	readerSearch.Placeholder = "Find in this email…"
	readerSearch.Prompt = "/ "
	readerSearch.CharLimit = 250

	address, password := textinput.New(), textinput.New()
	address.Placeholder = "you@gmail.com"
	address.CharLimit = 254
	address.Focus()
	password.EchoMode = textinput.EchoPassword
	password.EchoCharacter = '•'
	password.CharLimit = 256
	imapServer, smtpServer := textinput.New(), textinput.New()
	imapServer.Placeholder, smtpServer.Placeholder = "imap.example.com", "smtp.example.com"
	imapServer.CharLimit, smtpServer.CharLimit = 256, 256
	imapPort, smtpPort := textinput.New(), textinput.New()
	imapPort.Placeholder, smtpPort.Placeholder = "993", "465"
	imapPort.SetValue("993")
	smtpPort.SetValue("465")
	imapPort.CharLimit, smtpPort.CharLimit = 5, 5
	imapUser, smtpUser, smtpPassword := textinput.New(), textinput.New(), textinput.New()
	imapUser.Placeholder, smtpUser.Placeholder = "if not the email address", "if different from IMAP"
	imapUser.CharLimit, smtpUser.CharLimit = 254, 254
	smtpPassword.Placeholder = "if different from IMAP"
	smtpPassword.EchoMode = textinput.EchoPassword
	smtpPassword.EchoCharacter = '•'
	smtpPassword.CharLimit = 256

	// Composer fields sit beside their labels, so they need no prompt, and
	// only To shows an example of what goes in it.
	to, subject, cc, bcc := textinput.New(), textinput.New(), textinput.New(), textinput.New()
	to.Placeholder = "name@example.com"
	to.CharLimit = 1000
	subject.CharLimit = 500
	for _, input := range []*textinput.Model{&to, &subject, &cc, &bcc} {
		input.Prompt = ""
	}
	body := textarea.New()
	body.Placeholder = "Write something worth sending."
	body.Prompt = ""
	body.CharLimit = 100000
	body.ShowLineNumbers = false
	// The terminal draws the cursor of every field poste places on screen.
	body.SetVirtualCursor(false)
	for _, input := range []*textinput.Model{&search, &readerSearch, &address, &password, &imapServer, &smtpServer, &imapUser, &smtpUser, &smtpPassword, &imapPort, &smtpPort, &to, &subject, &cc, &bcc} {
		input.SetVirtualCursor(false)
	}

	m := Model{
		drawn:             new(drawnCache),
		graphics:          new(graphicsState),
		generation:        generation.Add(1),
		demo:              demo,
		width:             120,
		height:            36,
		mode:              modeSetup,
		spin:              spin,
		search:            search,
		readerFind:        readerFind{input: readerSearch, current: -1},
		inputs:            []textinput.Model{address, password, imapServer, smtpServer, imapUser, smtpUser, smtpPassword, imapPort, smtpPort},
		setupIMAPSecurity: mailbox.SecurityTLS,
		setupSMTPSecurity: mailbox.SecurityTLS,
		remember:          true,
		compose:           []textinput.Model{to, subject, cc, bcc},
		body:              body,
		viewport:          viewport.New(viewport.WithWidth(60), viewport.WithHeight(20)),
		focus:             paneList,
		anchors:           []pageAnchor{{}},
		dictationRuntime:  runtime,
	}
	var err error
	if m.prefs, err = account.LoadPreferences(); err != nil {
		m.prefs = account.DefaultPreferences()
	}
	m.showQuotes = m.prefs.ExpandQuotes
	m.refreshTheme()
	return m
}

// newModel opens the demo, or the saved account that should be shown first.
// accountOverride names a specific account instead.
func newModel(demo bool, accountOverride string, runtime *dictationRuntime) Model {
	m := blankModel(demo, runtime)
	registry, _ := account.Accounts()
	m.identities = registry.Accounts
	if demo {
		m.startDemo(accountOverride)
	} else if saved, err := account.Load(); err == nil && saved.Email != "" {
		key := saved.AccountKey
		if m.prefs.Startup == account.StartupDefault && registry.Default != "" {
			key = registry.Default
		}
		if accountOverride != "" {
			key = accountOverride
		}
		m.resumeAccount(key)
	} else if !m.prefs.OnboardingDone {
		m.startOnboarding(false)
	} else {
		m.showProviderChooser()
	}
	if !m.demo && m.email != "" {
		m.history, _ = account.LoadHistory(m.email)
	}
	if m.store != nil {
		m.store.SetBudget(m.prefs.CacheMB)
	}
	m.refreshTheme()
	return m
}

func (m *Model) startDemo(accountOverride string) {
	m.stopBrowserOAuth()
	m.service = mailbox.NewDemo()
	m.online = true
	m.email = "you@gmail.com"
	if accountOverride != "" {
		m.email = accountOverride
	}
	m.identities = []account.Identity{
		{Email: "you@gmail.com", Name: "Personal · demo"},
		{Email: "work@gmail.com", Name: "Work · demo"},
	}
	m.seedDemoDrafts()
	m.mode = modeMail
	m.busy = true
	m.status = "Opening sample inbox…"
}

// resumeAccount shows a saved account's cached mail at once, when there is
// any, while Init reconnects it.
func (m *Model) resumeAccount(key string) {
	m.mode = modeConnecting
	m.email = key
	m.inputs[0].Blur()
	m.busy = true
	m.inputs[0].SetValue(m.mailAddress())
	m.restoring = true
	m.syncing = true
	m.store, _ = mailbox.OpenStore(key)
	m.setStatus("Opening your inbox…", false)
	m.hydrate()
}

func (m Model) initialCommands() tea.Cmd {
	if m.demo {
		service, email := m.service, m.email
		return tea.Batch(m.spin.Tick, func() tea.Msg {
			folders, err := service.Folders()
			return connected{service: service, email: email, folders: folders, err: err}
		})
	}
	if m.restoring {
		return tea.Batch(m.spin.Tick, restoreAccount(m.email, m.folders))
	}
	return tea.Batch(textinput.Blink, m.spin.Tick)
}

// restoreAccount connects a saved account. remembered are the folders the
// view already shows for it, if any.
func restoreAccount(email string, remembered []mailbox.Folder) tea.Cmd {
	remembered = append([]mailbox.Folder(nil), remembered...)
	return func() tea.Msg {
		g, err := account.OpenService(email)
		if err != nil {
			return connected{email: email, signInRequired: true, err: err}
		}
		return goOnlineWithStartup(context.Background(), email, g, remembered, background.LoadStartup)
	}
}

// The broker supplies only the first live Inbox page. Keep the newly opened
// direct provider for every later operation, without signing it in eagerly.
func goOnlineWithStartup(ctx context.Context, email string, service mailbox.Service, remembered []mailbox.Folder, fetch func(context.Context, string) (background.StartupPage, error)) connected {
	if err := ctx.Err(); err != nil {
		return connected{email: email, service: service, err: err}
	}
	seeder, canSeed := mailbox.As[mailbox.FolderSeeder](service)
	_, needsSeed := mailbox.As[mailbox.Resumer](service)
	if !needsSeed || canSeed {
		if snapshot, err := fetch(ctx, email); err == nil && ctx.Err() == nil && snapshot.Page.Notice == "" && snapshot.Inbox != "" && len(snapshot.Folders) > 0 {
			if canSeed {
				seeder.SeedFolders(snapshot.Folders)
			}
			return connected{email: email, service: service, folders: snapshot.Folders, remembered: true, startup: &snapshot}
		}
	}
	if err := ctx.Err(); err != nil {
		return connected{email: email, service: service, err: err}
	}
	return goOnline(email, service, remembered)
}

// goOnline makes the first exchange with a saved account's provider. One that
// can resume from remembered folders only signs in: listing them takes Gmail
// a third of a second, and the mail on screen is refreshed first. The folders
// are listed once that page is in.
func goOnline(email string, service mailbox.Service, remembered []mailbox.Folder) connected {
	v := connected{email: email, service: service}
	if resumer, ok := mailbox.As[mailbox.Resumer](service); ok && len(remembered) > 0 {
		v.folders, v.remembered = remembered, true
		v.err = resumer.Resume(remembered)
	} else {
		v.folders, v.err = service.Folders()
	}
	v.signInRequired = errors.Is(v.err, mailbox.ErrAuthentication)
	return v
}

func (m *Model) connectingKey(k tea.KeyPressMsg) tea.Cmd {
	switch k.String() {
	case "q", "esc", "ctrl+c":
		return m.quit()
	case "r", "R", "enter":
		if !m.busy {
			m.busy = true
			m.setStatus("Opening your inbox…", false)
			return restoreAccount(m.email, m.folders)
		}
	}
	return nil
}

func (m Model) connectingView() string {
	styles := themeStyles()
	status := m.spin.View() + "  " + m.status
	hint := "Your saved account connects automatically."
	style := styles.quiet
	if m.failure {
		status = m.status
		hint = "r retry   q quit"
		style = styles.warning
	}
	content := wordmark() + styles.quiet.Render("  /  a quieter inbox") + "\n\n" +
		styles.normal.Render(m.privateText(oneLine(m.accountAddressLabel()))) + "\n\n" +
		style.Render(m.wrap(status, min(64, m.width-12))) + "\n\n" +
		styles.quiet.Render(hint)
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, content)
}

// signInAgain reopens the setup form for an account whose saved sign-in no
// longer works, with its address filled in.
func (m *Model) signInAgain() tea.Cmd {
	if m.online {
		return nil
	}
	identity := m.currentIdentity()
	m.authPromptDismissed = false
	m.setupReturnToMail = m.hasSnapshot
	m.mode = modeSetup
	m.busy = false
	m.prepareSignInAgain(identity)
	return textinput.Blink
}

// promptExpiredSignIn opens the fullscreen sign-in recovery screen when an
// account's saved credentials or OAuth tokens expire, while allowing the user
// to Esc back to cached mail if a snapshot is available.
func (m *Model) promptExpiredSignIn(email string, err error) tea.Cmd {
	m.online = false
	reason := ""
	if err != nil {
		reason = err.Error()
	}
	if m.mode == modeCompose || m.mode == modeOnboarding || m.mode == modeSetup || m.authPromptDismissed {
		if m.hasSnapshot {
			m.setStatus("Cached mail · "+reason+" · R retry · i sign in", true)
		} else if reason != "" {
			m.setStatus(reason, true)
		}
		return nil
	}
	identity := account.IdentityFor(email)
	if strings.EqualFold(email, m.email) {
		identity = m.currentIdentity()
	}
	if identity.Provider == "" && m.setupProvider != "" {
		identity.Provider = m.setupProvider // a new account, not yet saved
	}
	m.setupReturnToMail = m.hasSnapshot
	m.authExpiredReason = reason
	m.mode = modeSetup
	m.busy = false
	m.prepareSignInAgain(identity)
	if reason != "" {
		m.setStatus(reason, true)
	}
	if m.browserOAuthSetup || m.microsoftSetup {
		return nil
	}
	return textinput.Blink
}

// freshView is a blank view that keeps what every account view shares: the
// other views, the identities, the window and the preferences.
func (m Model) freshView(demo bool) Model {
	fresh := blankModel(demo, m.dictationRuntime)
	fresh.accountViews, fresh.identities = m.accountViews, m.identities
	fresh.width, fresh.height, fresh.prefs = m.width, m.height, m.prefs
	fresh.unread = m.unread
	if m.graphics != nil {
		fresh.graphics = m.graphics
	}
	return fresh
}

func (m *Model) acceptConnection(v connected) tea.Cmd {
	// Startup results carry a service, not a new authentication identity.
	// Keep session-only OAuth metadata even when the saved registry is older.
	if v.err == nil && v.identity.Email == "" && strings.EqualFold(m.email, v.email) {
		v.identity = m.currentIdentity()
	}
	if v.err == nil && len(v.folders) > 0 {
		m.stopBrowserOAuth()
		m.setupReturnToMail = false
		m.authPromptDismissed = false
		m.authExpiredReason = ""
	}
	if v.err == nil && len(v.folders) > 0 && !strings.EqualFold(m.email, v.email) {
		// A different login gets fresh mail, draft, thread, and outbox state.
		// Pending deliveries belong to the saved account view in App.
		fresh := m.freshView(m.demo)
		fresh.generation = m.generation
		*m = fresh
	}
	if v.err == nil {
		if !m.demo {
			m.refreshIdentities(v.email)
		}
		if v.identity.Email != "" {
			// Session-only authentication may supersede the saved method.
			i := slices.IndexFunc(m.identities, func(identity account.Identity) bool {
				return strings.EqualFold(identity.Key(), v.identity.Key())
			})
			if i >= 0 {
				m.identities[i] = v.identity
			} else {
				m.identities = append(m.identities, v.identity)
			}
		}
		m.returnAccount = ""
		if m.email != v.email {
			m.history, _ = account.LoadHistory(v.email)
			m.batchSelection = nil
		}
	}
	m.restoring = false
	m.busy = false
	m.syncing = false
	if v.err != nil {
		return m.connectionFailed(v)
	}
	if len(v.folders) == 0 {
		m.setStatus("No accessible mailboxes found", true)
		return nil
	}
	oldFolder := m.folderPath()
	if !strings.EqualFold(m.email, v.email) {
		m.store = nil
		m.preloaded = nil
		m.hasSnapshot = false
		m.messages = nil
		m.letter = nil
		m.displayedKey = ""
		m.query = ""
		m.search.SetValue("")
		m.resetPages()
	}
	if v.startup != nil && v.remembered && strings.EqualFold(m.email, v.email) && len(m.folders) > 0 {
		// The daemon's remembered folders may predate this view's. Keep the
		// current selection until the post-page authoritative listing arrives.
		v.folders = m.folders
		if seeder, ok := mailbox.As[mailbox.FolderSeeder](v.service); ok {
			seeder.SeedFolders(v.folders)
		}
	}
	if !m.demo && m.store == nil {
		m.store, _ = mailbox.OpenStore(v.email)
	}
	if m.store != nil {
		m.store.SaveFolders(v.folders)
		m.store.SetBudget(m.prefs.CacheMB)
	}
	m.service = mailbox.NewCache(mailbox.WithStore(v.service, m.store))
	account.AttachOperationJournal(m.service, v.email)
	m.online = true
	m.email = v.email
	m.folders = v.folders
	m.foldersRemembered = v.remembered
	if m.mode != modeCompose && m.mode != modeOnboarding {
		m.mode = modeMail
	}
	m.selectFolder(oldFolder)
	m.inputs[setupFieldPassword].Reset()
	if len(m.inputs) > setupFieldSMTPPassword {
		m.inputs[setupFieldSMTPPassword].Reset()
	}
	m.connectionNotice = v.notice
	if v.startup != nil && m.folderPath() == v.startup.Inbox && m.effectiveQuery() == "" && m.pageIndex == 0 {
		// Route the supplied page through the normal loaded-message path, including
		// drafts, preview and prefetch followups, but never request it again.
		m.loadToken++
		m.prefetchingKey = ""
		m.pendingKey = m.pageKey()
		m.reading = false
		m.previewToken++
		m.syncing = true
		request := pageRequest{token: m.loadToken, folder: m.folderPath(), key: m.pendingKey, anchor: m.anchor()}
		page := loaded{token: m.loadToken, page: v.startup.Page, request: request}
		return tea.Batch(func() tea.Msg { return page }, m.refreshUnread())
	}
	return m.load()
}

// selectFolder keeps the mailbox at path selected in a new folder list. One
// that is no longer there gives way to the first, the Inbox, from its top.
func (m *Model) selectFolder(path string) (found bool) {
	m.folder = 0
	for i, f := range m.folders {
		if f.Path == path {
			m.folder = i
			return true
		}
	}
	m.resetPages()
	return false
}

type foldersListed struct {
	folders []mailbox.Folder
	err     error
}

// listFolders asks the provider for the folders of an account that went
// online with remembered ones. The page on screen has been asked for by then.
// It asks the provider itself: the cache above it answers a listing that
// failed with the folders it remembers, and those are the ones in doubt.
func (m *Model) listFolders() tea.Cmd {
	if !m.foldersRemembered || m.listingFolders || !m.online {
		return nil
	}
	provider := m.service
	for {
		wrapper, ok := provider.(interface{ Unwrap() mailbox.Service })
		if !ok {
			break
		}
		provider = wrapper.Unwrap()
	}
	m.listingFolders = true
	return func() tea.Msg {
		folders, err := provider.Folders()
		return foldersListed{folders: folders, err: err}
	}
}

// acceptFolders replaces remembered folders with the provider's. After a
// listing that failed they stay remembered, and the next page asks again.
// The provider's drafts were waiting for where its Drafts mailbox is.
func (m *Model) acceptFolders(v foldersListed) tea.Cmd {
	m.listingFolders = false
	if v.err != nil || len(v.folders) == 0 {
		return m.syncDraftsAfterConnecting()
	}
	m.foldersRemembered = false
	if slices.Equal(v.folders, m.folders) {
		return m.syncDraftsAfterConnecting()
	}
	if m.store != nil {
		m.store.SaveFolders(v.folders)
	}
	// Whatever pointed into the old list by position keeps its mailbox.
	shown, chosen, picked := m.folderPath(), "", ""
	if m.folderChoice < len(m.folders) {
		chosen = m.folders[m.folderChoice].Path
	}
	if items := m.menuItems(); m.menu.kind != menuNone && len(items) > 0 {
		picked = items[min(m.menu.cursor, len(items)-1)].id
	}
	m.folders = v.folders
	found := m.selectFolder(shown)
	m.folderChoice = m.folder
	for i, f := range m.folders {
		if f.Path == chosen {
			m.folderChoice = i
		}
	}
	if m.menu.kind != menuNone {
		items := m.menuItems()
		m.menu.cursor = min(m.menu.cursor, max(0, len(items)-1))
		for i, item := range items {
			if item.id == picked {
				m.menu.cursor = i
				break
			}
		}
	}
	next := m.invalidateUnread()
	if !found {
		next = m.load()
	}
	return tea.Batch(next, m.syncDraftsAfterConnecting())
}

// connectionFailed opens the fullscreen sign-in recovery prompt when saved
// credentials have expired, and otherwise keeps cached mail on screen.
func (m *Model) connectionFailed(v connected) tea.Cmd {
	m.online = false
	if v.signInRequired {
		return m.promptExpiredSignIn(v.email, v.err)
	}
	if m.hasSnapshot {
		m.setStatus("Cached mail · "+v.err.Error()+" · R retry · i sign in", true)
		return nil
	}
	if m.mode != modeConnecting {
		identity := account.IdentityFor(v.email)
		if strings.EqualFold(v.email, m.email) {
			identity = m.currentIdentity()
		}
		if identity.Provider == "" && m.setupProvider != "" {
			identity.Provider = m.setupProvider // a new account, not yet saved
		}
		m.mode = modeSetup
		m.prepareSignInAgain(identity)
	}
	m.setStatus(v.err.Error(), true)
	return nil
}

func (m *Model) saveVisiblePage() {
	m.preloaded = nil
	m.prefetchingKey = ""
	m.loadToken++
	// The old refresh is now obsolete; its response cannot clear this flag.
	// Local mutations must not leave the UI stuck in a permanent refresh.
	m.syncing = false
	if m.store != nil && m.online && m.demo {
		m.store.SavePage(m.folderPath(), m.effectiveQuery(), m.anchor().before, mailbox.Page{Messages: m.reminderCacheMessages(), Total: m.total, Validity: m.pageValidity, NextBefore: m.nextBefore})
	}
}
