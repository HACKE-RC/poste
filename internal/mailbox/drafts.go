package mailbox

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"
)

var (
	ErrDraftUnsupported = errors.New("provider does not support synchronized drafts")
	ErrDraftConflict    = errors.New("draft changed remotely; local changes were kept as a conflict")
	ErrDraftGone        = errors.New("remote draft no longer exists")
	ErrDraftUncertain   = errors.New("draft write may have succeeded; waiting to reconcile its operation ID")
	// ErrDraftOperationMissing accompanies ErrDraftUncertain when the provider
	// answered the operation lookup and found no copy. Callers may treat the
	// write as never applied only after proving no other copy carries its key.
	ErrDraftOperationMissing = errors.New("draft operation was not found in the provider")
)

// DraftRef identifies a particular provider revision. Key survives copy-on-write
// replacements; ID is never inferred from a subject, recipient or thread.
type DraftRef struct {
	Provider, ID, Folder, Key, Revision string
	UID, Validity                       uint32
}

type RemoteDraft struct {
	Ref       DraftRef
	Draft     Draft
	Updated   time.Time
	Operation string
	Warning   string
}

// DraftWrite is journaled before network I/O. Retry forbids a second create
// unless the original operation can be found; uncertain POST/APPEND is not replayed.
type DraftWrite struct {
	Ref            DraftRef
	Draft          Draft
	Key, Operation string
	Retry          bool
}

type DraftService interface {
	ListDrafts() ([]RemoteDraft, error)
	LoadDraft(DraftRef) (RemoteDraft, error)
	SaveDraft(DraftWrite) (RemoteDraft, error)
	DeleteDraft(DraftRef) error
}

func DraftFingerprint(d Draft) string {
	b, _ := json.Marshal(d)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func draftService(s Service) (DraftService, error) {
	if d, ok := s.(DraftService); ok {
		return d, nil
	}
	return nil, ErrDraftUnsupported
}

func (c *Cached) ListDrafts() ([]RemoteDraft, error) {
	s, e := draftService(c.Service)
	if e != nil {
		return nil, e
	}
	return s.ListDrafts()
}
func (c *Cached) LoadDraft(r DraftRef) (RemoteDraft, error) {
	s, e := draftService(c.Service)
	if e != nil {
		return RemoteDraft{}, e
	}
	return s.LoadDraft(r)
}
func (c *Cached) SaveDraft(w DraftWrite) (RemoteDraft, error) {
	s, e := draftService(c.Service)
	if e != nil {
		return RemoteDraft{}, e
	}
	return s.SaveDraft(w)
}
func (c *Cached) DeleteDraft(r DraftRef) error {
	s, e := draftService(c.Service)
	if e != nil {
		return e
	}
	return s.DeleteDraft(r)
}
func (p *Persistent) ListDrafts() ([]RemoteDraft, error) {
	s, e := draftService(p.Service)
	if e != nil {
		return nil, e
	}
	return s.ListDrafts()
}
func (p *Persistent) LoadDraft(r DraftRef) (RemoteDraft, error) {
	s, e := draftService(p.Service)
	if e != nil {
		return RemoteDraft{}, e
	}
	return s.LoadDraft(r)
}
func (p *Persistent) SaveDraft(w DraftWrite) (RemoteDraft, error) {
	s, e := draftService(p.Service)
	if e != nil {
		return RemoteDraft{}, e
	}
	return s.SaveDraft(w)
}
func (p *Persistent) DeleteDraft(r DraftRef) error {
	s, e := draftService(p.Service)
	if e != nil {
		return e
	}
	return s.DeleteDraft(r)
}
