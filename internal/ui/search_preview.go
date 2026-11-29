package ui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/mailbox"
)

type localSearchTarget struct {
	generation uint64
	view       mailView
	token      int
}

type localSearchPreviewState struct {
	work    abandonable[localSearchTarget]
	pending bool
	visible bool
	notice  string
}

type localSearchPreviewResult struct {
	target localSearchTarget
	page   mailbox.Page
	err    error
}

func (m Model) localSearchTarget() localSearchTarget {
	return localSearchTarget{m.generation, m.mailView(), m.loadToken}
}

func (m *Model) clearSearchPreview() {
	m.searchPreview.work.stop()
	m.searchPreview = localSearchPreviewState{}
}

func (m *Model) prepareLocalSearchPreview() {
	prior := m.searchPreview.work.key
	m.searchPreview.work.stop()
	if prior.generation != m.generation || prior.view != m.mailView() || m.pageIndex != 0 {
		m.searchPreview = localSearchPreviewState{}
		return
	}
	// A refresh of still-provisional rows must not relabel them as fresh.
	m.searchPreview.pending = false
	m.searchPreview.work.key = m.localSearchTarget()
}

func (m *Model) abandonSearchPreview() {
	if m.searchPreview.work.key != m.localSearchTarget() || m.pageIndex != 0 {
		m.clearSearchPreview()
	}
}

func (m Model) localSearchPreviewVisible() bool {
	return m.searchPreview.visible && m.searchPreview.work.key == m.localSearchTarget() && m.pageIndex == 0
}

func (m Model) searchPreviewNotice() string {
	if m.searchPreview.work.key != m.localSearchTarget() {
		return ""
	}
	return m.searchPreview.notice
}

// Local results are a provisional first page, not a second provider listing.
// Existing exact-query snapshots already painted by showPendingPage take priority.
func (m *Model) requestLocalSearchPreview() tea.Cmd {
	if !m.online || m.demo || m.pageIndex != 0 || m.anchor().before != 0 || len(m.messages) != 0 || strings.TrimSpace(m.effectiveQuery()) == "" {
		return nil
	}
	searcher, ok := mailbox.As[mailbox.SearchPreviewer](m.service)
	if !ok {
		return nil
	}
	target := m.localSearchTarget()
	ctx := m.searchPreview.work.begin(target)
	m.searchPreview.pending = true
	return func() tea.Msg {
		page, err := searcher.SearchPreview(ctx, target.view.folder, target.view.query, pageSize)
		return localSearchPreviewResult{target: target, page: page, err: err}
	}
}

func (m *Model) acceptLocalSearchPreview(v localSearchPreviewResult) {
	if !m.searchPreview.pending || v.target != m.searchPreview.work.key || v.target != m.localSearchTarget() || m.pageIndex != 0 {
		return
	}
	m.searchPreview.pending = false
	m.searchPreview.work.stop()
	if v.err != nil || len(m.messages) != 0 {
		return
	}
	// No local cursor may be sent to the provider. Its first page will establish
	// authoritative boundaries and replace these cached-only rows.
	v.page.NextBefore = 0
	m.searchPreview.visible = true
	m.searchPreview.notice = v.page.Notice
	if m.searchPreview.notice == "" {
		m.searchPreview.notice = "Cached matches only"
	}
	m.searchPreview.notice += " · checking provider"
	m.applyPage(v.page)
	m.applyPendingFlagsToMessages()
	m.applyPendingMovesToMessages()
	m.displayedKey = m.pendingKey
	m.hasSnapshot = true
	m.setStatus(m.searchPreview.notice, false)

	// Painting a provisional result must not mark it read, fetch a missing body,
	// load remote images, or prefetch other messages. Explicit navigation still
	// uses the ordinary reader; the authoritative page resumes normal previewing.
	m.reading = false
	m.letter = nil
	m.previewToken++
	if item, ok := m.selected(); ok {
		if cached, ok := m.cachedLetter(item); ok {
			m.letter = &cached
			m.applyPendingFlags(m.letter)
			m.updateBody()
		}
	}
}

func (m *Model) finishSearchPreview(page mailbox.Page) {
	m.clearSearchPreview()
	m.searchPreview.work.key = m.localSearchTarget()
	m.searchPreview.notice = page.Notice
}

// A local row can retain its native identity while the provider assigns it a
// different display UID (notably Outlook and unified listings). Never restore
// by a coincidentally equal UID from another mailbox generation or account.
func (m *Model) restoreLocalSearchSelection(page mailbox.Page) {
	selected, ok := m.selected()
	m.restoreUID, m.cursor = 0, 0
	if !ok {
		return
	}
	folder := m.folderPath()
	for _, next := range page.Messages {
		aFolder, bFolder, a, b := folder, folder, selected, next
		if a.Source != nil || b.Source != nil {
			if a.Source == nil || b.Source == nil || a.Source.Account != b.Source.Account {
				continue
			}
			aFolder, bFolder = a.Source.Folder, b.Source.Folder
			a, b = a.Source.Message, b.Source.Message
		}
		if mailbox.SameNativeMessage(aFolder, a, bFolder, b) {
			m.restoreUID = next.UID
			return
		}
	}
}
