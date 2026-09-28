package ui

import (
	"poste/internal/account"
	"poste/internal/mailbox"
)

// The demo keeps drafts in memory and mirrors them into the sample Drafts
// mailbox, standing in for provider synchronization. Nothing here touches the
// real configuration directory.

func (m Model) demoMail() *mailbox.Demo {
	s := m.service
	if cached, ok := s.(*mailbox.Cached); ok {
		s = cached.Service
	}
	d, _ := s.(*mailbox.Demo)
	return d
}

func (m *Model) seedDemoDrafts() {
	d := m.demoMail()
	if d == nil {
		return
	}
	m.demoDrafts = map[string]account.DraftRecord{}
	for _, remote := range d.Drafts() {
		id := account.NewDraftID()
		m.demoDrafts[id] = account.DraftRecord{ID: id, Email: m.email, Draft: remote.Draft, State: "draft", Remote: remote.Ref, SyncState: "synced", Updated: remote.Updated}
	}
}

// demoDraftForMessage matches a Drafts-mailbox row only by its own identity,
// like account.DraftForMessage.
func (m Model) demoDraftForMessage(message mailbox.Message) (account.DraftRecord, error) {
	for _, r := range m.demoDrafts {
		if r.State == "draft" && r.Remote.ID != "" && r.Remote.ID == message.GmailID {
			return r, nil
		}
	}
	return account.DraftRecord{}, account.ErrDraftRowStale
}

// demoSave stores a draft record and publishes it to the sample Drafts mailbox.
func (m *Model) demoSave(r account.DraftRecord) {
	if m.demoDrafts == nil {
		m.demoDrafts = map[string]account.DraftRecord{}
	}
	if old, ok := m.demoDrafts[r.ID]; ok && r.Remote.ID == "" {
		r.Remote = old.Remote
	}
	if d := m.demoMail(); d != nil && r.State == "draft" {
		r.Remote = mailbox.DraftRef{Provider: "demo", ID: d.PutDraft(r.Remote.ID, r.Draft), Folder: "Drafts"}
		r.SyncState = "synced"
	}
	m.demoDrafts[r.ID] = r
}

// demoRemove deletes a draft record and its sample Drafts-mailbox copy.
func (m *Model) demoRemove(id string) {
	if r, ok := m.demoDrafts[id]; ok {
		if d := m.demoMail(); d != nil {
			d.DropDraft(r.Remote.ID)
		}
	}
	delete(m.demoDrafts, id)
}
