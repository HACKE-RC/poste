package account

import (
	"poste/internal/mailbox"
	"testing"
)

func TestMultipleDraftsAreIndependentAndAccountScoped(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	a, b := NewDraftID(), NewDraftID()
	for _, r := range []DraftRecord{{ID: a, Email: "one@gmail.com", State: "draft", Draft: mailbox.Draft{Subject: "First"}}, {ID: b, Email: "one@gmail.com", State: "draft", Draft: mailbox.Draft{Subject: "Second"}}, {ID: a, Email: "two@gmail.com", State: "draft", Draft: mailbox.Draft{Subject: "Other account"}}} {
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
