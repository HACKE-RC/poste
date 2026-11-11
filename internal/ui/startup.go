package ui

import (
	"errors"
	"strings"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"poste/internal/account"
	"poste/internal/mailbox"
)

type connected struct {
	identity       account.Identity
	signInRequired bool
	service        mailbox.Service
	email          string
	folders        []mailbox.Folder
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
	password.Placeholder = "16-letter Google app password"
	password.EchoMode = textinput.EchoPassword
	password.EchoCharacter = '•'
	password.CharLimit = 64

	to, subject, cc, bcc := textinput.New(), textinput.New(), textinput.New(), textinput.New()
	to.Placeholder = "name@example.com"
	to.CharLimit = 1000
	subject.Placeholder = "Subject"
	subject.CharLimit = 500
	cc.Placeholder = "Cc (optional)"
	bcc.Placeholder = "Bcc (optional)"
	body := textarea.New()
	body.Placeholder = "Write something worth sending."
	body.CharLimit = 100000
	body.ShowLineNumbers = false

	m := Model{
		generation:       generation.Add(1),
		demo:             demo,
		width:            120,
		height:           36,
		mode:             modeSetup,
		spin:             spin,
		search:           search,
		readerFind:       readerFind{input: readerSearch, current: -1},
		inputs:           []textinput.Model{address, password},
		remember:         true,
		compose:          []textinput.Model{to, subject, cc, bcc},
		body:             body,
		viewport:         viewport.New(60, 20),
		focus:            paneList,
		anchors:          []pageAnchor{{}},
		dictationRuntime: runtime,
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
		return tea.Batch(m.spin.Tick, restoreAccount(m.email))
	}
	return tea.Batch(textinput.Blink, m.spin.Tick)
}

func restoreAccount(email string) tea.Cmd {
	return func() tea.Msg {
		g, err := account.OpenService(email)
		if err != nil {
			return connected{email: email, signInRequired: true, err: err}
		}
		// The refresh that follows the sign-in gets its own connection, which
		// opens beside this one instead of after it.
		mailbox.Warm(g)
		folders, err := g.Folders()
		return connected{email: email, service: g, folders: folders, err: err, signInRequired: errors.Is(err, mailbox.ErrAuthentication)}
	}
}

func (m *Model) connectingKey(k tea.KeyMsg) tea.Cmd {
	switch k.String() {
	case "q", "esc", "ctrl+c":
		return tea.Quit
	case "r", "R", "enter":
		if !m.busy {
			m.busy = true
			m.setStatus("Opening your inbox…", false)
			return restoreAccount(m.email)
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
	content := styles.accent.Bold(true).Render("poste") + styles.quiet.Render("  /  a quieter inbox") + "\n\n" +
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
	m.microsoftSetup = account.IdentityFor(m.email).Provider == account.MicrosoftProvider
	m.mode = modeSetup
	m.busy = false
	m.inputs[0].SetValue(m.mailAddress())
	m.field = 1
	m.inputs[0].Blur()
	m.inputs[1].Focus()
	return textinput.Blink
}

// freshView is a blank view that keeps what every account view shares: the
// other views, the identities, the window and the preferences.
func (m Model) freshView(demo bool) Model {
	fresh := blankModel(demo, m.dictationRuntime)
	fresh.accountViews, fresh.identities = m.accountViews, m.identities
	fresh.width, fresh.height, fresh.prefs = m.width, m.height, m.prefs
	fresh.unread = m.unread
	return fresh
}

func (m *Model) acceptConnection(v connected) tea.Cmd {
	if v.err == nil && len(v.folders) > 0 && !strings.EqualFold(m.email, v.email) {
		// A different login gets fresh mail, draft, thread, and outbox state.
		// Pending deliveries belong to the saved account view in App.
		fresh := m.freshView(m.demo)
		fresh.generation = m.generation
		*m = fresh
	}
	if v.err == nil {
		if v.identity.Provider != "" {
			m.identities = append(m.identities, v.identity)
		}
		if !m.demo {
			m.refreshIdentities(v.email)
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
	if m.mode != modeCompose {
		m.mode = modeMail
	}
	m.folder = 0
	found := false
	for i, f := range m.folders {
		if f.Path == oldFolder {
			m.folder = i
			found = true
			break
		}
	}
	if !found {
		m.resetPages()
	}
	m.inputs[1].Reset()
	m.connectionNotice = v.notice
	return m.load()
}

// connectionFailed keeps cached mail on screen when there is some; without
// it, the account goes back to the sign-in form.
func (m *Model) connectionFailed(v connected) tea.Cmd {
	m.online = false
	if m.hasSnapshot {
		m.setStatus("Cached mail · "+v.err.Error()+" · R retry · i sign in", true)
		return nil
	}
	if m.mode != modeConnecting || v.signInRequired {
		identity := account.IdentityFor(v.email)
		m.mode = modeSetup
		m.microsoftSetup = m.microsoftSetup || identity.Provider == account.MicrosoftProvider
		m.inputs[0].SetValue(identity.Email)
		m.inputs[0].Blur()
		m.field = 1
		m.inputs[1].Focus()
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
