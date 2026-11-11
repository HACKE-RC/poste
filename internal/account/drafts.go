package account

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"poste/internal/mailbox"
	"sort"
	"strings"
	"time"
)

type DraftRecord struct {
	ID, Email            string
	Updated              time.Time
	Draft                mailbox.Draft
	State                string // draft, queued, sending, failed, uncertain
	SendAt               time.Time
	Error                string
	Remote               mailbox.DraftRef
	SyncState, SyncError string
	Generation           uint64
	Pending              *mailbox.DraftWrite
	DeleteRemote         bool
	Warning              string
	RemoteGeneration     uint64
}

const (
	draftDeliveryInterrupted = "Delivery was interrupted. Check Sent before retrying."
	draftConflictCopyNotice  = "Remote version preserved separately; your local draft has a conflict"
)

// awaitsUpload reports whether the local text still has to reach the provider.
func (r DraftRecord) awaitsUpload() bool {
	return r.State == "draft" && r.SyncState != "conflict" && r.SyncState != "synced"
}

// mayExistRemotely reports whether the provider holds a copy, or a journaled
// write may still create one. Such a record needs a remote delete before it
// can be dropped locally.
func (r DraftRecord) mayExistRemotely() bool {
	return r.Remote.ID != "" || r.Pending != nil
}

func NewDraftID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func recordName(email, id string) (string, error) {
	if b, err := hex.DecodeString(id); err != nil || len(b) != 16 {
		return "", fmt.Errorf("invalid draft ID")
	}
	return draftRecordPrefix(email) + id + ".json", nil
}

// SaveDraftRecord updates local compose/send fields without losing a worker's
// provider reference or in-flight operation journal. Local autosave never waits
// for the network job lock.
func SaveDraftRecord(r DraftRecord) error {
	return updateDraftRecord(r, nil)
}

// SaveComposedDraftRecord compares an immutable compose-open generation. Zero
// is a real baseline: local uploads do not advance the external-edit counter.
func SaveComposedDraftRecord(r DraftRecord, baseline uint64) error {
	return updateDraftRecord(r, &baseline)
}

func updateDraftRecord(r DraftRecord, baseline *uint64) error {
	return withDraftStorageLock(r.Email, r.ID, func() error {
		old, err := LoadDraftRecord(r.Email, r.ID)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		exists := err == nil
		if exists && (old.State == "sending" || old.State == "sent") {
			return fmt.Errorf("draft transmission has started; check Outbox before editing")
		}
		edited := !exists || mailbox.DraftFingerprint(old.Draft) != mailbox.DraftFingerprint(r.Draft)
		if exists {
			stale := edited && baseline != nil && old.RemoteGeneration != *baseline
			if err := carryStoredDraft(old, &r, stale); err != nil {
				return err
			}
		}
		if edited {
			r.Generation++
			if r.SyncState != "conflict" {
				r.SyncState = "pending"
			}
		}
		blockedSend := r.SyncState == "conflict" && (r.State == "queued" || r.State == "waiting")
		if blockedSend {
			r.State = "draft"
			r.SendAt = time.Time{}
		}
		r.Updated = time.Now()
		if err := saveDraftRecord(r); err != nil {
			return err
		}
		if blockedSend {
			return mailbox.ErrDraftConflict
		}
		return nil
	})
}

// carryStoredDraft copies the worker-owned sync fields of the stored record
// into an incoming local save. stale means the save edits text that was opened
// before the stored remote version arrived: the remote version is preserved as
// its own draft and the save is marked conflicted.
func carryStoredDraft(old DraftRecord, r *DraftRecord, stale bool) error {
	r.Remote, r.SyncState, r.SyncError = old.Remote, old.SyncState, old.SyncError
	r.Pending, r.DeleteRemote, r.Generation = old.Pending, old.DeleteRemote, old.Generation
	r.Warning = old.Warning
	r.RemoteGeneration = old.RemoteGeneration
	if stale {
		if old.SyncState != "conflict" {
			if err := preserveDraftConflictCopy(old); err != nil {
				return err
			}
		}
		r.SyncState = "conflict"
		r.SyncError = "remote draft changed after this compose session opened"
	}
	if old.State == "deleted" {
		return fmt.Errorf("draft has been discarded")
	}
	return nil
}

func preserveDraftConflictCopy(r DraftRecord) error {
	r.ID = NewDraftID()
	return withDraftStorageLock(r.Email, r.ID, func() error {
		if _, err := LoadDraftRecord(r.Email, r.ID); err == nil {
			return nil
		} else if !os.IsNotExist(err) {
			return err
		}
		r.State = "draft"
		r.SendAt = time.Time{}
		r.Pending = nil
		r.DeleteRemote = false
		r.SyncState = "synced"
		r.SyncError = draftConflictCopyNotice
		return saveDraftRecord(r)
	})
}

func saveDraftRecord(r DraftRecord) error {
	name, err := recordName(r.Email, r.ID)
	if err != nil {
		return err
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	// The journal can contain one immutable snapshot alongside the live draft.
	if len(b) > 80<<20 {
		return fmt.Errorf("draft too large")
	}
	return write(name, b)
}

func LoadDraftRecord(email, id string) (DraftRecord, error) {
	var r DraftRecord
	name, err := recordName(email, id)
	if err != nil {
		return r, err
	}
	if err := readJSON(name, &r); err != nil {
		return r, err
	}
	if !strings.EqualFold(r.Email, email) || r.ID != id {
		return r, fmt.Errorf("draft account or identity mismatch")
	}
	return r, nil
}

// amendDraftRecord applies change to the stored record under the storage lock
// and saves the result. An error from change leaves the file untouched; the
// record is returned as change left it either way.
func amendDraftRecord(email, id string, change func(*DraftRecord) error) (DraftRecord, error) {
	var record DraftRecord
	err := withDraftStorageLock(email, id, func() error {
		var err error
		record, err = LoadDraftRecord(email, id)
		if err != nil {
			return err
		}
		if err := change(&record); err != nil {
			return err
		}
		return saveDraftRecord(record)
	})
	return record, err
}

func DraftRecords(email string) ([]DraftRecord, error) {
	names, err := configFiles(draftRecordPrefix(email), ".json")
	if err != nil {
		return nil, err
	}
	var records []DraftRecord
	for _, name := range names {
		var r DraftRecord
		if err := readJSON(name, &r); err != nil {
			return nil, err
		}
		if !strings.EqualFold(r.Email, email) {
			return nil, fmt.Errorf("draft account mismatch")
		}
		if r.State == "sending" {
			recovered, e := recoverDraftDelivery(email, r.ID)
			if e == nil {
				r = recovered
			} else if e != ErrDraftBusy && !os.IsNotExist(e) {
				return nil, e
			}
		}
		records = append(records, r)
	}
	sort.Slice(records, func(i, j int) bool { return records[i].Updated.After(records[j].Updated) })
	return records, nil
}

// DeleteDraftRecord records discard under the short storage lock, even while an
// autosave is uploading. The worker keeps its journal and drains the tombstone
// after the upload; local discard must not wait for the provider-job lock.
func DeleteDraftRecord(email, id string) error {
	err := withDraftLocks(email, id, func() error {
		return discardDraftRecord(email, id, true)
	})
	if !errors.Is(err, ErrDraftBusy) {
		return err
	}
	// A sync worker owns the provider-job lock while it is uploading. The
	// storage lock still lets discard mark the record deleted without waiting
	// for network I/O. An active sender remains protected by State=sending.
	return withDraftStorageLock(email, id, func() error {
		return discardDraftRecord(email, id, false)
	})
}

// discardDraftRecord runs under the storage lock. jobLockHeld proves that no
// live sender owns a record still marked sending, so its delivery was
// interrupted; without it such a record belongs to an active sender.
func discardDraftRecord(email, id string, jobLockHeld bool) error {
	r, err := LoadDraftRecord(email, id)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if r.State == "sending" {
		if !jobLockHeld {
			return ErrDraftBusy
		}
		r.State = "uncertain"
		r.Error = "Delivery was interrupted. Check Sent before discarding this draft."
		if err = saveDraftRecord(r); err != nil {
			return err
		}
		return fmt.Errorf("delivery was interrupted; check Sent before discarding this draft")
	}
	if !r.mayExistRemotely() {
		return removeDraftRecord(email, id)
	}
	r.DeleteRemote = true
	r.State = "deleted"
	r.Updated = time.Now()
	return saveDraftRecord(r)
}

// EditDraftRecord durably cancels a queued/waiting send before compose opens.
// A stale menu entry must never race the worker into editing a sending message.
func EditDraftRecord(email, id string) (DraftRecord, error) {
	var record DraftRecord
	err := WithDraftLock(email, id, func() error {
		var err error
		record, err = amendDraftRecord(email, id, func(r *DraftRecord) error {
			if r.State == "sending" {
				r.State = "uncertain"
				r.Error = draftDeliveryInterrupted
			}
			if r.State == "sent" || r.State == "deleted" {
				return fmt.Errorf("draft cannot be edited after transmission starts or discard")
			}
			if r.State == "uncertain" {
				r.Warning = "Delivery may have succeeded. Check Sent before sending again."
			}
			r.State = "draft"
			r.SendAt = time.Time{}
			r.Updated = time.Now()
			return nil
		})
		return err
	})
	return record, err
}

// SendDraftNow ends a queued send's undo delay. Delivery still goes through
// SendQueuedDraft; TransitionDraftRecord re-checks the state and deadline
// under the same storage lock, so a canceled send cannot be revived here.
func SendDraftNow(email, id string) (DraftRecord, error) {
	var record DraftRecord
	err := withDraftStorageLock(email, id, func() error {
		var err error
		record, err = LoadDraftRecord(email, id)
		if err != nil {
			return err
		}
		if record.State != "queued" {
			return ErrDraftNotReady
		}
		if now := time.Now(); record.SendAt.After(now) {
			record.SendAt = now
			record.Updated = now
			return saveDraftRecord(record)
		}
		return nil
	})
	return record, err
}

func validDeliveryTransition(expected, next string) bool {
	switch expected {
	case "queued", "waiting":
		return next == "sending"
	case "sending":
		return next == "sent" || next == "failed" || next == "uncertain"
	}
	return false
}

// TransitionDraftRecord changes delivery state only. The caller MUST hold
// WithDraftLock across the complete send and its transitions.
func TransitionDraftRecord(email, id, expected, next, errorText string) (DraftRecord, error) {
	if !validDeliveryTransition(expected, next) {
		return DraftRecord{}, fmt.Errorf("invalid draft delivery transition")
	}
	return amendDraftRecord(email, id, func(r *DraftRecord) error {
		if r.State != expected {
			return ErrDraftNotReady
		}
		if next == "sending" && r.SendAt.After(time.Now()) {
			return ErrDraftNotReady
		}
		r.State = next
		r.Error = errorText
		r.Updated = time.Now()
		if next == "sent" && r.mayExistRemotely() {
			r.DeleteRemote = true
		}
		return nil
	})
}

// A free job lock proves no live local sender owns a persisted sending record.
// Never replay it: recover to explicit review, including after a receipt-write
// failure or process crash between provider acceptance and local persistence.
func recoverDraftDelivery(email, id string) (DraftRecord, error) {
	var record DraftRecord
	err := withDraftLocks(email, id, func() error {
		var err error
		record, err = LoadDraftRecord(email, id)
		if err != nil {
			return err
		}
		if record.State != "sending" {
			return nil
		}
		record.State = "uncertain"
		record.Error = draftDeliveryInterrupted
		record.Updated = time.Now()
		return saveDraftRecord(record)
	})
	return record, err
}
