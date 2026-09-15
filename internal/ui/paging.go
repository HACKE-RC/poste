package ui

import (
	"errors"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/account"
	"poste/internal/mailbox"
)

const pageSize = mailbox.PageSize
const pagesPerLoad = 3

type pageAnchor struct{ before, validity uint32 }

func (m *Model) resetPages() {
	m.mailRange = mailRange{}
	m.batchSelection = nil
	m.pageIndex = 0
	m.anchors = []pageAnchor{{}}
	m.nextBefore = 0
	m.pageValidity = 0
	m.cursor = 0
	m.offset = 0
}
func (m Model) anchor() pageAnchor {
	if m.pageIndex < len(m.anchors) {
		return m.anchors[m.pageIndex]
	}
	return pageAnchor{}
}
func (m Model) pageKey() string {
	a := m.anchor()
	return pageKey(m.folderPath(), m.effectiveQuery(), a)
}
func pageKey(folder, query string, a pageAnchor) string {
	key := folder + "\x00" + query
	if a.before != 0 {
		key += fmt.Sprintf("\x00%d:%d", a.before, a.validity)
	}
	return key
}
func (m *Model) hydrate() bool {
	if m.store == nil {
		return false
	}
	folders, err := m.store.Folders()
	if err != nil {
		return false
	}
	index := -1
	for i, f := range folders {
		if f.Role == "inbox" {
			index = i
			break
		}
	}
	if index < 0 {
		return false
	}
	page, at, err := m.store.Page(folders[index].Path, "", 0)
	if err != nil {
		return false
	}
	m.folders = folders
	m.folder = index
	m.mode = "mail"
	m.busy = false
	m.service = mailbox.NewCache(mailbox.WithStore(mailbox.Offline{}, m.store))
	m.hasSnapshot = true
	m.applyPage(page)
	m.displayedKey = m.pageKey()
	m.pendingKey = m.displayedKey
	if item, ok := m.selected(); ok {
		if l, e := m.store.Letter(m.folderPath(), item); e == nil {
			m.letter = &l
			m.updateBody()
		}
	}
	m.setStatus("Cached mail · "+at.Local().Format("Jan 2, 15:04")+" · connecting…", false)
	return true
}
func (m *Model) applyPage(page mailbox.Page) {
	m.mailRange = mailRange{}
	m.messages = page.Messages
	if len(m.messages) > pageSize {
		m.messages = m.messages[:pageSize]
	}
	m.total = page.Total
	m.nextBefore = page.NextBefore
	m.pageValidity = page.Validity
	m.cursor = min(m.cursor, max(0, len(m.messages)-1))
	m.ensureVisible()
}
func (m *Model) load() tea.Cmd {
	return m.loadPage(true)
}
func (m *Model) loadPage(refresh bool) tea.Cmd {
	m.loadToken++
	token := m.loadToken
	m.pendingKey = m.pageKey()
	fresh, prefetched := m.preloaded[m.pendingKey]
	m.restoreUID = 0
	same := m.pendingKey == m.displayedKey
	if same {
		if item, ok := m.selected(); ok {
			m.restoreUID = item.UID
		}
	} else {
		m.resetThread()
		m.messages = nil
		m.total = 0
		m.letter = nil
		m.imageToken++
		m.imageContent = ""
		m.imageProtocol = ClearImages()
		m.offset = 0
		if prefetched && !refresh {
			m.applyPage(fresh)
			m.displayedKey = m.pendingKey
		} else if m.store != nil {
			a := m.anchor()
			p, at, err := m.store.Page(m.folderPath(), m.effectiveQuery(), a.before)
			if err == nil && (a.before == 0 || p.Validity == a.validity) {
				m.applyPage(p)
				m.displayedKey = m.pendingKey
				m.setStatus("Cached page · "+at.Local().Format("Jan 2, 15:04"), false)
			}
		}
	}
	m.reading = false
	m.previewToken++
	var preview tea.Cmd
	if !same && len(m.messages) > 0 {
		preview = m.preview()
	}
	if prefetched && !refresh && m.online {
		m.syncing = false
		m.setStatus("Ready", false)
		return preview
	}
	if !m.online {
		if m.demo {
			m.online = true
		} else if m.restoring {
			return preview
		} else {
			m.restoring = true
			m.syncing = true
			m.setStatus("Reconnecting…", false)
			return tea.Batch(preview, restoreAccount(m.email))
		}
	}
	m.syncing = true
	m.setStatus(fmt.Sprintf("Refreshing page %d…", m.pageIndex+1), false)
	s, f, q, a := m.service, m.folderPath(), m.effectiveQuery(), m.anchor()
	fetch := func() tea.Msg {
		p, e := s.ListPage(f, q, a.before, a.validity, pageSize*pagesPerLoad)
		return loaded{page: p, err: e, token: token}
	}
	return tea.Batch(preview, fetch)
}
func (m *Model) acceptPage(v loaded) tea.Cmd {
	if v.token != 0 && v.token != m.loadToken {
		return nil
	}
	m.syncing = false
	if v.err != nil {
		if errors.Is(v.err, mailbox.ErrMailboxChanged) && m.pageIndex > 0 {
			m.resetPages()
			return m.load()
		}
		m.setStatus("Refresh failed · "+v.err.Error()+" · R retry", true)
		return nil
	}
	if m.pendingKey == m.displayedKey {
		if item, ok := m.selected(); ok {
			m.restoreUID = item.UID
		}
	}
	pages := mailbox.SplitPages(v.page)
	m.preloaded = make(map[string]mailbox.Page, len(pages))
	a := m.anchor()
	for _, p := range pages {
		m.preloaded[pageKey(m.folderPath(), m.effectiveQuery(), a)] = p
		a = pageAnchor{p.NextBefore, p.Validity}
	}
	m.applyPage(pages[0])
	m.hasSnapshot = true
	if m.pendingKey != "" {
		m.displayedKey = m.pendingKey
	}
	for i, item := range m.messages {
		if item.UID == m.restoreUID {
			m.cursor = i
			break
		}
	}
	// The current page is authoritative. Older boundaries are derived again after
	// refresh, so incoming mail cannot create duplicate pages in the navigation.
	if len(m.anchors) > m.pageIndex+1 {
		m.anchors = m.anchors[:m.pageIndex+1]
	}
	m.ensureVisible()
	if !m.demo {
		_ = account.SaveContacts(m.email, m.recipientCandidates())
	}
	m.setStatus("Refreshed "+time.Now().Format("15:04"), false)
	if m.connectionNotice != "" {
		m.setStatus(m.connectionNotice, false)
		m.connectionNotice = ""
	}
	if m.store != nil {
		if err := m.store.Warning(); err != nil {
			m.setStatus("Connected · local cache could not be saved: "+err.Error(), true)
		}
	}
	if item, ok := m.selected(); ok && m.letter != nil && m.letter.UID == item.UID && m.letter.Validity == item.Validity {
		m.letter.Message = item
		if !m.letter.HTMLKnown && !m.thread.open && !m.attachments.open {
			m.previewToken++
			s, folder, token := m.service, m.folderPath(), m.previewToken
			return func() tea.Msg { l, e := s.Read(folder, item); return readResult{token: token, letter: l, err: e} }
		}
		return nil
	}
	return m.preview()
}
func (m *Model) turnPage(delta int) tea.Cmd {
	m.mailRange = mailRange{}
	m.batchSelection = nil
	if m.busy {
		return nil
	}
	if delta > 0 {
		if m.nextBefore == 0 {
			m.setStatus("You’re on the last page", false)
			return nil
		}
		a := pageAnchor{m.nextBefore, m.pageValidity}
		m.anchors = append(m.anchors[:m.pageIndex+1], a)
		m.pageIndex++
	} else {
		if m.pageIndex == 0 {
			return nil
		}
		m.pageIndex--
	}
	m.cursor = 0
	m.offset = 0
	m.nextBefore = 0
	return m.loadPage(false)
}
func (m Model) syncBar() string {
	const width = 14
	position := m.syncFrame % (width - 3)
	return themeStyles().accent.Render("[" + strings.Repeat("─", position) + "━━━" + strings.Repeat("─", width-position-3) + "]")
}
