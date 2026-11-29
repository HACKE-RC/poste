package mailbox

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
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

const htmlDraftWarning = "HTML draft converted to plain text; original formatting is not preserved when saved"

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

// draftRevisionChanged reports whether current is anything but the exact
// revision ref names. A reference without a revision authorizes nothing.
func draftRevisionChanged(ref DraftRef, current RemoteDraft) bool {
	return ref.Revision == "" || current.Ref.Revision != ref.Revision
}

func DraftFingerprint(d Draft) string {
	h := sha256.New()
	var lenBuf [8]byte
	writeLen := func(n int) {
		binary.LittleEndian.PutUint64(lenBuf[:], uint64(n))
		_, _ = h.Write(lenBuf[:])
	}
	writeString := func(s string) {
		writeLen(len(s))
		_, _ = io.WriteString(h, s)
	}
	writeString(d.To)
	writeString(d.CC)
	writeString(d.BCC)
	writeString(d.Subject)
	writeString(d.Body)
	writeString(d.InReplyTo)
	writeString(d.ReplyTo)
	writeLen(len(d.Attachments))
	for _, a := range d.Attachments {
		writeString(a.Name)
		writeString(a.ContentID)
		writeString(a.ContentType)
		writeLen(len(a.Data))
		_, _ = h.Write(a.Data)
	}
	var sum [sha256.Size]byte
	return hex.EncodeToString(h.Sum(sum[:0]))
}
