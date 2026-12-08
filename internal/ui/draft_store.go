package ui

import (
	"sort"
	"time"

	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
)

// draftStore binds persistence to one account without retaining a Model pointer.
// Build it from the current model for each operation: Bubble Tea and account
// views copy Models, and tests may replace their in-memory draft maps.
// A non-nil demo map selects memory-only storage; provider I/O eligibility stays
// in the command handlers rather than becoming a storage policy.
type draftStore struct {
	email string
	demo  map[string]account.DraftRecord
	mail  *mailbox.Demo
}

func (m *Model) draftStoreFor(email string) draftStore {
	store := draftStore{email: email}
	if m.demo {
		if m.demoDrafts == nil {
			m.demoDrafts = map[string]account.DraftRecord{}
		}
		store.demo, store.mail = m.demoDrafts, m.demoMail()
	}
	return store
}

func (s draftStore) save(r account.DraftRecord, generation uint64) error {
	if s.demo != nil {
		s.saveDemo(r)
		return nil
	}
	return account.SaveComposedDraftRecord(r, generation)
}

func (s draftStore) records() ([]account.DraftRecord, error) {
	if s.demo != nil {
		var records []account.DraftRecord
		for _, r := range s.demo {
			records = append(records, r)
		}
		sort.Slice(records, func(i, j int) bool {
			if !records[i].Updated.Equal(records[j].Updated) {
				return records[i].Updated.After(records[j].Updated)
			}
			return records[i].ID < records[j].ID
		})
		return records, nil
	}
	records, err := account.DraftRecords(s.email)
	if err != nil {
		return nil, err
	}
	if old, err := account.LoadDraft(s.email); err == nil {
		r := account.DraftRecord{ID: account.NewDraftID(), Email: s.email, Draft: old, State: account.DraftStateDraft, Updated: time.Now()}
		if err := account.SaveDraftRecord(r); err != nil {
			return nil, err
		}
		if err := account.ClearDraft(s.email); err != nil {
			return nil, err
		}
		records = append(records, r)
	}
	return records, nil
}

// resume claims a real durable record for editing. Demo resume intentionally
// keeps the supplied record unchanged; cancelling its queued send is a separate
// operation that republishes the draft to the sample mailbox.
func (s draftStore) resume(r account.DraftRecord) (account.DraftRecord, error) {
	if s.demo != nil {
		return r, nil
	}
	return account.EditDraftRecord(s.email, r.ID)
}

func (s draftStore) restore(id string, original mailbox.Draft, generation uint64) error {
	if s.demo != nil {
		r := s.demo[id]
		r.Draft = original
		s.saveDemo(r)
		return nil
	}
	current, err := account.LoadDraftRecord(s.email, id)
	if err != nil {
		return err
	}
	if mailbox.DraftFingerprint(current.Draft) == mailbox.DraftFingerprint(original) {
		return nil // autosave never changed it; leave the record untouched
	}
	current.Draft = original
	return s.save(current, generation)
}

func (s draftStore) delete(id string) error {
	if s.demo != nil {
		if r, ok := s.demo[id]; ok && s.mail != nil {
			s.mail.DropDraft(r.Remote.ID)
		}
		delete(s.demo, id)
		return nil
	}
	return account.DeleteDraftRecord(s.email, id)
}

func (s draftStore) forMessage(folder string, message mailbox.Message, service mailbox.Service) (account.DraftRecord, error) {
	if s.demo != nil {
		return s.demoDraftForMessage(message)
	}
	return account.DraftForMessage(s.email, folder, message, service)
}

func (s draftStore) cancelSend(r account.DraftRecord) error {
	if s.demo != nil {
		r.State = account.DraftStateDraft
		r.SendAt = time.Time{}
		s.saveDemo(r)
		return nil
	}
	_, err := account.EditDraftRecord(s.email, r.ID)
	return err
}

func (s draftStore) sendNow(r account.DraftRecord) (account.DraftRecord, error) {
	if s.demo != nil {
		r.SendAt = time.Now()
		s.saveDemo(r)
		return r, nil
	}
	return account.SendDraftNow(s.email, r.ID)
}
