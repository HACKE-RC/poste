package account

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/hacke-rc/poste/internal/localfs"
	"github.com/hacke-rc/poste/internal/mailbox"
)

// refuseWrites makes the config directory read-only, so every save fails before
// it can replace a file, until the returned function runs. Files that already
// exist, lock files included, stay usable; a test must have created the locks
// its operation takes.
func refuseWrites(t *testing.T) (restore func()) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	directory, err := localfs.ConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(directory, 0500); err != nil {
		t.Fatal(err)
	}
	restore = func() {
		if err := os.Chmod(directory, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(restore)
	return restore
}

func queuedDraft(t *testing.T, state DraftState) DraftRecord {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	r := DraftRecord{ID: NewDraftID(), Email: "one@example.com", State: state, SendAt: time.Now().Add(-time.Second), Draft: mailbox.Draft{To: "friend@example.com", Body: "send once"}}
	if err := SaveDraftRecord(r); err != nil {
		t.Fatal(err)
	}
	// Create the job lock while the directory is still writable.
	if err := WithDraftLock(r.Email, r.ID, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestFailedDraftSaveKeepsPreviousDraft(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	r := DraftRecord{ID: NewDraftID(), Email: "one@example.com", State: DraftStateDraft, Draft: mailbox.Draft{Body: "saved"}}
	if err := SaveDraftRecord(r); err != nil {
		t.Fatal(err)
	}
	restore := refuseWrites(t)
	r.Draft.Body = "edit that cannot be saved"
	if err := SaveDraftRecord(r); err == nil {
		t.Fatal("unsaved edit was reported as saved")
	}
	restore()
	records, err := DraftRecords(r.Email)
	if err != nil || len(records) != 1 || records[0].Draft.Body != "saved" {
		t.Fatalf("failed save damaged the stored draft: %#v %v", records, err)
	}
	r.Draft.Body = "saved later"
	if err := SaveDraftRecord(r); err != nil {
		t.Fatalf("draft stayed unsavable after storage recovered: %v", err)
	}
}

func TestQueuedSendIsNotTransmittedUntilSendingStateIsSaved(t *testing.T) {
	r := queuedDraft(t, DraftStateQueued)
	sends := 0
	service := guardedSendFixture{send: func(mailbox.Draft) error { sends++; return nil }}
	restore := refuseWrites(t)
	if _, err := SendQueuedDraft(r.Email, r.ID, DraftStateQueued, service); err == nil || sends != 0 {
		t.Fatalf("message left without a durable sending marker: sends=%d err=%v", sends, err)
	}
	restore()
	sent, err := SendQueuedDraft(r.Email, r.ID, DraftStateQueued, service)
	if err != nil || sends != 1 || sent.State != DraftStateSent {
		t.Fatalf("queued message was not sent once storage recovered: sends=%d state=%s err=%v", sends, sent.State, err)
	}
}

func TestSentMessageWithUnsavedReceiptIsNeverSentAgain(t *testing.T) {
	r := queuedDraft(t, DraftStateWaiting)
	sends := 0
	var restore func()
	service := guardedSendFixture{send: func(mailbox.Draft) error {
		sends++
		restore = refuseWrites(t)
		return nil
	}}
	if _, err := SendQueuedDraft(r.Email, r.ID, DraftStateWaiting, service); !errors.Is(err, mailbox.ErrDeliveryUncertain) {
		t.Fatalf("lost receipt reported as %v", err)
	}
	restore()
	if _, err := FlushWaitingSends(r.Email, service); err != nil {
		t.Fatal(err)
	}
	records, err := DraftRecords(r.Email)
	if err != nil || len(records) != 1 || records[0].State != DraftStateUncertain || sends != 1 {
		t.Fatalf("delivered message became sendable again: sends=%d records=%#v err=%v", sends, records, err)
	}
}

func TestOperationThatCannotBeJournaledIsNotQueued(t *testing.T) {
	key, change, provider := operationFixture(t)
	// Create the journal lock while the directory is still writable, so the
	// failure below is the journal write itself.
	if err := withOperations(key, func(*operationJournal) error { return nil }); err != nil {
		t.Fatal(err)
	}
	restore := refuseWrites(t)
	if _, err := QueueOperation(key, change); err == nil {
		t.Fatal("operation was accepted without being journaled")
	}
	restore()
	if _, err := ReplayOperations(key, provider); err != nil {
		t.Fatal(err)
	}
	pending, err := PendingOperations(key)
	if err != nil || len(pending) != 0 || provider.calls != 0 {
		t.Fatalf("rejected operation still ran: pending=%#v calls=%d err=%v", pending, provider.calls, err)
	}
}

func TestReplayContactsProviderOnlyAfterSavingItsClaim(t *testing.T) {
	key, change, provider := operationFixture(t)
	// An empty replay creates the replay lock; queuing creates the journal lock.
	if _, err := ReplayOperations(key, provider); err != nil {
		t.Fatal(err)
	}
	if _, err := QueueOperation(key, change); err != nil {
		t.Fatal(err)
	}
	restore := refuseWrites(t)
	if _, err := ReplayOperations(key, provider); err == nil || provider.calls != 0 {
		t.Fatalf("provider was contacted without a durable applying marker: calls=%d err=%v", provider.calls, err)
	}
	restore()
	report, err := ReplayOperations(key, provider)
	if err != nil || len(report.Applied) != 1 || provider.calls != 1 {
		t.Fatalf("operation was not applied once storage recovered: %#v calls=%d err=%v", report, provider.calls, err)
	}
}
