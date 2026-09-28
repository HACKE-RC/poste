package account

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strings"

	"poste/internal/mailbox"
)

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

func draftOperationMatches(message mailbox.Message, item mailbox.RemoteDraft) bool {
	return item.Operation != "" && strings.Trim(message.MessageID, "<>") == item.Operation+"@poste.local"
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
		if record.State != "draft" {
			continue
		}
		matches := draftMatchesMessage(record.Remote, folder, message)
		if record.Pending != nil {
			matches = matches || draftMatchesMessage(record.Pending.Ref, folder, message) || strings.Trim(message.MessageID, "<>") == record.Pending.Operation+"@poste.local"
		}
		if matches {
			return record, nil
		}
	}
	provider, ok := service.(mailbox.DraftService)
	if !ok {
		return DraftRecord{}, mailbox.ErrDraftUnsupported
	}
	remote, err := provider.ListDrafts()
	if err != nil {
		return DraftRecord{}, err
	}
	selected := func(item mailbox.RemoteDraft) bool {
		return draftMatchesMessage(item.Ref, folder, message) || draftOperationMatches(message, item)
	}
	for _, item := range remote {
		if !selected(item) {
			continue
		}
		// A replaced provider copy can still identify a newer local record by key.
		for _, record := range records {
			if record.State != "draft" {
				continue
			}
			if draftKeyMatches(record.Remote, item) || record.Pending != nil && draftKeyMatches(record.Pending.Ref, item) {
				full, e := provider.LoadDraft(item.Ref)
				if e != nil {
					return DraftRecord{}, e
				}
				return reconcileDraftRecord(email, record, full)
			}
		}
		full, err := provider.LoadDraft(item.Ref)
		if err != nil {
			return DraftRecord{}, err
		}
		return importDraftRecord(email, full, false)
	}
	// The mailbox row may be a cached predecessor removed by a copy-on-write
	// provider upload. Stable Poste keys let us recover the current row.
	for _, item := range remote {
		for _, record := range records {
			if record.State != "draft" || (!draftKeyMatches(record.Remote, item) && (record.Pending == nil || !draftKeyMatches(record.Pending.Ref, item))) {
				continue
			}
			full, e := provider.LoadDraft(item.Ref)
			if e != nil {
				return DraftRecord{}, e
			}
			return reconcileDraftRecord(email, record, full)
		}
	}
	return DraftRecord{}, fmt.Errorf("draft is no longer in this mailbox; open Drafts with d to find its latest saved copy")
}

func reconcileDraftRecord(email string, local DraftRecord, remote mailbox.RemoteDraft) (DraftRecord, error) {
	var out DraftRecord
	err := withDraftStorageLock(email, local.ID, func() error {
		current, err := LoadDraftRecord(email, local.ID)
		if err != nil {
			return err
		}
		if current.Generation != local.Generation || current.State != "draft" {
			out = current
			return nil
		}
		if current.SyncState == "conflict" {
			out = current
			return nil
		}
		if current.SyncState == "synced" && mailbox.DraftFingerprint(current.Draft) != mailbox.DraftFingerprint(remote.Draft) {
			current.Draft = remote.Draft
			current.RemoteGeneration++
			current.Generation++
			current.Updated = remote.Updated
			current.Warning = remote.Warning
		}
		current.Remote = remote.Ref
		if current.Pending != nil && draftKeyMatches(current.Pending.Ref, remote) {
			current.Pending.Ref = remote.Ref
		}
		if current.SyncState == "synced" {
			current.SyncError = ""
		}
		if err := saveDraftRecord(current); err != nil {
			return err
		}
		out = current
		return nil
	})
	return out, err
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
		record = DraftRecord{ID: id, Email: email, Draft: full.Draft, Remote: full.Ref, State: "draft", SyncState: "synced", Updated: full.Updated, Generation: 1, Warning: full.Warning}
		if conflict {
			record.SyncError = "Remote version preserved separately; your local draft has a conflict"
		}
		return saveDraftRecord(record)
	})
	return record, err
}
