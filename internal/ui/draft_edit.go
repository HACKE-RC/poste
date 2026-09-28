package ui

import (
	"errors"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/account"
	"poste/internal/mailbox"
)

type editDraftResult struct {
	email  string
	record account.DraftRecord
	err    error
}

func (m Model) draftsMailbox() bool {
	return m.folder >= 0 && m.folder < len(m.folders) && m.folders[m.folder].Role == "drafts"
}

func (m Model) canEditDraft() bool {
	message, ok := m.selected()
	return m.mode == "mail" && ok && (message.IsDraft || m.draftsMailbox()) && len(m.batchSelection) == 0
}

func (m *Model) editSelectedDraft() tea.Cmd {
	if !m.canEditDraft() || m.busy {
		return nil
	}
	message, _ := m.selected()
	if message.Source != nil {
		// Merged inboxes normally exclude drafts, but native identity still wins.
		source := *message.Source
		cmd := m.switchAccount(source.Account)
		if !strings.EqualFold(m.email, source.Account) {
			return cmd
		}
		return tea.Batch(cmd, m.loadDraftForEdit(source.Folder, source.Message))
	}
	return m.loadDraftForEdit(m.folderPath(), message)
}

func (m *Model) loadDraftForEdit(folder string, message mailbox.Message) tea.Cmd {
	m.busy = true
	m.setStatus("Opening draft for editing…", false)
	email, service := m.email, m.service
	return func() tea.Msg {
		record, err := account.DraftForMessage(email, folder, message, service)
		return editDraftResult{email: email, record: record, err: err}
	}
}

func (m *Model) acceptEditDraft(v editDraftResult) tea.Cmd {
	if !strings.EqualFold(v.email, m.email) {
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
		m.setStatus("Could not edit draft: "+v.err.Error(), true)
		return nil
	}
	m.resetThread()
	m.readerFullscreen = false
	m.draftRecords = []account.DraftRecord{v.record}
	return m.resumeDraft(v.record.ID)
}
