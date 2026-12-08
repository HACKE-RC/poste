package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
)

const pageSize = mailbox.PageSize
const pagesToPrefetch = 2
const pageRetryBaseDelay = 500 * time.Millisecond
const pageRetryMaxDelay = 8 * time.Second

type pageAnchor struct{ before, validity uint32 }
type pageRequest struct {
	token                 int
	folder, query, key    string
	anchor                pageAnchor
	remaining, retryCount int
	background            bool
}

type loaded struct {
	token    int
	page     mailbox.Page
	err      error
	prefetch bool
	request  pageRequest
}

type pageRetry struct {
	prefetch bool
	request  pageRequest
}

func (m *Model) resetPages() {
	if m.readerFind.mailboxQuery != "" {
		m.clearReaderFind()
	}
	m.mailRange = mailRange{}
	m.batchSelection = nil
	m.pageIndex = 0
	m.anchors = []pageAnchor{{}}
	m.nextBefore = 0
	m.pageValidity = 0
	m.prefetchingKey = ""
	m.setLookaheadDirection(1)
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
		if f.Role == mailbox.FolderInbox {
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
	m.mode = modeMail
	m.busy = false
	m.service = mailbox.NewCache(mailbox.WithStore(mailbox.Offline{Provider: account.IdentityFor(m.email).Provider}, m.store))
	account.AttachOperationJournal(m.service, m.email)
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
	m.messages = m.reminderPageMessages(page.Messages)
	if len(m.messages) > pageSize {
		m.messages = m.messages[:pageSize]
	}
	if m.draftsMailbox() {
		m.messages = append([]mailbox.Message(nil), m.messages...)
		for i := range m.messages {
			m.messages[i].IsDraft = true
		}
	}
	m.total = page.Total
	m.nextBefore = page.NextBefore
	m.pageValidity = page.Validity
	m.applyOfflineOperations()
	m.cursor = min(m.cursor, max(0, len(m.messages)-1))
	m.ensureVisible()
}
func (m *Model) load() tea.Cmd {
	if !m.online && !m.demo && !m.restoring {
		m.restoring = true
		return tea.Batch(m.loadPage(true), restoreAccount(m.email, m.folders), m.refreshUnread())
	}
	return tea.Batch(m.loadPage(true), m.refreshUnread())
}
func (m *Model) loadPage(refresh bool) tea.Cmd {
	if refresh && m.email == allAccountsKey && m.pageIndex > 0 {
		m.resetPages()
	}
	targetKey := m.pageKey()
	joiningPrefetch := !refresh && targetKey != "" && targetKey == m.prefetchingKey
	if !joiningPrefetch {
		m.loadToken++
		m.prefetchingKey = ""
	}
	token := m.loadToken
	m.pendingKey = targetKey
	m.prepareLocalSearchPreview()

	fresh, prefetched := m.preloaded[m.pendingKey]
	var cached *mailbox.Page
	if prefetched && !refresh {
		cached = &fresh
	}
	changed := m.showPendingPage(cached)

	var preview tea.Cmd
	if changed {
		m.reading = false
		m.previewToken++
		if len(m.messages) > 0 {
			preview = m.preview()
		}
	}

	if cached != nil && m.online {
		m.syncing = false
		m.setStatus("Ready", false)
		return tea.Batch(preview, m.prefetchAfter(fresh, token, pagesToPrefetch))
	}
	if !m.online && !m.demo {
		f, q, a := m.folderPath(), m.effectiveQuery(), m.anchor()
		request := pageRequest{token: token, folder: f, query: q, key: m.pendingKey, anchor: a}
		m.syncing = true
		return tea.Batch(preview, fetchPage(m.listingContext(q), m.service, request, false))
	}
	if joiningPrefetch {
		m.syncing = true
		m.setStatus(fmt.Sprintf("Loading page %d…", m.pageIndex+1), false)
		return preview
	}
	m.syncing = true
	if len(m.messages) == 0 {
		m.setStatus(fmt.Sprintf("Loading page %d…", m.pageIndex+1), false)
	}
	f, q, a := m.folderPath(), m.effectiveQuery(), m.anchor()
	request := pageRequest{token: token, folder: f, query: q, key: m.pendingKey, anchor: a, background: len(m.messages) > 0}
	return tea.Batch(preview, m.requestLocalSearchPreview(), fetchPage(m.listingContext(q), m.service, request, false))
}

// listingContext is the context of the page requests for the current load. A
// search can be abandoned: once superseded its answer is worthless, and on
// Gmail it would hold the one interactive connection until it finished. A
// plain mailbox page is always completed, because it refreshes the disk cache.
func (m *Model) listingContext(query string) context.Context {
	if query == "" {
		return context.Background()
	}
	return m.searchListing.during(m.loadToken)
}

// showPendingPage preserves the selection on refresh and replaces rows only
// when navigating to a different page. A nil prefetched page falls back to disk.
func (m *Model) showPendingPage(prefetched *mailbox.Page) bool {
	m.restoreUID = 0
	if m.pendingKey == m.displayedKey {
		if item, ok := m.selected(); ok {
			m.restoreUID = item.UID
		}
		return false
	}

	m.resetThread()
	m.messages = nil
	m.total = 0
	m.letter = nil
	m.readerFind.source = ""
	m.setReaderContent("")
	m.resetImages()
	m.offset = 0
	if prefetched != nil {
		m.applyPage(*prefetched)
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
	return true
}

func (m *Model) acceptPage(v loaded) tea.Cmd {
	if v.token != 0 && v.token != m.loadToken {
		return nil
	}
	if v.prefetch && v.request.key != "" && v.request.key != m.pendingKey {
		return m.acceptPrefetch(v)
	}
	return m.acceptVisiblePage(v)
}

const maxPreloadedPages = 24

func (m *Model) rememberPreloadedPage(key string, page mailbox.Page) {
	if m.preloaded == nil {
		m.preloaded = make(map[string]mailbox.Page)
	}
	if _, exists := m.preloaded[key]; !exists && len(m.preloaded) >= maxPreloadedPages {
		for k := range m.preloaded {
			if k != m.displayedKey && k != m.pendingKey {
				delete(m.preloaded, k)
				break
			}
		}
	}
	m.preloaded[key] = page
}

func (m *Model) acceptPrefetch(v loaded) tea.Cmd {
	request := v.request
	if request.token != m.loadToken || request.folder != m.folderPath() || request.query != m.effectiveQuery() {
		return nil
	}
	if v.err != nil {
		if errors.Is(v.err, mailbox.ErrMailboxChanged) {
			m.preloaded = nil
			m.resetPages()
			return m.load()
		}
		return m.retryPage(request, true)
	}
	page := firstPage(v.page)
	m.rememberPreloadedPage(request.key, page)
	if m.prefetchingKey == request.key {
		m.prefetchingKey = ""
	}
	return tea.Batch(m.prefetchAfter(page, request.token, request.remaining-1), m.prefetchMessages())
}
func (m *Model) acceptVisiblePage(v loaded) tea.Cmd {
	if v.prefetch && m.prefetchingKey == v.request.key {
		m.prefetchingKey = ""
	}
	m.syncing = false
	if v.err != nil {
		if !m.demo && errors.Is(v.err, mailbox.ErrAuthentication) {
			return m.promptExpiredSignIn(m.email, v.err)
		}
		if errors.Is(v.err, mailbox.ErrMailboxChanged) && m.pageIndex > 0 {
			m.preloaded = nil
			m.resetPages()
			return m.load()
		}
		if m.online && v.token != 0 && v.request.key != "" {
			return m.retryPage(v.request, v.prefetch)
		}
		m.setStatus("Refresh failed · "+v.err.Error()+" · R retry", true)
		return nil
	}
	if m.localSearchPreviewVisible() {
		m.restoreLocalSearchSelection(v.page)
	} else if m.pendingKey == m.displayedKey {
		if item, ok := m.selected(); ok {
			m.restoreUID = item.UID
		}
	}
	m.finishSearchPreview(v.page)
	page := firstPage(v.page)
	key := m.pendingKey
	if v.request.key != "" {
		key = v.request.key
	}
	m.rememberPreloadedPage(key, page)
	m.applyPage(page)
	m.applyPendingFlagsToMessages()
	m.applyPendingMovesToMessages()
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
	m.refreshedAt = time.Now()
	m.setStatus("", false)
	if notice := strings.TrimSpace(v.page.Notice); notice != "" {
		if m.email == allAccountsKey {
			m.setStatus("Some accounts could not refresh · "+notice, true)
		} else {
			m.setStatus(notice, notice != "local queued changes")
		}
	}
	if m.connectionNotice != "" {
		m.setStatus(m.connectionNotice, false)
		m.connectionNotice = ""
	}
	if m.store != nil {
		if err := m.store.Warning(); err != nil {
			m.setStatus("Connected · local cache could not be saved: "+err.Error(), true)
		}
	}
	var content tea.Cmd
	if item, ok := m.selected(); ok && m.letter != nil && m.letter.UID == item.UID && m.letter.Validity == item.Validity {
		m.letter.Message = item
		if (!m.letter.HTMLKnown || item.IsDraft || m.draftsMailbox()) && !m.thread.open && !m.attachments.open {
			m.previewToken++
			content = readLetter(m.previewContext(item), m.service, m.folderPath(), item, m.previewToken)
		}
	} else {
		content = m.preview()
	}
	var prefetch tea.Cmd
	if v.token != 0 {
		prefetch = m.prefetchAfter(page, v.token, pagesToPrefetch)
	}
	return tea.Batch(content, prefetch)
}

func firstPage(page mailbox.Page) mailbox.Page {
	return mailbox.SplitPages(page)[0]
}

// prefetchAfter walks already-warm pages first, then fetches the first missing
// page. A successful result calls this again, so only one speculative Gmail
// request runs at a time and the next two pages fill progressively.
func (m *Model) prefetchAfter(page mailbox.Page, token, remaining int) tea.Cmd {
	if !m.online || token != m.loadToken || remaining <= 0 {
		return nil
	}
	folder, query := m.folderPath(), m.effectiveQuery()
	anchor := pageAnchor{before: page.NextBefore, validity: page.Validity}
	for remaining > 0 && anchor.before != 0 {
		key := pageKey(folder, query, anchor)
		if cached, ok := m.preloaded[key]; ok && (anchor.validity == 0 || cached.Validity == anchor.validity) {
			page = cached
			anchor = pageAnchor{before: page.NextBefore, validity: page.Validity}
			remaining--
			continue
		}
		request := pageRequest{token: token, folder: folder, query: query, key: key, anchor: anchor, remaining: remaining}
		m.prefetchingKey = key
		return fetchPage(m.listingContext(query), m.service, request, true)
	}
	m.prefetchingKey = ""
	return nil
}

func fetchPage(ctx context.Context, service mailbox.Service, request pageRequest, prefetch bool) tea.Cmd {
	return func() tea.Msg {
		var page mailbox.Page
		var err error
		if prefetch || request.background {
			page, err = mailbox.ListPageBackground(ctx, service, request.folder, request.query, request.anchor.before, request.anchor.validity, pageSize)
		} else {
			page, err = service.ListPage(ctx, request.folder, request.query, request.anchor.before, request.anchor.validity, pageSize)
		}
		return loaded{token: request.token, page: page, err: err, prefetch: prefetch, request: request}
	}
}

func (m *Model) retryPage(request pageRequest, prefetch bool) tea.Cmd {
	delay := pageRetryDelay(request.retryCount)
	request.retryCount++
	if !prefetch || request.key == m.pendingKey {
		m.syncing = true
		m.setStatus(fmt.Sprintf("Page load failed · retrying in %s…", delay), true)
	}
	return tea.Tick(delay, func(time.Time) tea.Msg { return pageRetry{prefetch: prefetch, request: request} })
}

func (m *Model) resumePage(v pageRetry) tea.Cmd {
	request := v.request
	if !m.online || request.token != m.loadToken || request.folder != m.folderPath() || request.query != m.effectiveQuery() {
		return nil
	}
	if v.prefetch {
		if request.key != m.prefetchingKey && request.key != m.pendingKey {
			return nil
		}
	} else if request.key != m.pendingKey {
		return nil
	}
	return fetchPage(m.listingContext(request.query), m.service, request, v.prefetch)
}

func pageRetryDelay(retryCount int) time.Duration {
	delay := pageRetryBaseDelay
	for i := 0; i < retryCount && delay < pageRetryMaxDelay; i++ {
		delay *= 2
	}
	if delay > pageRetryMaxDelay {
		return pageRetryMaxDelay
	}
	return delay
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
	m.setLookaheadDirection(delta)
	m.cursor = 0
	m.offset = 0
	m.nextBefore = 0
	return m.loadPage(false)
}
