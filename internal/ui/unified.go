package ui

import (
	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/account"
	"poste/internal/mailbox"
	"sort"
	"strings"
)

const allAccountsKey = "all-accounts"

func (m *Model) openAllAccounts() tea.Cmd {
	m.rememberView()
	views, identities, width, height, prefs := m.accountViews, m.identities, m.width, m.height, m.prefs
	unread := m.unreadRegistry()
	if saved := views[allAccountsKey]; saved != nil && sameAccountKeys(saved.identities, identities) {
		privacyChanged := saved.prefs.HideEmailAddresses != prefs.HideEmailAddresses
		*m = *saved
		m.accountViews = views
		m.identities = identities
		m.width = width
		m.height = height
		m.prefs = prefs
		m.unread = unread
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
	var sources []*mailbox.UnifiedSource
	type cached struct {
		key, folder string
		page        mailbox.Page
	}
	var snapshots []cached
	for _, identity := range identities {
		key := identity.Key()
		view := views[strings.ToLower(key)]
		if view == nil {
			fresh := newModelWithRuntime(m.demo, key, m.dictationRuntime)
			view = &fresh
			views[strings.ToLower(key)] = view
		}
		src := &mailbox.UnifiedSource{Key: key, Store: view.store}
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
			if f.Role != "inbox" {
				continue
			}
			if view.folderPath() == f.Path && view.query == "" && view.pageIndex == 0 && !view.unreadFilter {
				snapshots = append(snapshots, cached{key, f.Path, mailbox.Page{Messages: view.messages, Total: view.total}})
			} else if store != nil {
				if p, _, e := store.Page(f.Path, "", 0); e == nil {
					snapshots = append(snapshots, cached{key, f.Path, p})
				}
			}
			break
		}
	}
	service := mailbox.NewUnified(sources)
	fresh := blankModelWithRuntime(m.demo, m.dictationRuntime)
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
	for _, snapshot := range snapshots {
		fresh.total += snapshot.page.Total
		for _, msg := range snapshot.page.Messages {
			fresh.messages = append(fresh.messages, service.Wrap(snapshot.key, snapshot.folder, msg))
		}
	}
	sort.SliceStable(fresh.messages, func(i, j int) bool { return fresh.messages[i].Date.After(fresh.messages[j].Date) })
	if len(fresh.messages) > pageSize {
		fresh.messages = fresh.messages[:pageSize]
	}
	fresh.displayedKey = fresh.pageKey()
	fresh.pendingKey = fresh.displayedKey
	if !fresh.demo {
		fresh.history, _ = account.LoadHistory(allAccountsKey)
	}
	*m = fresh
	return tea.Batch(m.preview(), m.load(), m.spin.Tick, m.refreshTimer())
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
