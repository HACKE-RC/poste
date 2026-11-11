package ui

import (
	"fmt"
	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/account"
	"poste/internal/mailbox"
	"strings"
	"time"
)

type autosaveDue struct {
	token int
	id    string
}

func (m *Model) autosaveTimer() tea.Cmd {
	if m.mode != modeCompose || m.draftID == "" || m.confirm != confirmNone {
		return nil
	}
	m.composeToken++
	token, id := m.composeToken, m.draftID
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return autosaveDue{token, id} })
}

func (m *Model) acceptAutosave(v autosaveDue) tea.Cmd {
	if m.mode != modeCompose || m.confirm != confirmNone || v.token != m.composeToken || v.id != m.draftID {
		return nil
	}
	if err := m.persistDraft("draft"); err != nil {
		m.setStatus("Autosave failed: "+err.Error(), true)
		return nil
	}
	m.setStatus("Draft saved locally", false)
	return m.syncDraftCmd(m.draftID)
}

func (m *Model) persistDraft(state string) error {
	if m.draftID == "" {
		m.draftID = account.NewDraftID()
	}
	r := account.DraftRecord{ID: m.draftID, Email: m.email, Draft: m.draft(), State: state, Updated: time.Now()}
	if m.demo {
		m.demoSave(r)
		return nil
	}
	return account.SaveComposedDraftRecord(r, m.draftBaseGeneration)
}
func (m *Model) savedDrafts() ([]account.DraftRecord, error) {
	if m.demo {
		var out []account.DraftRecord
		for _, r := range m.demoDrafts {
			out = append(out, r)
		}
		return out, nil
	}
	records, err := account.DraftRecords(m.email)
	if err != nil {
		return nil, err
	}
	if old, err := account.LoadDraft(m.email); err == nil {
		r := account.DraftRecord{ID: account.NewDraftID(), Email: m.email, Draft: old, State: "draft", Updated: time.Now()}
		if err := account.SaveDraftRecord(r); err != nil {
			return nil, err
		}
		if err := account.ClearDraft(m.email); err != nil {
			return nil, err
		}
		records = append(records, r)
	}
	return records, nil
}

func (m *Model) openDraftList(outbox bool) {
	records, err := m.savedDrafts()
	if err != nil {
		m.setStatus("Could not load drafts: "+err.Error(), true)
		return
	}
	m.draftRecords = records
	if outbox {
		m.openMenu(menuOutbox)
	} else {
		m.openMenu(menuDrafts)
	}
}

// draftsMenu lists saved drafts; as the outbox it lists only mail that was
// queued for sending.
func draftsMenu(outbox bool) menuSpec {
	spec := menuSpec{
		title:  "Drafts",
		hints:  hints(keyHint{"Enter", "edit draft"}, keyHint{"x", "delete"}, keyHint{"c", "keep conflicted copy"}, keyHint{"↑/↓", "select"}, keyHint{"Esc", "back"}),
		items:  func(m Model) []menuItem { return m.draftItems(outbox) },
		choose: func(m *Model, item menuItem) tea.Cmd { return m.resumeDraft(item.id) },
		key: func(m *Model, key string) tea.Cmd {
			item, ok := m.menuSelection()
			switch {
			case !ok:
			case key == "x":
				m.openMenu(menuDeleteDraft)
				m.menu.target = item.id
			case key == "c" && !outbox:
				return m.keepDraftCopy(item.id)
			}
			return nil
		},
	}
	if outbox {
		spec.title = "Outbox"
		spec.hints = hints(keyHint{"Enter", "review"}, keyHint{"x", "delete"}, keyHint{"↑/↓", "select"}, keyHint{"Esc", "back"})
	}
	return spec
}

func deleteDraftMenu() menuSpec {
	return menuSpec{
		title: "Delete draft",
		items: func(Model) []menuItem {
			return []menuItem{
				{"cancel", "DRAFT", "Keep draft", "Return without deleting", ""},
				{"delete", "DRAFT", "Delete draft", "Removes it from Poste and from your mail provider", ""},
			}
		},
		choose: func(m *Model, item menuItem) tea.Cmd {
			id, fromMailbox := m.menu.target, m.menu.fromMailbox
			if item.id == "delete" {
				return m.deleteSavedDraft(id, fromMailbox)
			}
			if fromMailbox {
				m.menu = overlay{}
				return nil
			}
			return m.openDrafts()
		},
	}
}

func (m Model) draftItems(outbox bool) []menuItem {
	var items []menuItem
	for _, r := range m.draftRecords {
		if r.State == "deleted" {
			continue
		}
		if outbox && r.State == "draft" {
			continue
		}
		title := r.Draft.Subject
		if title == "" {
			title = "Untitled draft"
		}
		state := r.State
		if r.State == "draft" {
			state += " · " + account.DraftSyncNotice(r)
		}
		if r.State == "queued" || r.State == "sending" {
			if _, ok := m.outbox[r.ID]; !ok {
				state = "Needs review · not sending"
				if r.State == "sending" {
					state = "Delivery uncertain · check Sent"
				}
			}
		}
		items = append(items, menuItem{r.ID, r.Updated.Format("Jan 02"), title, r.Draft.To + " · " + state, ""})
	}
	return items
}
func (m *Model) resumeDraft(id string) tea.Cmd {
	if pending, ok := m.outbox[id]; ok && pending.State == "sending" {
		m.setStatus("Transmission has started; wait for the result", true)
		return nil
	}
	for _, r := range m.draftRecords {
		if r.ID == id {
			if r.State == "deleted" {
				return nil
			}
			if r.State == "sent" {
				m.setStatus("Already sent; remove this local receipt with x", false)
				return nil
			}
			wasUncertain := r.State == "sending" || r.State == "uncertain"
			if !m.demo {
				current, err := account.EditDraftRecord(m.email, id)
				if err != nil {
					m.setStatus(err.Error(), true)
					return nil
				}
				wasUncertain = wasUncertain || strings.Contains(current.Warning, "Delivery may have succeeded")
				r = current
			}
			delete(m.outbox, id)
			m.menu = overlay{}
			m.openDraft(r.Draft)
			m.draftID = id
			m.draftBaseGeneration = r.RemoteGeneration
			original := r.Draft
			m.draftOriginal = &original
			m.setStatus("Draft restored · autosaves as you write", false)
			if r.Warning != "" {
				m.setStatus(r.Warning, false)
			}
			if r.SyncState == "conflict" {
				m.setStatus("Local version preserved · remote draft changed; keep a separate copy before syncing", true)
			}
			if wasUncertain {
				m.setStatus("Delivery may have succeeded. Check Sent before sending again.", true)
			}
			return m.autosaveTimer()
		}
	}
	return nil
}

// discardDraft ends a compose session without keeping its edits. Mail that
// existed before the session is restored to its saved content, never deleted:
// deleting a draft is the separate x action in the draft list.
func (m *Model) discardDraft() error {
	if m.draftOriginal != nil {
		return m.restoreOriginalDraft()
	}
	if m.demo {
		m.demoRemove(m.draftID)
		return nil
	}
	if m.draftID != "" {
		return account.DeleteDraftRecord(m.email, m.draftID)
	}
	return nil
}

func (m *Model) restoreOriginalDraft() error {
	original := *m.draftOriginal
	if m.demo {
		r := m.demoDrafts[m.draftID]
		r.Draft = original
		m.demoSave(r)
		return nil
	}
	current, err := account.LoadDraftRecord(m.email, m.draftID)
	if err != nil {
		return err
	}
	if mailbox.DraftFingerprint(current.Draft) == mailbox.DraftFingerprint(original) {
		return nil // autosave never changed it; leave the record untouched
	}
	current.Draft = original
	return account.SaveComposedDraftRecord(current, m.draftBaseGeneration)
}
func (m *Model) startForward() tea.Cmd {
	if m.visibleLetter() == nil {
		return nil
	}
	switchCmd := m.leaveUnifiedForCompose(true)
	l := m.visibleLetter()
	if l == nil {
		return nil
	}
	body := l.Body
	if l.HTML != "" {
		body = plainHTMLBody(l.HTML)
	}
	d := mailbox.Draft{Subject: l.Subject, Body: fmt.Sprintf("\n\n---------- Forwarded message ----------\nFrom: %s <%s>\nDate: %s\nSubject: %s\nTo: %s\n\n%s", l.From, l.Address, l.Date.Local().Format(time.RFC1123), l.Subject, l.To, body), Attachments: append([]mailbox.Attachment(nil), l.Attachments...)}
	if !strings.HasPrefix(strings.ToLower(d.Subject), "fwd:") {
		d.Subject = "Fwd: " + d.Subject
	}
	d.Body = m.signature() + d.Body
	m.openDraft(d)
	return tea.Batch(switchCmd, m.autosaveTimer())
}

func (m Model) signature() string {
	for _, a := range m.identities {
		if strings.EqualFold(a.Key(), m.email) && a.Signature != "" {
			return "\n\n-- \n" + a.Signature
		}
	}
	return ""
}

func (m *Model) deleteSavedDraft(id string, fromMailbox bool) tea.Cmd {
	if r, ok := m.outbox[id]; ok && r.State == "sending" {
		m.setStatus("Transmission has started; wait for the result", true)
		return nil
	}
	if !m.demo {
		if err := account.DeleteDraftRecord(m.email, id); err != nil {
			m.setStatus(err.Error(), true)
			return nil
		}
	} else {
		m.demoRemove(id)
	}
	delete(m.outbox, id)
	if fromMailbox {
		m.menu = overlay{}
		if m.cursor >= 0 && m.cursor < len(m.messages) {
			m.messages = append(m.messages[:m.cursor:m.cursor], m.messages[m.cursor+1:]...)
			m.total = max(0, m.total-1)
			m.cursor = min(m.cursor, max(0, len(m.messages)-1))
			m.letter = nil
		}
	} else {
		m.openDraftList(false)
	}
	m.setStatus("Draft deleted", false)
	return m.deleteDraftCmd(id)
}

// deleteDraftCmd removes a deleted draft's provider copy. Unlike background
// synchronization it does not depend on the sync preference: the user asked
// for this specific draft to be deleted.
func (m Model) deleteDraftCmd(id string) tea.Cmd {
	if m.demo {
		return m.demoDraftSynced(id)
	}
	if !m.online || m.email == allAccountsKey || m.service == nil {
		return nil
	}
	s, email := m.service, m.email
	return func() tea.Msg { return draftSyncResult{email: email, id: id, err: account.SyncDraft(s, email, id)} }
}
