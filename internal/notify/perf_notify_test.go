package notify

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hacke-rc/poste/internal/mailbox"
)

func TestDeliveryLockUsesAll32Shards(t *testing.T) {
	seen := map[string]bool{}
	for i := range 2048 {
		seen[deliveryLock(fmt.Sprintf("key-%d", i))] = true
	}
	if len(seen) != 32 {
		t.Fatalf("deliveryLock produced %d shards, want all 32", len(seen))
	}
}

func TestCheckInboxSkipsSaveWhenUnchanged(t *testing.T) {
	dir := t.TempDir()
	checker := Checker{
		Directory: dir,
		Sender:    func(context.Context, Notification) error { return nil },
		Now:       func() time.Time { return time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC) },
	}
	page := mailbox.Page{
		Messages: []mailbox.Message{
			{UID: 10, Validity: 5, GmailID: "g10", From: "Alice", Subject: "Hello", Unread: true},
		},
		Total:    1,
		Validity: 5,
	}
	opts := Options{Enabled: true}
	if _, err := checker.CheckInbox(context.Background(), "a@example.test", "INBOX", mailbox.Offline{}, &page, opts); err != nil {
		t.Fatal(err)
	}
	ledgerPath := filepath.Join(dir, "arrivals-"+digest(strings.ToLower("a@example.test")+"\x00INBOX")+".json")
	before, err := os.Stat(ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	// A second scan with the exact same snapshot must not rewrite the ledger.
	if _, err := checker.CheckInbox(context.Background(), "a@example.test", "INBOX", mailbox.Offline{}, &page, opts); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
		t.Fatalf("unchanged CheckInbox rewrote arrival ledger")
	}
}
