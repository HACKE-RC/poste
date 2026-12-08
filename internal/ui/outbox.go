package ui

import (
	"errors"
	"fmt"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
)

type sendDue struct{ email, id string }
type deliveryResult struct {
	email, id string
	err       error
	record    account.DraftRecord
}

func (m *Model) queueSend() (tea.Cmd, error) {
	if err := mailbox.ValidateDraft(m.service, m.mailAddress(), m.draft()); err != nil {
		return nil, err
	}
	if m.draftID == "" {
		m.draftID = account.NewDraftID()
	}
	r := account.DraftRecord{ID: m.draftID, Email: m.email, Draft: m.draft(), State: account.DraftStateQueued, SendAt: time.Now().Add(time.Duration(m.prefs.SendDelay) * time.Second), Updated: time.Now()}
	if !m.online {
		r.State = account.DraftStateWaiting
	}
	if err := m.draftStoreFor(m.email).save(r, m.draftBaseGeneration); err != nil {
		return nil, err
	}
	m.rememberSentContacts(r.Draft)
	if m.outbox == nil {
		m.outbox = map[string]account.DraftRecord{}
	}
	m.outbox[r.ID] = r
	m.clearComposeBuffers()
	m.mode = modeMail
	m.confirm = confirmNone
	m.busy = false
	m.setStatus("Message queued · z cancel send · O outbox", false)
	if r.State == account.DraftStateWaiting {
		m.setStatus("Queued until online on this device · O outbox to cancel", false)
		return nil, nil
	}
	// Wake each second even when there are no keyboard or spinner events.
	// beginDelivery still enforces the send deadline before transmitting.
	due := tea.Tick(min(time.Second, time.Until(r.SendAt)), func(time.Time) tea.Msg { return sendDue{r.Email, r.ID} })
	return tea.Batch(due, m.startSendBar(time.Until(r.SendAt))), nil
}
func (m *Model) beginDelivery(v sendDue) tea.Cmd {
	r, ok := m.outbox[v.id]
	if !ok || r.State != account.DraftStateQueued || !strings.EqualFold(v.email, m.email) {
		return nil
	}
	// A canceled draft can be queued again with the same ID. An older timer
	// must honor the new deadline instead of shortening the second undo window.
	if remaining := time.Until(r.SendAt); remaining > 0 {
		return tea.Tick(min(time.Second, remaining), func(time.Time) tea.Msg { return v })
	}
	r.State = account.DraftStateSending
	// Only the command may claim durable sending while holding the job lock.
	// This in-memory marker prevents another UI timer from dispatching twice.
	m.outbox[v.id] = r
	s := m.service
	if m.demo {
		return func() tea.Msg { return deliveryResult{email: v.email, id: v.id, err: s.Send(r.Draft)} }
	}
	return func() tea.Msg {
		record, err := account.SendQueuedDraft(v.email, v.id, account.DraftStateQueued, s)
		return deliveryResult{email: v.email, id: v.id, record: record, err: err}
	}
}
func (m *Model) finishDelivery(v deliveryResult) tea.Cmd {
	r, ok := m.outbox[v.id]
	if !ok {
		return nil
	}
	delete(m.outbox, v.id)
	if !m.demo && (errors.Is(v.err, account.ErrDraftBusy) || errors.Is(v.err, account.ErrDraftNotReady)) {
		current, err := account.LoadDraftRecord(v.email, v.id)
		if err == nil && current.State == account.DraftStateQueued {
			m.outbox[v.id] = current
			return tea.Tick(time.Second, func(time.Time) tea.Msg { return sendDue{v.email, v.id} })
		}
		m.setStatus("Send canceled or handled by another process · O outbox", false)
		return nil
	}
	// Real delivery commits its outcome under the job lock in the command.
	// Demo records stay on the UI thread; the sender never mutates their map.
	if m.demo {
		store := m.draftStoreFor(v.email)
		if v.err != nil {
			r.State = account.DraftStateFailed
			if errors.Is(v.err, mailbox.ErrDeliveryUncertain) {
				r.State = account.DraftStateUncertain
			}
			r.Error = v.err.Error()
			store.saveDemo(r)
		} else {
			_ = store.delete(v.id) // memory-only; a sent draft leaves the sample mailbox
		}
	}
	switch {
	case v.err == nil:
		m.setStatus("", false)
		m.toast("Message sent", toastDone)
		return nil
	case !m.demo && v.record.State == account.DraftStateSent:
		m.setStatus(v.err.Error(), true)
	default:
		m.setStatus("Send needs attention · O outbox · "+v.err.Error(), true)
		m.toast("Message not sent · O outbox", toastFailed)
	}
	return nil
}

// pendingSend is the outbox record the status notice describes. z, Ctrl+X and
// the send-now button all act on it, so they never touch a message the user
// cannot see.
func (m Model) pendingSend() (account.DraftRecord, bool) {
	var shown account.DraftRecord
	for _, r := range m.outbox {
		if r.State == account.DraftStateSending {
			return r, true
		}
		if shown.ID == "" || r.SendAt.Before(shown.SendAt) {
			shown = r
		}
	}
	return shown, shown.ID != ""
}
func (m *Model) cancelPendingSend() bool {
	r, ok := m.pendingSend()
	if !ok {
		return false
	}
	if r.State == account.DraftStateSending {
		m.setStatus("Transmission has started; wait for the result", true)
		return true
	}
	if err := m.draftStoreFor(r.Email).cancelSend(r); err != nil {
		m.setStatus("Could not cancel send: "+err.Error(), true)
		return true
	}
	delete(m.outbox, r.ID)
	m.setStatus("", false)
	m.toast("Send cancelled · d resumes the draft", toastUndo)
	m.sendBarFlashing = m.sendBarDelay > 0
	m.sendBarFlash++
	return true
}

const sendNowLabel = "^X send now"

// sendPendingNow skips the rest of the undo delay for the countdown the
// notice shows. It does nothing unless that notice offers sendNowLabel.
func (m *Model) sendPendingNow() tea.Cmd {
	r, ok := m.pendingSend()
	if !ok || r.State != account.DraftStateQueued {
		return nil
	}
	return m.sendQueuedRecordNow(r)
}

func (m *Model) sendQueuedRecordNow(r account.DraftRecord) tea.Cmd {
	saved, err := m.draftStoreFor(r.Email).sendNow(r)
	if errors.Is(err, account.ErrDraftNotReady) {
		delete(m.outbox, r.ID)
		m.setStatus("Send canceled or handled by another process · O outbox", false)
		return nil
	}
	if err != nil {
		m.setStatus("Could not send now: "+err.Error(), true)
		return nil
	}
	r = saved
	m.outbox[r.ID] = r
	return m.beginDelivery(sendDue{r.Email, r.ID})
}

func (m *Model) sendQueuedOutboxNow() tea.Cmd {
	var queued []account.DraftRecord
	for _, r := range m.outbox {
		if r.State == account.DraftStateQueued {
			queued = append(queued, r)
		}
	}
	var cmds []tea.Cmd
	for _, r := range queued {
		if cmd := m.sendQueuedRecordNow(r); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	return tea.Batch(cmds...)
}

// sendAllQueuedNow skips the undo delay for every queued send across the active
// account and all background account views.
func (m *Model) sendAllQueuedNow() tea.Cmd {
	var cmds []tea.Cmd
	if cmd := m.sendQueuedOutboxNow(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	for key, view := range m.accountViews {
		if view == nil || strings.EqualFold(key, m.email) {
			continue
		}
		if cmd := view.sendQueuedOutboxNow(); cmd != nil {
			cmds = append(cmds, scopeCommand(view.generation, cmd))
		}
	}
	return tea.Batch(cmds...)
}
func (m Model) pendingNotice() string {
	r, ok := m.pendingSend()
	switch {
	case !ok:
		return ""
	case r.State == account.DraftStateSending:
		return "Sending…"
	case r.State == account.DraftStateWaiting:
		return "Queued until online · z cancel · O outbox"
	}
	seconds := max(0, int(time.Until(r.SendAt).Seconds())+1)
	return fmt.Sprintf("Sending in %ds · z cancel · %s · O outbox", seconds, sendNowLabel)
}
