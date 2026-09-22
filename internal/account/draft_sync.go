package account

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gofrs/flock"
	"poste/internal/mailbox"
)

var ErrDraftBusy = errors.New("draft is being processed by another Poste process")

func draftLock(email, id, suffix string, wait bool, fn func() error) error {
	name, err := recordName(email, id)
	if err != nil {
		return err
	}
	d, err := dir()
	if err != nil {
		return err
	}
	if err = os.MkdirAll(d, 0700); err != nil {
		return err
	}
	lock := flock.New(filepath.Join(d, name+suffix))
	if wait {
		if err = lock.Lock(); err != nil {
			return err
		}
	} else {
		ok, e := lock.TryLock()
		if e != nil {
			return e
		}
		if !ok {
			return ErrDraftBusy
		}
	}
	defer lock.Unlock()
	return fn()
}

// WithDraftLock serializes network work and explicit sending across processes.
// Load/SaveDraftRecord remain safe inside fn; they use a separate short lock.
func WithDraftLock(email, id string, fn func() error) error {
	return draftLock(email, id, ".job-lock", false, fn)
}
func withDraftStorageLock(email, id string, fn func() error) error {
	return draftLock(email, id, ".record-lock", true, fn)
}

func removeDraftRecord(email, id string) error {
	name, err := recordName(email, id)
	if err != nil {
		return err
	}
	d, err := dir()
	if err != nil {
		return err
	}
	if err = os.Remove(filepath.Join(d, name)); err != nil && !os.IsNotExist(err) {
		return err
	}
	f, err := os.Open(d)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func MarkDraftRemoteDelete(email, id string) error {
	return withDraftStorageLock(email, id, func() error {
		r, err := LoadDraftRecord(email, id)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if r.Remote.ID == "" && r.Pending == nil {
			if r.State == "sent" {
				return nil
			}
			return removeDraftRecord(email, id)
		}
		r.DeleteRemote = true
		if r.State != "sent" {
			r.State = "deleted"
		}
		r.Updated = time.Now()
		return saveDraftRecord(r)
	})
}

// SyncDraft uploads one immutable local snapshot, then merges the result into
// the latest local generation. Typing during slow I/O never gets overwritten.
func SyncDraft(service mailbox.Service, email, id string) error {
	s, ok := service.(mailbox.DraftService)
	if !ok {
		return mailbox.ErrDraftUnsupported
	}
	return WithDraftLock(email, id, func() error {
		var r DraftRecord
		err := withDraftStorageLock(email, id, func() error {
			var e error
			r, e = LoadDraftRecord(email, id)
			if e != nil {
				return e
			}
			if r.DeleteRemote || r.State != "draft" || r.SyncState == "conflict" || r.SyncState == "synced" {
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
			stored.SyncState = "syncing"
			return saveDraftRecord(stored)
		})
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if r.DeleteRemote {
			return syncDraftDelete(s, r)
		}
		if r.State != "draft" || r.SyncState == "conflict" || r.SyncState == "synced" {
			return nil
		}
		result, sendErr := s.SaveDraft(*r.Pending)
		commitErr := withDraftStorageLock(email, id, func() error {
			current, e := LoadDraftRecord(email, id)
			if e != nil {
				return e
			}
			if sendErr != nil {
				current.SyncError = sendErr.Error()
				if errors.Is(sendErr, mailbox.ErrDraftConflict) || errors.Is(sendErr, mailbox.ErrDraftGone) {
					current.SyncState = "conflict"
				} else {
					current.SyncState = "pending"
				}
				if !r.Pending.Retry && !errors.Is(sendErr, mailbox.ErrDraftUncertain) && result.Ref.ID == "" && current.SyncState != "conflict" {
					current.Pending = nil
				}
				return saveDraftRecord(current)
			}
			current.Remote = result.Ref
			current.Pending = nil
			current.SyncError = ""
			if mailbox.DraftFingerprint(current.Draft) == mailbox.DraftFingerprint(r.Pending.Draft) {
				current.SyncState = "synced"
			} else {
				current.SyncState = "pending"
			}
			return saveDraftRecord(current)
		})
		if commitErr != nil {
			return commitErr
		}
		return sendErr
	})
}

func syncDraftDelete(s mailbox.DraftService, r DraftRecord) error {
	// An in-flight create must be reconciled first, or it could reappear after
	// discard. Retry never creates a missing draft.
	ref := r.Remote
	if r.Pending != nil {
		pending := *r.Pending
		pending.Retry = true
		result, err := s.SaveDraft(pending)
		if err != nil {
			return recordDraftSyncError(r, err)
		}
		ref = result.Ref
		if err = withDraftStorageLock(r.Email, r.ID, func() error {
			latest, e := LoadDraftRecord(r.Email, r.ID)
			if e != nil {
				return e
			}
			latest.Remote = ref
			latest.Pending = nil
			return saveDraftRecord(latest)
		}); err != nil {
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
		if current.State == "sent" {
			current.Remote = mailbox.DraftRef{}
			current.Pending = nil
			current.DeleteRemote = false
			current.SyncState = "synced"
			current.SyncError = ""
			return saveDraftRecord(current)
		}
		return removeDraftRecord(r.Email, r.ID)
	})
}

func recordDraftSyncError(r DraftRecord, problem error) error {
	err := withDraftStorageLock(r.Email, r.ID, func() error {
		current, e := LoadDraftRecord(r.Email, r.ID)
		if e != nil {
			return e
		}
		current.SyncError = problem.Error()
		if errors.Is(problem, mailbox.ErrDraftConflict) {
			current.SyncState = "conflict"
		}
		return saveDraftRecord(current)
	})
	if err != nil {
		return err
	}
	return problem
}

// SyncDrafts performs durable pending work and discovers drafts created elsewhere.
// The caller opts into network work; local records remain available offline.
func SyncDrafts(service mailbox.Service, email string) error {
	s, ok := service.(mailbox.DraftService)
	if !ok {
		return mailbox.ErrDraftUnsupported
	}
	records, err := DraftRecords(email)
	if err != nil {
		return err
	}
	var problems []error
	for _, r := range records {
		if r.DeleteRemote || r.State == "draft" && r.SyncState != "conflict" && r.SyncState != "synced" {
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
	byKey := map[string]DraftRecord{}
	for _, r := range records {
		if r.Remote.Key != "" {
			key := r.Remote.Provider + ":" + r.Remote.Key
			old, exists := byKey[key]
			if !exists || old.SyncState != "conflict" {
				byKey[key] = r
			}
		}
		if r.Pending != nil && r.SyncState != "conflict" {
			byKey["pending:"+r.Pending.Key] = r
		}
	}
	for _, item := range remote {
		key := item.Ref.Provider + ":" + item.Ref.Key
		local, known := byKey[key]
		if _, pending := byKey["pending:"+item.Ref.Key]; pending {
			continue
		}
		if known && (local.DeleteRemote || local.State != "draft" || local.Remote.Revision == item.Ref.Revision && local.SyncState != "conflict") {
			continue
		}
		full, e := s.LoadDraft(item.Ref)
		if e != nil {
			problems = append(problems, e)
			continue
		}
		if known && local.SyncState == "synced" {
			e = WithDraftLock(email, local.ID, func() error {
				return withDraftStorageLock(email, local.ID, func() error {
					latest, e := LoadDraftRecord(email, local.ID)
					if e != nil {
						return e
					}
					if latest.Generation != local.Generation || latest.Remote.Revision != local.Remote.Revision || latest.SyncState != "synced" || latest.State != "draft" {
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
			})
		} else {
			identity := key
			if known {
				identity += "/conflict/" + full.Ref.Revision
			}
			hash := sha256.Sum256([]byte(identity))
			id := hex.EncodeToString(hash[:16])
			e = withDraftStorageLock(email, id, func() error {
				if _, e := LoadDraftRecord(email, id); e == nil {
					return nil
				} else if !os.IsNotExist(e) {
					return e
				}
				r := DraftRecord{ID: id, Email: email, Draft: full.Draft, Remote: full.Ref, State: "draft", SyncState: "synced", Updated: full.Updated, Generation: 1, Warning: full.Warning}
				if known {
					r.SyncError = "Remote version preserved separately; your local draft has a conflict"
				}
				return saveDraftRecord(r)
			})
		}
		if e != nil {
			problems = append(problems, e)
		}
	}
	return errors.Join(problems...)
}

// KeepDraftAsCopy resolves a conflict without touching the remote version. The
// local body becomes a new independent remote draft on its next synchronization.
func KeepDraftAsCopy(email, id string) error {
	return WithDraftLock(email, id, func() error {
		return withDraftStorageLock(email, id, func() error {
			r, err := LoadDraftRecord(email, id)
			if err != nil {
				return err
			}
			if r.State != "draft" || r.DeleteRemote {
				return fmt.Errorf("only editable drafts can be kept as copies")
			}
			r.Remote = mailbox.DraftRef{Key: NewDraftID()}
			r.Pending = nil
			r.SyncState = "pending"
			r.SyncError = ""
			r.Generation++
			return saveDraftRecord(r)
		})
	})
}

func DraftSyncNotice(r DraftRecord) string {
	if r.DeleteRemote {
		return "remote deletion pending"
	}
	if r.SyncError != "" {
		return r.SyncState + ": " + r.SyncError
	}
	if strings.TrimSpace(r.SyncState) == "" {
		return "local"
	}
	return r.SyncState
}
