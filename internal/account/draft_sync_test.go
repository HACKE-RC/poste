package account

import (
	"errors"
	"fmt"
	"net"
	"os"
	"testing"
	"time"

	"github.com/hacke-rc/poste/internal/mailbox"
)

type draftSyncFixture struct {
	mailbox.Service
	remote  []mailbox.RemoteDraft
	save    func(mailbox.DraftWrite) (mailbox.RemoteDraft, error)
	deleted []mailbox.DraftRef
}

func (f *draftSyncFixture) ListDrafts() ([]mailbox.RemoteDraft, error) { return f.remote, nil }
func (f *draftSyncFixture) LoadDraft(ref mailbox.DraftRef) (mailbox.RemoteDraft, error) {
	for _, r := range f.remote {
		if r.Ref.ID == ref.ID {
			return r, nil
		}
	}
	return mailbox.RemoteDraft{}, mailbox.ErrDraftGone
}
func (f *draftSyncFixture) SaveDraft(w mailbox.DraftWrite) (mailbox.RemoteDraft, error) {
	return f.save(w)
}
func (f *draftSyncFixture) DeleteDraft(r mailbox.DraftRef) error {
	f.deleted = append(f.deleted, r)
	return nil
}

func TestDraftSyncRetainsTypingDuringUploadAndSendMetadata(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	r := DraftRecord{ID: NewDraftID(), Email: "one@example.com", State: DraftStateDraft, Draft: mailbox.Draft{Body: "first"}}
	if err := SaveDraftRecord(r); err != nil {
		t.Fatal(err)
	}
	service := &draftSyncFixture{}
	var uploaded mailbox.Draft
	service.save = func(w mailbox.DraftWrite) (mailbox.RemoteDraft, error) {
		uploaded = w.Draft
		newer := r
		newer.Draft.Body = "typed during upload"
		if err := SaveDraftRecord(newer); err != nil {
			t.Fatal(err)
		}
		return mailbox.RemoteDraft{Ref: mailbox.DraftRef{Provider: "gmail", ID: "42", Key: w.Key, Revision: "42"}, Draft: w.Draft}, nil
	}
	if err := SyncDraft(service, r.Email, r.ID); err != nil {
		t.Fatal(err)
	}
	current, err := LoadDraftRecord(r.Email, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if current.Draft.Body != "typed during upload" || uploaded.Body != "typed during upload" || current.SyncState != DraftSyncSynced || current.Remote.ID != "42" {
		t.Fatalf("sync failed to preserve and upload the latest generation: %+v", current)
	}
	current.State = DraftStateQueued
	current.SendAt = time.Now().Add(time.Minute)
	if err = SaveDraftRecord(DraftRecord{ID: current.ID, Email: current.Email, State: current.State, SendAt: current.SendAt, Draft: current.Draft}); err != nil {
		t.Fatal(err)
	}
	queued, err := LoadDraftRecord(r.Email, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if queued.Remote.ID != "42" || queued.SendAt.IsZero() {
		t.Fatal("queueing lost provider identity or send deadline")
	}
	if err = DeleteDraftRecord(r.Email, r.ID); err != nil {
		t.Fatal(err)
	}
	if err = SyncDraft(service, r.Email, r.ID); err != nil {
		t.Fatal(err)
	}
	if len(service.deleted) != 1 || service.deleted[0].ID != "42" {
		t.Fatal("discard deleted wrong remote draft")
	}
	if _, err = LoadDraftRecord(r.Email, r.ID); !os.IsNotExist(err) {
		t.Fatal("discard tombstone retained after confirmed cleanup")
	}
}

func TestDraftSyncReconcilesUncertaintyAndImportsExternalDraft(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	r := DraftRecord{ID: NewDraftID(), Email: "one@example.com", State: DraftStateDraft, Draft: mailbox.Draft{Body: "local"}}
	if err := SaveDraftRecord(r); err != nil {
		t.Fatal(err)
	}
	var operation string
	calls := 0
	service := &draftSyncFixture{remote: []mailbox.RemoteDraft{{Ref: mailbox.DraftRef{Provider: "gmail", ID: "external", Key: "external", Revision: "one"}, Draft: mailbox.Draft{Body: "created in another client"}}}}
	service.save = func(w mailbox.DraftWrite) (mailbox.RemoteDraft, error) {
		calls++
		if calls == 1 {
			operation = w.Operation
			return mailbox.RemoteDraft{}, mailbox.ErrDraftUncertain
		}
		if !w.Retry || w.Operation != operation {
			t.Fatal("uncertain create was retried with a fresh operation")
		}
		return mailbox.RemoteDraft{Ref: mailbox.DraftRef{Provider: "gmail", ID: "local-remote", Key: w.Key, Revision: "one"}, Draft: w.Draft}, nil
	}
	if err := SyncDraft(service, r.Email, r.ID); !errors.Is(err, mailbox.ErrDraftUncertain) {
		t.Fatal(err)
	}
	if err := SyncDrafts(service, r.Email); err != nil {
		t.Fatal(err)
	}
	records, err := DraftRecords(r.Email)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, record := range records {
		if record.Draft.Body == "created in another client" && record.Remote.ID == "external" {
			found = true
		}
	}
	if !found {
		t.Fatal("external provider draft was not resumable locally")
	}
}

func TestDraftSyncNeverReplaysUncertainWriteAfterOfflineLookup(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	r := DraftRecord{ID: NewDraftID(), Email: "one@example.com", State: DraftStateDraft, Draft: mailbox.Draft{Body: "local"}}
	if err := SaveDraftRecord(r); err != nil {
		t.Fatal(err)
	}
	calls := 0
	service := &draftSyncFixture{}
	service.save = func(w mailbox.DraftWrite) (mailbox.RemoteDraft, error) {
		calls++
		if calls == 1 {
			return mailbox.RemoteDraft{}, mailbox.ErrDraftUncertain
		}
		if !w.Retry {
			t.Fatal("lost-write guard cleared after a read error")
		}
		return mailbox.RemoteDraft{}, errors.New("offline during reconciliation")
	}
	for range 3 {
		_ = SyncDraft(service, r.Email, r.ID)
	}
	current, err := LoadDraftRecord(r.Email, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if current.Pending == nil || !current.Pending.Retry {
		t.Fatal("uncertain journal was discarded")
	}
}

type guardedSendFixture struct {
	mailbox.Service
	send func(mailbox.Draft) error
}

func (f guardedSendFixture) Send(d mailbox.Draft) error { return f.send(d) }

func TestQueuedDeliveryExcludesEditDeleteAndDuplicateSend(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	r := DraftRecord{ID: NewDraftID(), Email: "one@example.com", State: DraftStateWaiting, Draft: mailbox.Draft{To: "friend@example.com", Body: "send once"}}
	if err := SaveDraftRecord(r); err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	service := guardedSendFixture{send: func(mailbox.Draft) error { close(entered); <-release; return nil }}
	done := make(chan error, 1)
	go func() { _, err := SendQueuedDraft(r.Email, r.ID, DraftStateWaiting, service); done <- err }()
	<-entered
	if _, err := EditDraftRecord(r.Email, r.ID); !errors.Is(err, ErrDraftBusy) {
		t.Errorf("editing raced active send: %v", err)
	}
	if err := DeleteDraftRecord(r.Email, r.ID); !errors.Is(err, ErrDraftBusy) {
		t.Errorf("discard raced active send: %v", err)
	}
	if err := SaveDraftRecord(r); err == nil {
		t.Error("stale UI record overwrote sending state")
	}
	if _, err := SendQueuedDraft(r.Email, r.ID, DraftStateWaiting, service); !errors.Is(err, ErrDraftBusy) {
		t.Errorf("duplicate send acquired lock: %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	current, err := LoadDraftRecord(r.Email, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if current.State != DraftStateSent {
		t.Fatalf("missing sent receipt: %s", current.State)
	}
	if _, err = SendQueuedDraft(r.Email, r.ID, DraftStateWaiting, service); !errors.Is(err, ErrDraftNotReady) {
		t.Fatalf("sent receipt replayed: %v", err)
	}
}

func TestResumingWaitingDraftDurablyCancelsAutomaticDelivery(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	r := DraftRecord{ID: NewDraftID(), Email: "one@example.com", State: DraftStateWaiting, Draft: mailbox.Draft{To: "friend@example.com", Body: "cancel me"}}
	if err := SaveDraftRecord(r); err != nil {
		t.Fatal(err)
	}
	if _, err := EditDraftRecord(r.Email, r.ID); err != nil {
		t.Fatal(err)
	}
	service := guardedSendFixture{send: func(mailbox.Draft) error { t.Fatal("canceled draft sent"); return nil }}
	report, err := FlushWaitingSends(r.Email, service)
	if err != nil || report.Sent != 0 {
		t.Fatalf("canceled send was processed: %+v %v", report, err)
	}
}

func TestInterruptedSendingRecoversForReviewWithoutReplay(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	r := DraftRecord{ID: NewDraftID(), Email: "one@example.com", State: DraftStateSending, Draft: mailbox.Draft{To: "friend@example.com", Body: "maybe delivered"}}
	if err := saveDraftRecord(r); err != nil {
		t.Fatal(err)
	}
	records, err := DraftRecords(r.Email)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].State != DraftStateUncertain {
		t.Fatalf("orphan send not recovered for review: %+v", records)
	}
	service := guardedSendFixture{send: func(mailbox.Draft) error { t.Fatal("uncertain delivery replayed"); return nil }}
	if _, err = FlushWaitingSends(r.Email, service); err != nil {
		t.Fatal(err)
	}
	if _, err = EditDraftRecord(r.Email, r.ID); err != nil {
		t.Fatal(err)
	}
}

func TestSentTransitionAtomicallyQueuesRemoteDraftCleanup(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	r := DraftRecord{ID: NewDraftID(), Email: "one@example.com", State: DraftStateSending, Remote: mailbox.DraftRef{Provider: "gmail", ID: "42", Revision: "42"}}
	if err := saveDraftRecord(r); err != nil {
		t.Fatal(err)
	}
	err := WithDraftLock(r.Email, r.ID, func() error {
		_, err := TransitionDraftRecord(r.Email, r.ID, DraftStateSending, DraftStateSent, "")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	stored, err := LoadDraftRecord(r.Email, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.State != DraftStateSent || !stored.DeleteRemote || stored.Remote.ID != "42" {
		t.Fatalf("sent receipt lacks atomic cleanup identity: %+v", stored)
	}
}

func TestInitiallyUnsyncedComposePreservesExternalEdit(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	r := DraftRecord{ID: NewDraftID(), Email: "one@example.com", State: DraftStateDraft, Draft: mailbox.Draft{Body: "original"}}
	if err := SaveComposedDraftRecord(r, 0); err != nil {
		t.Fatal(err)
	}
	service := &draftSyncFixture{}
	service.save = func(w mailbox.DraftWrite) (mailbox.RemoteDraft, error) {
		return mailbox.RemoteDraft{Ref: mailbox.DraftRef{Provider: "microsoft", ID: "remote", Key: w.Key, Revision: "one"}, Draft: w.Draft}, nil
	}
	if err := SyncDraft(service, r.Email, r.ID); err != nil {
		t.Fatal(err)
	}
	service.remote = []mailbox.RemoteDraft{{Ref: mailbox.DraftRef{Provider: "microsoft", ID: "remote", Key: r.ID, Revision: "two"}, Draft: mailbox.Draft{Body: "edited externally"}}}
	if err := SyncDrafts(service, r.Email); err != nil {
		t.Fatal(err)
	}
	r.Draft.Body = "local keystroke after external edit"
	if err := SaveComposedDraftRecord(r, 0); err != nil {
		t.Fatal(err)
	}
	current, err := LoadDraftRecord(r.Email, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if current.SyncState != DraftSyncConflict || current.Draft.Body != r.Draft.Body {
		t.Fatalf("stale zero baseline silently adopted remote revision: %+v", current)
	}
	records, err := DraftRecords(r.Email)
	if err != nil {
		t.Fatal(err)
	}
	preserved := false
	for _, copy := range records {
		if copy.ID != r.ID && copy.Draft.Body == "edited externally" {
			preserved = true
		}
	}
	if !preserved {
		t.Fatal("external edit lost its local copy")
	}
	r.State = DraftStateWaiting
	if err = SaveComposedDraftRecord(r, 0); !errors.Is(err, mailbox.ErrDraftConflict) {
		t.Fatalf("conflicting draft queued without resolution: %v", err)
	}
}

func TestDraftSyncPreservesRemoteCopyAfterConflict(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	old := DraftRecord{
		ID:        NewDraftID(),
		Email:     "one@example.com",
		State:     DraftStateDraft,
		Remote:    mailbox.DraftRef{Provider: "gmail", ID: "old", Key: "shared-key", Folder: "Drafts", UID: 7, Validity: 1, Revision: "old"},
		Draft:     mailbox.Draft{Body: "local"},
		SyncState: DraftSyncPending,
	}
	if err := SaveDraftRecord(old); err != nil {
		t.Fatal(err)
	}
	service := &draftSyncFixture{
		remote: []mailbox.RemoteDraft{{
			Ref:   mailbox.DraftRef{Provider: "gmail", ID: "new", Key: "shared-key", Folder: "Drafts", UID: 8, Validity: 1, Revision: "new"},
			Draft: mailbox.Draft{Body: "remote edit"},
		}},
	}
	service.save = func(mailbox.DraftWrite) (mailbox.RemoteDraft, error) {
		return mailbox.RemoteDraft{}, mailbox.ErrDraftConflict
	}

	if err := SyncDrafts(service, old.Email); !errors.Is(err, mailbox.ErrDraftConflict) {
		t.Fatalf("conflict was not reported: %v", err)
	}
	records, err := DraftRecords(old.Email)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, record := range records {
		if record.ID != old.ID && record.Draft.Body == "remote edit" && record.Remote.ID == "new" && record.SyncState == DraftSyncSynced && record.SyncError == "Remote version preserved separately; your local draft has a conflict" {
			found = true
		}
	}
	if !found {
		t.Fatalf("remote conflict copy was not preserved: %#v", records)
	}
}

// Mirrors a live Gmail record: an uncertain replacement whose operation the
// provider definitively lacks, over the one copy that still carries its key.
func lostDraftWrite(t *testing.T, state DraftState) (DraftRecord, *draftSyncFixture, *[]mailbox.DraftWrite) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	old := mailbox.DraftRef{Provider: "gmail", ID: "old", Key: "stable", Folder: "Drafts", UID: 7, Validity: 1, Revision: "old"}
	r := DraftRecord{ID: NewDraftID(), Email: "one@example.com", State: state, Remote: old, SyncState: DraftSyncPending, Draft: mailbox.Draft{Body: "latest"},
		Pending: &mailbox.DraftWrite{Ref: old, Key: "stable", Operation: "lost", Retry: true, Draft: mailbox.Draft{Body: "latest"}}}
	if state == DraftStateDeleted {
		r.DeleteRemote = true
	}
	if err := saveDraftRecord(r); err != nil {
		t.Fatal(err)
	}
	var writes []mailbox.DraftWrite
	service := &draftSyncFixture{remote: []mailbox.RemoteDraft{{Ref: old, Draft: mailbox.Draft{Body: "older"}}}}
	service.save = func(w mailbox.DraftWrite) (mailbox.RemoteDraft, error) {
		writes = append(writes, w)
		if w.Retry {
			return mailbox.RemoteDraft{}, fmt.Errorf("%w: %w", mailbox.ErrDraftUncertain, mailbox.ErrDraftOperationMissing)
		}
		return mailbox.RemoteDraft{Ref: mailbox.DraftRef{Provider: "gmail", ID: "new", Key: w.Key, Revision: "new"}, Draft: w.Draft}, nil
	}
	return r, service, &writes
}

func TestDraftSyncRetriesWriteProviderNeverReceived(t *testing.T) {
	r, service, writes := lostDraftWrite(t, DraftStateDraft)
	if err := SyncDraft(service, r.Email, r.ID); err != nil {
		t.Fatal(err)
	}
	current, err := LoadDraftRecord(r.Email, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if current.SyncState != DraftSyncSynced || current.Remote.ID != "new" || len(*writes) != 2 || (*writes)[1].Operation == "lost" || (*writes)[1].Ref.ID != "old" {
		t.Fatalf("lost write stayed stuck or replayed its old operation: %+v writes=%+v", current, *writes)
	}
}

func TestDiscardDeletesRemoteDraftWhenReplacementNeverLanded(t *testing.T) {
	r, service, _ := lostDraftWrite(t, DraftStateDeleted)
	if err := SyncDraft(service, r.Email, r.ID); err != nil {
		t.Fatal(err)
	}
	if len(service.deleted) != 1 || service.deleted[0].ID != "old" {
		t.Fatalf("discarded draft left in provider: %+v", service.deleted)
	}
	if _, err := LoadDraftRecord(r.Email, r.ID); !os.IsNotExist(err) {
		t.Fatalf("discard tombstone kept after cleanup: %v", err)
	}
}

func TestUnexplainedKeyedCopyKeepsUncertainWriteBlocked(t *testing.T) {
	r, service, writes := lostDraftWrite(t, DraftStateDraft)
	service.remote = append(service.remote, mailbox.RemoteDraft{Ref: mailbox.DraftRef{Provider: "gmail", ID: "maybe-landed", Key: "stable", Revision: "x"}})
	if err := SyncDraft(service, r.Email, r.ID); !errors.Is(err, mailbox.ErrDraftUncertain) {
		t.Fatalf("unexplained copy was not treated as uncertain: %v", err)
	}
	current, err := LoadDraftRecord(r.Email, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(*writes) != 1 || current.Pending == nil || !current.Pending.Retry || current.Pending.Operation != "lost" {
		t.Fatalf("possible duplicate write was replayed: %+v writes=%+v", current, *writes)
	}
}

func TestWaitingSendRetriesAfterTransientFailureAndFailsOnPermanentError(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	const email = "one@example.com"

	// Transient network/offline errors keep waiting drafts retryable until online.
	waiting := DraftRecord{
		ID:    NewDraftID(),
		Email: email,
		State: DraftStateWaiting,
		Draft: mailbox.Draft{To: "friend@example.com", Body: "retry me"},
	}
	if err := SaveDraftRecord(waiting); err != nil {
		t.Fatal(err)
	}
	attempts := 0
	netDown := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("network is unreachable")}
	service := guardedSendFixture{send: func(mailbox.Draft) error {
		attempts++
		if attempts == 1 {
			return netDown
		}
		if attempts == 2 {
			return mailbox.ErrOffline
		}
		return nil
	}}
	report, err := FlushWaitingSends(email, service)
	if !errors.Is(err, netDown) || report.Sent != 0 || report.Failed != 0 {
		t.Fatalf("first transient flush = %+v err=%v", report, err)
	}
	if got, err := LoadDraftRecord(email, waiting.ID); err != nil || got.State != DraftStateWaiting {
		t.Fatalf("after network error: state=%s err=%v", got.State, err)
	}
	report, err = FlushWaitingSends(email, service)
	if !errors.Is(err, mailbox.ErrOffline) || report.Sent != 0 || report.Failed != 0 {
		t.Fatalf("second transient flush = %+v err=%v", report, err)
	}
	if got, err := LoadDraftRecord(email, waiting.ID); err != nil || got.State != DraftStateWaiting {
		t.Fatalf("after offline error: state=%s err=%v", got.State, err)
	}
	report, err = FlushWaitingSends(email, service)
	if err != nil || report.Sent != 1 || report.Failed != 0 {
		t.Fatalf("recovery flush = %+v err=%v", report, err)
	}
	if got, err := LoadDraftRecord(email, waiting.ID); err != nil || got.State != DraftStateSent {
		t.Fatalf("after recovery: state=%s err=%v", got.State, err)
	}

	// Permanent rejections mark waiting drafts failed.
	rejected := DraftRecord{
		ID:    NewDraftID(),
		Email: email,
		State: DraftStateWaiting,
		Draft: mailbox.Draft{To: "bad@example.com", Body: "permanent failure"},
	}
	if err := SaveDraftRecord(rejected); err != nil {
		t.Fatal(err)
	}
	permErr := errors.New("smtp auth rejected")
	report, err = FlushWaitingSends(email, guardedSendFixture{send: func(mailbox.Draft) error { return permErr }})
	if !errors.Is(err, permErr) || report.Sent != 0 || report.Failed != 1 {
		t.Fatalf("permanent flush = %+v err=%v", report, err)
	}
	if got, err := LoadDraftRecord(email, rejected.ID); err != nil || got.State != DraftStateFailed {
		t.Fatalf("permanent rejection state=%s err=%v", got.State, err)
	}

	// Undo-send (DraftStateQueued) never becomes an automatic retry even on offline error.
	queued := DraftRecord{
		ID:    NewDraftID(),
		Email: email,
		State: DraftStateQueued,
		Draft: mailbox.Draft{To: "friend@example.com", Body: "undo send"},
	}
	if err := SaveDraftRecord(queued); err != nil {
		t.Fatal(err)
	}
	if got, err := SendQueuedDraft(email, queued.ID, DraftStateQueued, guardedSendFixture{send: func(mailbox.Draft) error { return mailbox.ErrOffline }}); !errors.Is(err, mailbox.ErrOffline) || got.State != DraftStateFailed {
		t.Fatalf("queued send became retryable: state=%s err=%v", got.State, err)
	}
}
