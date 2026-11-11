package ui

import (
	"errors"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"poste/internal/account"
	"poste/internal/mailbox"
	"strings"
)

func restoreAccount(email string) tea.Cmd {
	return func() tea.Msg {
		g, err := account.OpenService(email)
		if err != nil {
			return connected{email: email, signInRequired: true, err: err}
		}
		folders, err := g.Folders()
		return connected{email: email, service: g, folders: folders, err: err, signInRequired: errors.Is(err, mailbox.ErrAuthentication)}
	}
}
func (m Model) connectingKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "q", "esc", "ctrl+c":
		return m, tea.Quit
	case "r", "R", "enter":
		if !m.busy {
			m.busy = true
			m.setStatus("Opening your inbox…", false)
			return m, restoreAccount(m.email)
		}
	}
	return m, nil
}
func (m Model) connectingView() string {
	status := m.spin.View() + "  " + m.status
	hint := "Your saved account connects automatically."
	style := themeStyles().quiet
	if m.failure {
		status = m.status
		hint = "r retry   q quit"
		style = themeStyles().warning
	}
	content := themeStyles().accent.Bold(true).Render("poste") + themeStyles().quiet.Render("  /  a quieter inbox") + "\n\n" + themeStyles().normal.Render(m.privateText(oneLine(m.accountAddressLabel()))) + "\n\n" + style.Render(m.wrap(status, min(64, m.width-12))) + "\n\n" + themeStyles().quiet.Render(hint)
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, content)
}

func (m *Model) acceptConnection(v connected) tea.Cmd {
	if v.err == nil && len(v.folders) > 0 && !strings.EqualFold(m.email, v.email) {
		// A different login gets fresh mail, draft, thread, and outbox state.
		// Pending deliveries belong to the saved account view in App.
		fresh := blankModelWithRuntime(m.demo, m.dictationRuntime)
		fresh.accountViews, fresh.identities = m.accountViews, m.identities
		fresh.width, fresh.height, fresh.prefs = m.width, m.height, m.prefs
		fresh.unread = m.unread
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
		m.online = false
		if m.hasSnapshot {
			m.setStatus("Cached mail · "+v.err.Error()+" · R retry · i sign in", true)
			return nil
		}
		if m.mode != modeConnecting || v.signInRequired {
			m.mode = modeSetup
			m.microsoftSetup = m.microsoftSetup || account.IdentityFor(v.email).Provider == account.MicrosoftProvider
			m.inputs[0].SetValue(account.IdentityFor(v.email).Email)
			m.inputs[0].Blur()
			m.field = 1
			m.inputs[1].Focus()
		}
		m.setStatus(v.err.Error(), true)
		return nil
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
	}
	if m.store != nil {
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
