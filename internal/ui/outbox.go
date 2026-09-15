package ui

import (
	"fmt"
	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/account"
	"strings"
	"time"
)

type sendDue struct{ email, id string }
type deliveryResult struct {
	email, id string
	err       error
}

func (m *Model) queueSend() tea.Cmd {
	if m.draftID == "" {
		m.draftID = account.NewDraftID()
	}
	r := account.DraftRecord{ID: m.draftID, Email: m.email, Draft: m.draft(), State: "queued", SendAt: time.Now().Add(time.Duration(m.prefs.SendDelay) * time.Second), Updated: time.Now()}
	if !m.demo {
		if err := account.SaveDraftRecord(r); err != nil {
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
	if !m.demo {
		if err := account.SaveDraftRecord(r); err != nil {
			m.setStatus("Send paused: "+err.Error(), true)
			delete(m.outbox, v.id)
			return nil
		}
	}
	m.outbox[v.id] = r
	s := m.service
	return func() tea.Msg { return deliveryResult{v.email, v.id, s.Send(r.Draft)} }
}
func (m *Model) finishDelivery(v deliveryResult) {
	r, ok := m.outbox[v.id]
	if !ok {
		return
	}
	delete(m.outbox, v.id)
	if v.err != nil {
		r.State = "failed"
		if strings.Contains(v.err.Error(), "uncertain") {
			r.State = "uncertain"
		}
		r.Error = v.err.Error()
		if !m.demo {
			if err := account.SaveDraftRecord(r); err != nil {
				m.setStatus("Send failed; could not update outbox: "+err.Error(), true)
				return
			}
		} else {
			m.demoDrafts[r.ID] = r
		}
		m.setStatus("Send needs attention · O outbox · "+v.err.Error(), true)
		return
	}
	if m.demo {
		delete(m.demoDrafts, v.id)
	} else {
		r.State = "sent"
		if err := account.SaveDraftRecord(r); err != nil {
			m.setStatus("Sent; receipt could not be saved. Check Sent before retrying.", true)
			return
		}
		if err := account.DeleteDraftRecord(v.email, v.id); err != nil {
			m.setStatus("Sent; could not remove local outbox entry. Check Sent before retrying.", true)
			return
		}
	}
	m.setStatus("Message sent", false)
}
func (m *Model) cancelPendingSend() bool {
	var latest account.DraftRecord
	for _, r := range m.outbox {
		if r.State == "queued" && r.SendAt.After(latest.SendAt) {
			latest = r
		}
	}
	if latest.ID == "" {
		return false
	}
	latest.State = "draft"
	latest.SendAt = time.Time{}
	if !m.demo {
		if err := account.SaveDraftRecord(latest); err != nil {
			m.setStatus("Could not save canceled message: "+err.Error(), true)
			delete(m.outbox, latest.ID)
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
	seconds := max(0, int(time.Until(earliest.SendAt).Seconds())+1)
	return fmt.Sprintf("Sending in %ds · z cancel · O outbox", seconds)
}
