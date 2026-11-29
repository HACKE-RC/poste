package ui

import (
	"errors"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
)

type draftSyncResult struct {
	email, id string
	refresh   bool
	err       error
}

type draftSyncDue struct{ email, id string }

// Call only after local autosave has succeeded. This runs network I/O as a Tea
// command, never in Update; per-record flock coalesces TUI and worker activity.
func (m Model) syncDraftCmd(id string) tea.Cmd {
	if m.demo {
		return m.demoDraftSynced(id)
	}
	if !m.online || m.email == allAccountsKey || !m.prefs.SyncDrafts || m.service == nil || id == "" {
		return nil
	}
	s, email := m.service, m.email
	return func() tea.Msg { return draftSyncResult{email: email, id: id, err: account.SyncDraft(s, email, id)} }
}

// demoDraftSynced reports the demo's in-memory synchronization as complete,
// so an open sample Drafts mailbox refreshes like a real one.
func (m Model) demoDraftSynced(id string) tea.Cmd {
	email := m.email
	return func() tea.Msg { return draftSyncResult{email: email, id: id} }
}

func (m Model) refreshDraftsCmd() tea.Cmd {
	if m.demo || !m.online || m.email == allAccountsKey || !m.prefs.SyncDrafts || m.service == nil {
		return nil
	}
	s, email := m.service, m.email
	return func() tea.Msg { return draftSyncResult{email: email, refresh: true, err: account.SyncDrafts(s, email)} }
}

// syncDraftsAfterConnecting fetches the provider's drafts once a page has come
// in since the account went online. On Gmail they travel on the session the
// page uses, four commands at a third of a second each, which the page on
// screen would sit behind whenever they got to that session first. They also
// wait for remembered folders to be listed, which says where the Drafts
// mailbox is now.
func (m *Model) syncDraftsAfterConnecting() tea.Cmd {
	if !m.draftsUnsynced || m.listingFolders || !m.online {
		return nil
	}
	m.draftsUnsynced = false
	return m.refreshDraftsCmd()
}

func (m *Model) finishDraftSync(v draftSyncResult) tea.Cmd {
	if !strings.EqualFold(v.email, m.email) {
		return nil
	}
	if errors.Is(v.err, account.ErrDraftBusy) && v.id != "" {
		return tea.Tick(250*time.Millisecond, func(time.Time) tea.Msg { return draftSyncDue{v.email, v.id} })
	}
	if m.menu.kind == menuDrafts || m.menu.kind == menuOutbox {
		selectedID := ""
		if items := m.menuItems(); len(items) > 0 {
			selectedID = items[min(m.menu.cursor, len(items)-1)].id
		}
		if records, err := m.draftStoreFor(m.email).records(); err == nil {
			m.draftRecords = records
			items := m.menuItems()
			m.menu.cursor = min(m.menu.cursor, max(0, len(items)-1))
			for i, item := range items {
				if item.id == selectedID {
					m.menu.cursor = i
					break
				}
			}
		}
	}
	if v.err != nil && !errors.Is(v.err, account.ErrDraftBusy) && !errors.Is(v.err, mailbox.ErrDraftUnsupported) {
		m.setStatus("Draft kept locally · "+v.err.Error(), true)
	} else if v.err == nil && v.id != "" && v.id == m.draftID && !m.demo {
		if r, err := account.LoadDraftRecord(m.email, v.id); err == nil {
			m.setStatus("Draft saved · "+account.DraftSyncNotice(r), r.SyncState == account.DraftSyncConflict)
		}
	}
	if v.err == nil && m.mode == modeMail && m.menu.kind == menuNone && m.draftsMailbox() {
		m.connectionNotice = m.status
		return m.load()
	}
	return nil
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
