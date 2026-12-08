package account

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/hacke-rc/poste/internal/mailbox"
)

var ErrDraftBusy = errors.New("draft is being processed by another Poste process")

// WithDraftLock serializes network work and explicit sending across processes.
// Load/SaveDraftRecord remain safe inside fn; they use a separate short lock.
func WithDraftLock(email, id string, fn func() error) error {
	name, err := recordName(email, id)
	if err != nil {
		return err
	}
	return withFileLock(name+".job-lock", lockNow, ErrDraftBusy, fn)
}

// withDraftStorageLock is only ever held around local file work, so it waits
// for the lock instead of reporting it busy.
func withDraftStorageLock(email, id string, fn func() error) error {
	name, err := recordName(email, id)
	if err != nil {
		return err
	}
	return withFileLock(name+".record-lock", lockWait, nil, fn)
}

// withDraftLocks takes the job lock, then the storage lock.
func withDraftLocks(email, id string, fn func() error) error {
	return WithDraftLock(email, id, func() error {
		return withDraftStorageLock(email, id, fn)
	})
}

func removeDraftRecord(email, id string) error {
	name, err := recordName(email, id)
	if err != nil {
		return err
	}
	return removeDurable(name)
}

// SyncDraft drains saved generations under one provider-job lock. A manual save
// during an older upload is not a new job: the active job must catch up before
// releasing its claim. Local record locks remain brief so typing never blocks.
func SyncDraft(service mailbox.Service, email, id string) error {
	s, ok := mailbox.As[mailbox.DraftService](service)
	if !ok {
		return mailbox.ErrDraftUnsupported
	}
	return WithDraftLock(email, id, func() error {
		for {
			r, err := journalDraftWrite(email, id)
			if os.IsNotExist(err) {
				return nil
			}
			if err != nil {
				return err
			}
			if r.DeleteRemote {
				return syncDraftDelete(s, r)
			}
			if !r.awaitsUpload() {
				return nil
			}
			sent := *r.Pending
			result, sendErr := s.SaveDraft(sent)
			neverLanded := false
			if errors.Is(sendErr, mailbox.ErrDraftOperationMissing) {
				neverLanded, _ = draftWriteNeverLanded(s, sent)
			}
			switch {
			case neverLanded:
				if err := forgetDraftWrite(email, id); err != nil {
					return err
				}
			case sendErr != nil:
				if err := recordDraftWriteFailure(email, id, sent, result.Ref, sendErr); err != nil {
					return err
				}
				return sendErr
			default:
				caughtUp, err := recordDraftWriteSuccess(email, id, sent, result.Ref)
				if err != nil || caughtUp {
					return err
				}
			}
		}
	})
}

// journalDraftWrite loads the record and, when its text still has to reach the
// provider, journals the write to send. The returned record carries that write
// in Pending; a record that needs no upload is returned as stored.
func journalDraftWrite(email, id string) (DraftRecord, error) {
	var r DraftRecord
	err := withDraftStorageLock(email, id, func() error {
		var err error
		r, err = LoadDraftRecord(email, id)
		if err != nil {
			return err
		}
		if r.DeleteRemote || !r.awaitsUpload() {
			return nil
		}
		if r.Pending == nil {
			key := r.Remote.Key
			if key == "" {
				key = r.ID
			}
			r.Pending = &mailbox.DraftWrite{Ref: r.Remote, Draft: r.Draft, Key: key, Operation: NewDraftID()}
		}
		// Save a copy marked retry before making the first network write.
		journal := *r.Pending
		journal.Retry = true
		stored := r
		stored.Pending = &journal
		stored.SyncState = DraftSyncSyncing
		return saveDraftRecord(stored)
	})
	return r, err
}

// forgetDraftWrite drops a journal the provider never received, so the next
// pass journals a fresh operation instead of waiting forever for this one.
func forgetDraftWrite(email, id string) error {
	_, err := amendDraftRecord(email, id, func(current *DraftRecord) error {
		current.Pending = nil
		current.SyncState = DraftSyncPending
		current.SyncError = ""
		return nil
	})
	return err
}

// recordDraftWriteFailure keeps the journal whenever the write may have
// reached the provider: it was already a retry, its outcome is uncertain, the
// provider returned a reference, or the draft is now in conflict.
func recordDraftWriteFailure(email, id string, sent mailbox.DraftWrite, ref mailbox.DraftRef, sendErr error) error {
	_, err := amendDraftRecord(email, id, func(current *DraftRecord) error {
		current.SyncError = sendErr.Error()
		conflict := errors.Is(sendErr, mailbox.ErrDraftConflict) || errors.Is(sendErr, mailbox.ErrDraftGone)
		if conflict {
			current.SyncState = DraftSyncConflict
		} else {
			current.SyncState = DraftSyncPending
		}
		if !sent.Retry && !errors.Is(sendErr, mailbox.ErrDraftUncertain) && ref.ID == "" && !conflict {
			current.Pending = nil
		}
		return nil
	})
	return err
}

// recordDraftWriteSuccess reports whether the provider copy now matches the
// stored text. A save made during the upload leaves the record pending.
func recordDraftWriteSuccess(email, id string, sent mailbox.DraftWrite, ref mailbox.DraftRef) (bool, error) {
	caughtUp := false
	_, err := amendDraftRecord(email, id, func(current *DraftRecord) error {
		current.Remote = ref
		current.Pending = nil
		current.SyncError = ""
		caughtUp = !current.DeleteRemote && mailbox.DraftFingerprint(current.Draft) == mailbox.DraftFingerprint(sent.Draft)
		if caughtUp {
			current.SyncState = DraftSyncSynced
		} else {
			current.SyncState = DraftSyncPending
		}
		return nil
	})
	return caughtUp, err
}

func syncDraftDelete(s mailbox.DraftService, r DraftRecord) error {
	ref := r.Remote
	if r.Pending != nil {
		var err error
		ref, err = settleDraftWrite(s, r)
		if err != nil {
			return err
		}
	}
	if ref.ID != "" {
		if err := s.DeleteDraft(ref); err != nil {
			return recordDraftSyncError(r, err)
		}
	}
	return withDraftStorageLock(r.Email, r.ID, func() error {
		current, err := LoadDraftRecord(r.Email, r.ID)
		if err != nil {
			return err
		}
		if current.State == DraftStateSent {
			current.Remote = mailbox.DraftRef{}
			current.Pending = nil
			current.DeleteRemote = false
			current.SyncState = DraftSyncSynced
			current.SyncError = ""
			return saveDraftRecord(current)
		}
		return removeDraftRecord(r.Email, r.ID)
	})
}

// settleDraftWrite reconciles an in-flight create before the draft is deleted,
// or it could reappear after discard. Retry never creates a missing draft. It
// returns the provider copy that is left to delete.
func settleDraftWrite(s mailbox.DraftService, r DraftRecord) (mailbox.DraftRef, error) {
	ref := r.Remote
	pending := *r.Pending
	pending.Retry = true
	result, err := s.SaveDraft(pending)
	switch {
	case err == nil:
		ref = result.Ref
	case errors.Is(err, mailbox.ErrDraftOperationMissing):
		// The replacement never landed: deleting the copy it would have
		// replaced removes every provider version of this draft.
		never, e := draftWriteNeverLanded(s, pending)
		if e != nil {
			return ref, recordDraftSyncError(r, e)
		}
		if !never {
			return ref, recordDraftSyncError(r, err)
		}
	default:
		return ref, recordDraftSyncError(r, err)
	}
	_, err = amendDraftRecord(r.Email, r.ID, func(latest *DraftRecord) error {
		latest.Remote = ref
		latest.Pending = nil
		return nil
	})
	return ref, err
}

// draftWriteNeverLanded proves an uncertain journal was not applied: the
// provider already answered that its operation is absent, and no draft carries
// this draft's stable key except the revision the write was replacing.
func draftWriteNeverLanded(s mailbox.DraftService, w mailbox.DraftWrite) (bool, error) {
	remote, err := s.ListDrafts()
	if err != nil {
		return false, err
	}
	for _, item := range remote {
		if item.Ref.Key == w.Key && item.Ref.ID != w.Ref.ID {
			return false, nil
		}
	}
	return true, nil
}

func recordDraftSyncError(r DraftRecord, problem error) error {
	_, err := amendDraftRecord(r.Email, r.ID, func(current *DraftRecord) error {
		current.SyncError = problem.Error()
		if errors.Is(problem, mailbox.ErrDraftConflict) {
			current.SyncState = DraftSyncConflict
		}
		return nil
	})
	if err != nil {
		return err
	}
	return problem
}

// SyncDrafts performs durable pending work and discovers drafts created elsewhere.
// The caller opts into network work; local records remain available offline.
func SyncDrafts(service mailbox.Service, email string) error {
	s, ok := mailbox.As[mailbox.DraftService](service)
	if !ok {
		return mailbox.ErrDraftUnsupported
	}
	records, err := DraftRecords(email)
	if err != nil {
		return err
	}
	var problems []error
	for _, r := range records {
		if r.DeleteRemote || r.awaitsUpload() {
			if e := SyncDraft(service, email, r.ID); e != nil && !errors.Is(e, ErrDraftBusy) {
				problems = append(problems, e)
			}
		}
	}
	remote, err := s.ListDrafts()
	if err != nil {
		return errors.Join(append(problems, err)...)
	}
	records, err = DraftRecords(email)
	if err != nil {
		return err
	}
	local := indexLocalDrafts(records)
	for _, item := range remote {
		if err := local.pull(s, email, item); err != nil {
			problems = append(problems, err)
		}
	}
	return errors.Join(problems...)
}

// localDrafts answers how a provider draft relates to the local records.
type localDrafts struct {
	// byRemoteKey holds the first record without a conflict per provider key.
	byRemoteKey map[string]DraftRecord
	// conflicted holds provider keys whose local record is in conflict.
	conflicted map[string]bool
	// uploading holds stable keys of journaled writes; the provider copy of
	// such a draft is this process's own work in progress.
	uploading map[string]bool
}

func remoteDraftKey(ref mailbox.DraftRef) string {
	return ref.Provider + ":" + ref.Key
}

func indexLocalDrafts(records []DraftRecord) localDrafts {
	local := localDrafts{
		byRemoteKey: map[string]DraftRecord{},
		conflicted:  map[string]bool{},
		uploading:   map[string]bool{},
	}
	for _, r := range records {
		conflict := r.SyncState == DraftSyncConflict
		if r.Remote.Key != "" {
			key := remoteDraftKey(r.Remote)
			if conflict {
				local.conflicted[key] = true
			} else if _, exists := local.byRemoteKey[key]; !exists {
				local.byRemoteKey[key] = r
			}
		}
		if r.Pending != nil && !conflict {
			local.uploading[r.Pending.Key] = true
		}
	}
	return local
}

// pull brings one provider draft into local storage, unless a local record
// already accounts for it. A provider revision newer than a synced record
// replaces its text; anything else is imported as its own record.
func (local localDrafts) pull(s mailbox.DraftService, email string, item mailbox.RemoteDraft) error {
	if local.uploading[item.Ref.Key] {
		return nil
	}
	key := remoteDraftKey(item.Ref)
	record, known := local.byRemoteKey[key]
	if known && (record.DeleteRemote || record.State != DraftStateDraft || record.Remote.Revision == item.Ref.Revision) {
		return nil
	}
	full, err := s.LoadDraft(item.Ref)
	if err != nil {
		return err
	}
	if known && record.SyncState == DraftSyncSynced {
		return adoptRemoteRevision(email, record, full)
	}
	_, err = importDraftRecord(email, full, local.conflicted[key])
	return err
}

// adoptRemoteRevision replaces the text of a synced record, provided nothing
// changed it since seen was listed.
func adoptRemoteRevision(email string, seen DraftRecord, full mailbox.RemoteDraft) error {
	return withDraftLocks(email, seen.ID, func() error {
		latest, err := LoadDraftRecord(email, seen.ID)
		if err != nil {
			return err
		}
		unchanged := latest.Generation == seen.Generation && latest.Remote.Revision == seen.Remote.Revision
		if !unchanged || latest.SyncState != DraftSyncSynced || latest.State != DraftStateDraft {
			return nil
		}
		latest.Draft = full.Draft
		latest.Remote = full.Ref
		latest.RemoteGeneration++
		latest.Warning = full.Warning
		latest.Updated = full.Updated
		latest.Generation++
		return saveDraftRecord(latest)
	})
}

// KeepDraftAsCopy resolves a conflict without touching the remote version. The
// local body becomes a new independent remote draft on its next synchronization.
func KeepDraftAsCopy(email, id string) error {
	return WithDraftLock(email, id, func() error {
		_, err := amendDraftRecord(email, id, func(r *DraftRecord) error {
			if r.State != DraftStateDraft || r.DeleteRemote {
				return fmt.Errorf("only editable drafts can be kept as copies")
			}
			r.Remote = mailbox.DraftRef{Key: NewDraftID()}
			r.Pending = nil
			r.SyncState = DraftSyncPending
			r.SyncError = ""
			r.RemoteGeneration = 0
			r.Generation++
			return nil
		})
		return err
	})
}

func DraftSyncNotice(r DraftRecord) string {
	if r.DeleteRemote {
		return "remote deletion pending"
	}
	if r.SyncError != "" {
		return string(r.SyncState) + ": " + r.SyncError
	}
	if strings.TrimSpace(string(r.SyncState)) == "" {
		return "local"
	}
	return string(r.SyncState)
}
