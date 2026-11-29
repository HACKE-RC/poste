package account

import (
	"errors"
	"github.com/hacke-rc/poste/internal/mailbox"
	"testing"
	"time"
)

func TestMultipleDraftsAreIndependentAndAccountScoped(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	a, b := NewDraftID(), NewDraftID()
	for _, r := range []DraftRecord{{ID: a, Email: "one@gmail.com", State: DraftStateDraft, Draft: mailbox.Draft{Subject: "First"}}, {ID: b, Email: "one@gmail.com", State: DraftStateDraft, Draft: mailbox.Draft{Subject: "Second"}}, {ID: a, Email: "two@gmail.com", State: DraftStateDraft, Draft: mailbox.Draft{Subject: "Other account"}}} {
		if err := SaveDraftRecord(r); err != nil {
			t.Fatal(err)
		}
	}
	records, err := DraftRecords("one@gmail.com")
	if err != nil || len(records) != 2 {
		t.Fatal("multiple drafts overwritten")
	}
	if err := DeleteDraftRecord("one@gmail.com", a); err != nil {
		t.Fatal(err)
	}
	other, err := DraftRecords("two@gmail.com")
	if err != nil || len(other) != 1 || other[0].Draft.Subject != "Other account" {
		t.Fatal("draft deletion crossed accounts")
	}
	if err := DeleteDraftRecord("one@gmail.com", "../../account"); err == nil {
		t.Fatal("draft ID allowed path traversal")
	}
}

func TestSendDraftNowOnlyShortensQueuedSends(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	const email = "one@gmail.com"
	queued, draft := NewDraftID(), NewDraftID()
	for _, r := range []DraftRecord{{ID: queued, Email: email, State: DraftStateQueued, SendAt: time.Now().Add(time.Hour)}, {ID: draft, Email: email, State: DraftStateDraft}} {
		if err := SaveDraftRecord(r); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := SendDraftNow(email, queued); err != nil {
		t.Fatal(err)
	}
	due, err := LoadDraftRecord(email, queued)
	if err != nil || due.State != DraftStateQueued || due.SendAt.After(time.Now()) {
		t.Fatalf("queued send not made due: %#v %v", due, err)
	}
	if _, err := SendDraftNow(email, queued); err != nil {
		t.Fatal(err)
	}
	if again, err := LoadDraftRecord(email, queued); err != nil || !again.Updated.Equal(due.Updated) {
		t.Fatal("send that was already due was rewritten")
	}
	if _, err := SendDraftNow(email, draft); !errors.Is(err, ErrDraftNotReady) {
		t.Fatalf("unqueued draft was accepted: %v", err)
	}
}
