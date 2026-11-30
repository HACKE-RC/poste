package ui

import (
	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
	"sort"
	"strings"
	"time"
)

const allAccountsKey = "all-accounts"

func (m *Model) openAllAccounts() tea.Cmd {
	m.stopBrowserOAuth()
	m.rememberView()
	if saved := m.accountViews[allAccountsKey]; saved != nil && sameAccountKeys(saved.identities, m.identities) {
		return m.restoreAllAccounts(saved)
	}
	views, identities, width, height, prefs, graphics := m.accountViews, m.identities, m.width, m.height, m.prefs, m.graphics
	unread := m.unreadRegistry()
	sources, snapshots := m.unifiedAccountSources()
	service := mailbox.NewUnified(sources)
	fresh := blankModel(m.demo, m.dictationRuntime)
	fresh.email = allAccountsKey
	fresh.mode = modeMail
	fresh.online = true
	fresh.service = service
	fresh.folders, _ = service.Folders()
	fresh.accountViews = views
	fresh.identities = identities
	fresh.width = width
	fresh.height = height
	fresh.prefs = prefs
	fresh.unread = unread
	if graphics != nil {
		fresh.graphics = graphics
	}
	fresh.seedUnifiedInbox(service, snapshots)
	fresh.displayedKey = fresh.pageKey()
	fresh.pendingKey = fresh.displayedKey
	if !fresh.demo {
		fresh.history, _ = account.LoadHistory(allAccountsKey)
	}
	*m = fresh
	return tea.Batch(m.preview(), m.load(), m.spin.Tick, m.refreshTimer())
}

func (m *Model) restoreAllAccounts(saved *Model) tea.Cmd {
	views, identities, width, height, prefs, graphics := m.accountViews, m.identities, m.width, m.height, m.prefs, m.graphics
	unread := m.unreadRegistry()
	privacyChanged := saved.prefs.HideEmailAddresses != prefs.HideEmailAddresses
	*m = *saved
	m.accountViews = views
	m.identities = identities
	m.width = width
	m.height = height
	m.prefs = prefs
	m.unread = unread
	if graphics != nil {
		m.graphics = graphics
	}
	m.generation = generation.Add(1)
	m.notificationOpening = false
	m.menu = overlay{}
	m.busy = false
	m.reading = false
	m.thread.loading, m.thread.reading = false, false
	m.html.loading, m.attachments.reading = false, false
	m.previewToken++
	m.imageContent = ""
	m.imageProtocol = ClearImages()
	var previewCmd tea.Cmd
	if privacyChanged || prefs.HideEmailAddresses {
		previewCmd = m.resetPrivacyPreviews()
	}
	m.refreshTheme()
	return tea.Batch(m.load(), previewCmd, m.spin.Tick, m.refreshTimer())
}

type unifiedInboxSnapshot struct {
	key, folder string
	page        mailbox.Page
}

func (m *Model) unifiedAccountSources() ([]*mailbox.UnifiedSource, []unifiedInboxSnapshot) {
	var sources []*mailbox.UnifiedSource
	var snapshots []unifiedInboxSnapshot
	for _, identity := range m.identities {
		key := identity.Key()
		view := m.accountViews[strings.ToLower(key)]
		if view == nil {
			fresh := newModel(m.demo, key, m.dictationRuntime)
			view = &fresh
			m.accountViews[strings.ToLower(key)] = view
		}
		src := &mailbox.UnifiedSource{
			Key: key, Store: view.store,
			PendingChanges: func(since time.Time) ([]mailbox.Mutation, error) {
				return account.OperationChanges(key, since)
			},
		}
		if view.online {
			src.Service = view.service
		}
		store := view.store
		src.Open = func() (mailbox.Service, error) {
			s, e := account.OpenService(key)
			if e != nil {
				if store == nil {
					return nil, e
				}
				if _, err := store.Folders(); err != nil {
					return nil, e
				}
				s = mailbox.Offline{Provider: identity.Provider}
			}
			wrapped := mailbox.NewCache(mailbox.WithStore(s, store))
			account.AttachOperationJournal(wrapped, key)
			return wrapped, nil
		}
		sources = append(sources, src)
		for _, f := range view.folders {
			if f.Role != mailbox.FolderInbox {
				continue
			}
			if view.folderPath() == f.Path && view.query == "" && view.pageIndex == 0 && !view.unreadFilter {
				snapshots = append(snapshots, unifiedInboxSnapshot{key, f.Path, mailbox.Page{Messages: view.messages, Total: view.total}})
			} else if store != nil {
				if p, _, e := store.Page(f.Path, "", 0); e == nil {
					snapshots = append(snapshots, unifiedInboxSnapshot{key, f.Path, p})
				}
			}
			break
		}
	}
	return sources, snapshots
}

func (m *Model) seedUnifiedInbox(service *mailbox.Unified, snapshots []unifiedInboxSnapshot) {
	for _, snapshot := range snapshots {
		m.total += snapshot.page.Total
		for _, msg := range snapshot.page.Messages {
			m.messages = append(m.messages, service.Wrap(snapshot.key, snapshot.folder, msg))
		}
	}
	sort.SliceStable(m.messages, func(i, j int) bool { return m.messages[i].Date.After(m.messages[j].Date) })
	if len(m.messages) > pageSize {
		m.messages = m.messages[:pageSize]
	}
}

// Composing moves to a real sending identity before drafts or outbox entries
// are created. Replies inherit the selected message's owning account.
func (m *Model) leaveUnifiedForCompose(reply bool) tea.Cmd {
	if m.email != allAccountsKey {
		return nil
	}
	var selected *mailbox.Letter
	if l := m.visibleLetter(); l != nil {
		copy := *l
		selected = &copy
	} else if item, ok := m.selected(); ok {
		selected = &mailbox.Letter{Message: item}
	}
	target := ""
	if reply && selected != nil && selected.Source != nil {
		target = selected.Source.Account
	}
	if target == "" {
		if !m.demo {
			r, _ := account.Accounts()
			target = r.Default
			if target == "" {
				target = r.Active
			}
		}
		if target == "" && len(m.identities) > 0 {
			target = m.identities[0].Key()
		}
	}
	if target == "" {
		m.setStatus("Add a sending account first", true)
		return nil
	}
	cmd := m.switchAccount(target)
	if reply && selected != nil && selected.Source != nil {
		source := selected.Source
		selected.Message = source.Message
		for i, f := range m.folders {
			if f.Path == source.Folder {
				m.folder = i
				break
			}
		}
		found := false
		for i, msg := range m.messages {
			if msg.UID == selected.UID && msg.Validity == selected.Validity {
				m.cursor = i
				found = true
				break
			}
		}
		if !found {
			m.resetPages()
			m.messages = []mailbox.Message{selected.Message}
			m.total = 1
		}
		m.letter = selected
		m.reading = false
		m.updateBody()
	}
	return cmd
}

func sameAccountKeys(a, b []account.Identity) bool {
	if len(a) != len(b) {
		return false
	}
	keys := make(map[string]bool, len(a))
	for _, identity := range a {
		keys[identity.Key()] = true
	}
	for _, identity := range b {
		if !keys[identity.Key()] {
			return false
		}
	}
	return true
}
