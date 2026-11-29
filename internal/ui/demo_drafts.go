package ui

import (
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
)

// The demo keeps drafts in memory and mirrors them into the sample Drafts
// mailbox, standing in for provider synchronization. Nothing here touches the
// real configuration directory.

func (m Model) demoMail() *mailbox.Demo {
	d, _ := mailbox.As[*mailbox.Demo](m.service)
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
		m.demoDrafts[id] = account.DraftRecord{ID: id, Email: m.email, Draft: remote.Draft, State: account.DraftStateDraft, Remote: remote.Ref, SyncState: account.DraftSyncSynced, Updated: remote.Updated}
	}
}

// demoDraftForMessage matches a Drafts-mailbox row only by its own identity,
// like account.DraftForMessage.
func (s draftStore) demoDraftForMessage(message mailbox.Message) (account.DraftRecord, error) {
	for _, r := range s.demo {
		if r.State == account.DraftStateDraft && r.Remote.ID != "" && r.Remote.ID == message.GmailID {
			return r, nil
		}
	}
	return account.DraftRecord{}, account.ErrDraftRowStale
}

// saveDemo stores a draft record and publishes it to the sample Drafts mailbox.
func (s draftStore) saveDemo(r account.DraftRecord) {
	if old, ok := s.demo[r.ID]; ok && r.Remote.ID == "" {
		r.Remote = old.Remote
	}
	if s.mail != nil && r.State == account.DraftStateDraft {
		r.Remote = mailbox.DraftRef{Provider: "demo", ID: s.mail.PutDraft(r.Remote.ID, r.Draft), Folder: "Drafts"}
		r.SyncState = account.DraftSyncSynced
	}
	s.demo[r.ID] = r
}
