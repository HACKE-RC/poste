package ui

import (
	"errors"
	"fmt"
	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/account"
	"poste/internal/mailbox"
	"strings"
	"time"
)

type sendDue struct{ email, id string }
type deliveryResult struct {
	email, id string
	err       error
	record    account.DraftRecord
}

func (m *Model) queueSend() tea.Cmd {
	if err := mailbox.ValidateDraft(m.service, m.mailAddress(), m.draft()); err != nil {
		m.setStatus(err.Error(), true)
		return nil
	}
	if m.draftID == "" {
		m.draftID = account.NewDraftID()
	}
	r := account.DraftRecord{ID: m.draftID, Email: m.email, Draft: m.draft(), State: "queued", SendAt: time.Now().Add(time.Duration(m.prefs.SendDelay) * time.Second), Updated: time.Now()}
	if !m.online {
		r.State = "waiting"
	}
	if !m.demo {
		if err := account.SaveComposedDraftRecord(r, m.draftBaseGeneration); err != nil {
			m.setStatus("Cannot queue message: "+err.Error(), true)
			return nil
		}
	} else {
		if m.demoDrafts == nil {
			m.demoDrafts = map[string]account.DraftRecord{}
		}
		m.demoDrafts[r.ID] = r
	}
	if m.outbox == nil {
		m.outbox = map[string]account.DraftRecord{}
	}
	m.outbox[r.ID] = r
	m.mode = "mail"
	m.confirm = ""
	m.busy = false
	m.setStatus("Message queued · z cancel send · O outbox", false)
	if r.State == "waiting" {
		m.setStatus("Queued until online on this device · O outbox to cancel", false)
		return nil
	}
	// Wake each second even when there are no keyboard or spinner events.
	// beginDelivery still enforces the send deadline before transmitting.
	return tea.Tick(min(time.Second, time.Until(r.SendAt)), func(time.Time) tea.Msg { return sendDue{r.Email, r.ID} })
}
func (m *Model) beginDelivery(v sendDue) tea.Cmd {
	r, ok := m.outbox[v.id]
	if !ok || r.State != "queued" || !strings.EqualFold(v.email, m.email) {
		return nil
	}
	// A canceled draft can be queued again with the same ID. An older timer
	// must honor the new deadline instead of shortening the second undo window.
	if remaining := time.Until(r.SendAt); remaining > 0 {
		return tea.Tick(min(time.Second, remaining), func(time.Time) tea.Msg { return v })
	}
	r.State = "sending"
	// Only the command may claim durable sending while holding the job lock.
	// This in-memory marker prevents another UI timer from dispatching twice.
	m.outbox[v.id] = r
	s := m.service
	if m.demo {
		return func() tea.Msg { return deliveryResult{email: v.email, id: v.id, err: s.Send(r.Draft)} }
	}
	return func() tea.Msg {
		record, err := account.SendQueuedDraft(v.email, v.id, "queued", s)
		return deliveryResult{email: v.email, id: v.id, record: record, err: err}
	}
}
func (m *Model) finishDelivery(v deliveryResult) tea.Cmd {
	r, ok := m.outbox[v.id]
	if !ok {
		return nil
	}
	delete(m.outbox, v.id)
	if !m.demo {
		if errors.Is(v.err, account.ErrDraftBusy) || errors.Is(v.err, account.ErrDraftNotReady) {
			current, err := account.LoadDraftRecord(v.email, v.id)
			if err == nil && current.State == "queued" {
				m.outbox[v.id] = current
				return tea.Tick(time.Second, func(time.Time) tea.Msg { return sendDue{v.email, v.id} })
			}
			m.setStatus("Send canceled or handled by another process · O outbox", false)
			return nil
		}
		if v.record.State == "sent" {
			m.setStatus("Message sent", false)
			if v.err != nil {
				m.setStatus(v.err.Error(), true)
			}
			return nil
		}
		if v.err != nil {
			m.setStatus("Send needs attention · O outbox · "+v.err.Error(), true)
			return nil
		}
		m.setStatus("Message sent", false)
		return nil
	}
	if v.err != nil {
		r.State = "failed"
		if errors.Is(v.err, mailbox.ErrDeliveryUncertain) {
			r.State = "uncertain"
		}
		r.Error = v.err.Error()
		m.demoDrafts[r.ID] = r
		m.setStatus("Send needs attention · O outbox · "+v.err.Error(), true)
		return nil
	}
	delete(m.demoDrafts, v.id)
	m.setStatus("Message sent", false)
	return nil
}
func (m *Model) cancelPendingSend() bool {
	var latest account.DraftRecord
	for _, r := range m.outbox {
		if (r.State == "queued" || r.State == "waiting") && r.SendAt.After(latest.SendAt) {
			latest = r
		}
	}
	if latest.ID == "" {
		return false
	}
	latest.State = "draft"
	latest.SendAt = time.Time{}
	if !m.demo {
		if _, err := account.EditDraftRecord(latest.Email, latest.ID); err != nil {
			m.setStatus("Could not cancel send: "+err.Error(), true)
			return true
		}
	} else {
		m.demoDrafts[latest.ID] = latest
	}
	delete(m.outbox, latest.ID)
	m.setStatus("Send canceled · d resumes the saved draft", false)
	return true
}
func (m Model) pendingNotice() string {
	var earliest account.DraftRecord
	for _, r := range m.outbox {
		if r.State == "sending" {
			return "Sending…"
		}
		if earliest.ID == "" || r.SendAt.Before(earliest.SendAt) {
			earliest = r
		}
	}
	if earliest.ID == "" {
		return ""
	}
	if earliest.State == "waiting" {
		return "Queued until online · z cancel · O outbox"
	}
	seconds := max(0, int(time.Until(earliest.SendAt).Seconds())+1)
	return fmt.Sprintf("Sending in %ds · z cancel · O outbox", seconds)
}
