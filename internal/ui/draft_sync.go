package ui

import (
	"errors"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/account"
	"poste/internal/mailbox"
)

type draftSyncResult struct {
	email, id string
	refresh   bool
	err       error
}

// Call only after local autosave has succeeded. This runs network I/O as a Tea
// command, never in Update; per-record flock coalesces TUI and worker activity.
func (m Model) syncDraftCmd(id string) tea.Cmd {
	if m.demo || !m.online || m.email == allAccountsKey || !m.prefs.SyncDrafts || m.service == nil || id == "" {
		return nil
	}
	s, email := m.service, m.email
	return func() tea.Msg { return draftSyncResult{email: email, id: id, err: account.SyncDraft(s, email, id)} }
}

func (m Model) refreshDraftsCmd() tea.Cmd {
	if m.demo || !m.online || m.email == allAccountsKey || !m.prefs.SyncDrafts || m.service == nil {
		return nil
	}
	s, email := m.service, m.email
	return func() tea.Msg { return draftSyncResult{email: email, refresh: true, err: account.SyncDrafts(s, email)} }
}

func (m *Model) finishDraftSync(v draftSyncResult) {
	if !strings.EqualFold(v.email, m.email) {
		return
	}
	if m.menu.kind == "drafts" || m.menu.kind == "outbox" {
		if records, err := m.savedDrafts(); err == nil {
			m.draftRecords = records
			m.openMenu(m.menu.kind)
		}
	}
	if v.err != nil && !errors.Is(v.err, account.ErrDraftBusy) && !errors.Is(v.err, mailbox.ErrDraftUnsupported) {
		m.setStatus("Draft kept locally · "+v.err.Error(), true)
	} else if v.err == nil && m.mode == "compose" && v.id == m.draftID {
		if r, err := account.LoadDraftRecord(m.email, v.id); err == nil {
			m.setStatus("Draft saved · "+account.DraftSyncNotice(r), r.SyncState == "conflict")
		}
	}
}

// Conflicted drafts can always be kept as separate drafts; no command silently
// chooses the local version over a remotely edited message.
func (m *Model) keepDraftCopy(id string) tea.Cmd {
	if m.demo {
		return nil
	}
	if err := account.KeepDraftAsCopy(m.email, id); err != nil {
		m.setStatus(err.Error(), true)
		return nil
	}
	m.setStatus("Local version kept as a separate draft", false)
	return m.syncDraftCmd(id)
}
