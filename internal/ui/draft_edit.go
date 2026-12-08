package ui

import (
	"errors"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
)

type editDraftResult struct {
	email  string
	token  int
	record account.DraftRecord
	delete bool // resolved for deletion rather than editing
	err    error
}

func (m Model) draftsMailbox() bool {
	return m.folder >= 0 && m.folder < len(m.folders) && m.folders[m.folder].Role == mailbox.FolderDrafts
}

func (m Model) canEditDraft() bool {
	message, ok := m.selected()
	return m.mode == modeMail && ok && (message.IsDraft || m.draftsMailbox()) && len(m.batchSelection) == 0
}

func (m *Model) editSelectedDraft() tea.Cmd { return m.resolveSelectedDraft(false) }

// deleteSelectedDraft deletes a Drafts-mailbox row as a draft: locally and at
// the provider, after confirmation. Moving it to Trash like ordinary mail
// would leave Poste's own copy behind.
func (m *Model) deleteSelectedDraft() tea.Cmd { return m.resolveSelectedDraft(true) }

func (m *Model) resolveSelectedDraft(deleting bool) tea.Cmd {
	if !m.canEditDraft() || m.busy {
		return nil
	}
	message, _ := m.selected()
	if m.demo {
		record, err := m.draftStoreFor(m.email).forMessage(m.folderPath(), message, m.service)
		return m.acceptEditDraft(editDraftResult{email: m.email, token: m.loadToken, record: record, delete: deleting, err: err})
	}
	if message.Source != nil {
		// Merged inboxes normally exclude drafts, but native identity still wins.
		source := *message.Source
		cmd := m.switchAccount(source.Account)
		if !strings.EqualFold(m.email, source.Account) {
			return cmd
		}
		return tea.Batch(cmd, m.loadSelectedDraft(source.Folder, source.Message, deleting))
	}
	return m.loadSelectedDraft(m.folderPath(), message, deleting)
}

func (m *Model) loadSelectedDraft(folder string, message mailbox.Message, deleting bool) tea.Cmd {
	m.busy = true
	if deleting {
		m.setStatus("Finding draft to delete…", false)
	} else {
		m.setStatus("Opening draft for editing…", false)
	}
	email, service, token := m.email, m.service, m.loadToken
	store := m.draftStoreFor(email)
	return func() tea.Msg {
		record, err := store.forMessage(folder, message, service)
		return editDraftResult{email: email, token: token, record: record, delete: deleting, err: err}
	}
}

func (m *Model) acceptEditDraft(v editDraftResult) tea.Cmd {
	if !strings.EqualFold(v.email, m.email) || v.token != m.loadToken || m.mode != modeMail {
		return nil
	}
	m.busy = false
	if errors.Is(v.err, account.ErrDraftRowStale) {
		cmd := m.load()
		m.setStatus(v.err.Error(), true)
		m.connectionNotice = m.status
		return cmd
	}
	if v.err != nil {
		verb := "edit"
		if v.delete {
			verb = "delete"
		}
		m.setStatus("Could not "+verb+" draft: "+v.err.Error(), true)
		return nil
	}
	if v.delete {
		m.openMenu(menuDeleteDraft)
		m.menu.target = v.record.ID
		m.menu.fromMailbox = true
		return nil
	}
	m.resetThread()
	m.readerFullscreen = false
	m.draftRecords = []account.DraftRecord{v.record}
	return m.resumeDraft(v.record.ID)
}
