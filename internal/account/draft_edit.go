package account

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/hacke-rc/poste/internal/mailbox"
)

// ErrDraftRowStale means the selected mailbox row no longer identifies any
// provider or local draft. Callers refresh; they never guess another draft.
var ErrDraftRowStale = errors.New("this draft row is out of date; Drafts refreshed, select it again")

func draftMatchesMessage(ref mailbox.DraftRef, folder string, message mailbox.Message) bool {
	if ref.ID == "" {
		return false
	}
	if message.RemoteID != "" {
		return ref.Provider == "microsoft" && ref.ID == message.RemoteID
	}
	if message.GmailID != "" {
		return ref.Provider == "gmail" && ref.ID == message.GmailID
	}
	return ref.Folder == folder && message.UID != 0 && message.Validity != 0 && ref.UID == message.UID && ref.Validity == message.Validity
}

func draftKeyMatches(ref mailbox.DraftRef, item mailbox.RemoteDraft) bool {
	return ref.Provider != "" && ref.Provider == item.Ref.Provider && ref.Key != "" && ref.Key == item.Ref.Key
}

// messageCarriesOperation recognizes the provider copy written by one journaled
// draft operation, whose Message-ID is derived from the operation.
func messageCarriesOperation(message mailbox.Message, operation string) bool {
	return strings.Trim(message.MessageID, "<>") == operation+"@poste.local"
}

func draftOperationMatches(message mailbox.Message, item mailbox.RemoteDraft) bool {
	return item.Operation != "" && messageCarriesOperation(message, item.Operation)
}

// shownAs reports whether the mailbox row is this record's provider copy,
// either the synced one or the one a journaled write is producing.
func (r DraftRecord) shownAs(folder string, message mailbox.Message) bool {
	if draftMatchesMessage(r.Remote, folder, message) {
		return true
	}
	return r.Pending != nil && (draftMatchesMessage(r.Pending.Ref, folder, message) || messageCarriesOperation(message, r.Pending.Operation))
}

func (r DraftRecord) hasRemoteKey(item mailbox.RemoteDraft) bool {
	return draftKeyMatches(r.Remote, item) || r.Pending != nil && draftKeyMatches(r.Pending.Ref, item)
}

// DraftForMessage prefers the local editable record, which may contain newer
// saved text than an in-flight provider copy. Never reconstruct from Letter.Body:
// that is display text and can contain the empty-message placeholder.
func DraftForMessage(email, folder string, message mailbox.Message, service mailbox.Service) (DraftRecord, error) {
	if message.Source != nil {
		return DraftRecord{}, fmt.Errorf("resolve the native draft account before editing")
	}
	records, err := DraftRecords(email)
	if err != nil {
		return DraftRecord{}, err
	}
	for _, record := range records {
		if record.State == DraftStateDraft && record.shownAs(folder, message) {
			return record, nil
		}
	}
	provider, ok := mailbox.As[mailbox.DraftService](service)
	if !ok {
		return DraftRecord{}, mailbox.ErrDraftUnsupported
	}
	remote, err := provider.ListDrafts()
	if err != nil {
		return DraftRecord{}, err
	}
	for _, item := range remote {
		if !draftMatchesMessage(item.Ref, folder, message) && !draftOperationMatches(message, item) {
			continue
		}
		full, err := provider.LoadDraft(item.Ref)
		if err != nil {
			return DraftRecord{}, err
		}
		// A replaced provider copy can still identify a newer local record by key.
		for _, record := range records {
			if record.State == DraftStateDraft && record.hasRemoteKey(item) {
				return reconcileDraftRecord(email, record, full)
			}
		}
		return importDraftRecord(email, full, false)
	}
	return DraftRecord{}, ErrDraftRowStale
}

func reconcileDraftRecord(email string, local DraftRecord, remote mailbox.RemoteDraft) (DraftRecord, error) {
	var current DraftRecord
	err := withDraftStorageLock(email, local.ID, func() error {
		var err error
		current, err = LoadDraftRecord(email, local.ID)
		if err != nil {
			return err
		}
		if current.Generation != local.Generation || current.State != DraftStateDraft || current.SyncState == DraftSyncConflict {
			return nil
		}
		if current.SyncState == DraftSyncSynced {
			current.SyncError = ""
			if mailbox.DraftFingerprint(current.Draft) != mailbox.DraftFingerprint(remote.Draft) {
				current.Draft = remote.Draft
				current.RemoteGeneration++
				current.Generation++
				current.Updated = remote.Updated
				current.Warning = remote.Warning
			}
		}
		current.Remote = remote.Ref
		if current.Pending != nil && draftKeyMatches(current.Pending.Ref, remote) {
			current.Pending.Ref = remote.Ref
		}
		return saveDraftRecord(current)
	})
	if err != nil {
		return DraftRecord{}, err
	}
	return current, nil
}

func importDraftRecord(email string, full mailbox.RemoteDraft, conflict bool) (DraftRecord, error) {
	identity := full.Ref.Provider + ":" + full.Ref.Key
	if conflict {
		identity += "/conflict/" + full.Ref.Revision
	}
	hash := sha256.Sum256([]byte(identity))
	id := hex.EncodeToString(hash[:16])
	var record DraftRecord
	err := withDraftStorageLock(email, id, func() error {
		current, err := LoadDraftRecord(email, id)
		if err == nil {
			record = current
			return nil
		}
		if !os.IsNotExist(err) {
			return err
		}
		record = DraftRecord{
			ID:         id,
			Email:      email,
			Draft:      full.Draft,
			Remote:     full.Ref,
			State:      DraftStateDraft,
			SyncState:  DraftSyncSynced,
			Updated:    full.Updated,
			Generation: 1,
			Warning:    full.Warning,
		}
		if conflict {
			record.SyncError = draftConflictCopyNotice
		}
		return saveDraftRecord(record)
	})
	return record, err
}
