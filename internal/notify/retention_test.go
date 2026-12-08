package notify

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hacke-rc/poste/internal/mailbox"
)

type inboxPages struct {
	mailbox.Service
	pages map[uint32]mailbox.Page
	calls []uint32
	fail  uint32
}

func (p *inboxPages) ListPage(_ context.Context, _ string, _ string, before, _ uint32, _ int) (mailbox.Page, error) {
	p.calls = append(p.calls, before)
	if before == p.fail && p.fail != 0 {
		return mailbox.Page{}, errors.New("provider offline")
	}
	return p.pages[before], nil
}

func TestCheckInboxScansEntireArrivalIntervalAndRollsBackPartialScan(t *testing.T) {
	var deliveries []Notification
	checker := Checker{Directory: t.TempDir(), Sender: func(_ context.Context, n Notification) error { deliveries = append(deliveries, n); return nil }}
	options := Options{Enabled: true}
	if _, err := checker.Check(context.Background(), "a", "INBOX", []mailbox.Message{imapMessage(1, true)}, options); err != nil {
		t.Fatal(err)
	}
	pages := &inboxPages{pages: map[uint32]mailbox.Page{}, fail: 141}
	for _, top := range []uint32{200, 140, 80, 20} {
		page := mailbox.Page{Validity: 7}
		for uid := top; uid > 0 && uid+60 > top; uid-- {
			message := imapMessage(uid, true)
			message.GmailID = fmt.Sprint(uid)
			page.Messages = append(page.Messages, message)
		}
		before := uint32(0)
		if top != 200 {
			before = top + 1
		}
		if top > 20 {
			page.NextBefore = top - 59
		}
		pages.pages[before] = page
	}
	initial := pages.pages[0]
	if _, err := checker.CheckInbox(context.Background(), "a", "INBOX", pages, &initial, options); err == nil {
		t.Fatal("partial interval accepted")
	}
	if len(deliveries) != 0 {
		t.Fatal("partial scan delivered or advanced baseline")
	}
	pages.fail, pages.calls = 0, nil
	result, err := checker.CheckInbox(context.Background(), "a", "INBOX", pages, &initial, options)
	if err != nil || result.New != 199 || len(deliveries) != 1 {
		t.Fatalf("full interval = %+v, %v; deliveries %d", result, err, len(deliveries))
	}
	if len(pages.calls) != 3 || pages.calls[0] == 0 {
		t.Fatalf("initial page refetched or interval truncated: %v", pages.calls)
	}
	if result, err := checker.CheckInbox(context.Background(), "a", "INBOX", pages, &initial, options); err != nil || result.New != 0 {
		t.Fatalf("interval replayed: %+v %v", result, err)
	}
}

func TestPendingBurstKeepsKeyWhenNewMailArrives(t *testing.T) {
	var keys []string
	failure := errors.New("ack lost")
	checker := Checker{Directory: t.TempDir(), Sender: func(_ context.Context, n Notification) error {
		keys = append(keys, n.Key)
		if len(keys) == 1 {
			return failure
		}
		return nil
	}}
	options := Options{Enabled: true}
	if _, err := checker.Check(context.Background(), "a", "INBOX", nil, options); err != nil {
		t.Fatal(err)
	}
	if _, err := checker.Check(context.Background(), "a", "INBOX", []mailbox.Message{imapMessage(1, true)}, options); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	result, err := checker.Check(context.Background(), "a", "INBOX", []mailbox.Message{imapMessage(2, true), imapMessage(1, true)}, options)
	if err != nil || result.New != 2 || len(keys) != 3 || keys[0] != keys[1] || keys[1] == keys[2] {
		t.Fatalf("pending burst identity changed: %+v, %v, %v", result, err, keys)
	}
}

func TestArrivalRetentionBoundsHistoryWithoutReplayingOldUnread(t *testing.T) {
	directory := t.TempDir()
	checker := Checker{Directory: directory, Sender: func(context.Context, Notification) error { t.Fatal("old unread replayed"); return nil }}
	var messages []mailbox.Message
	for uid := uint32(1); uid <= maxArrivalIdentities+100; uid++ {
		message := imapMessage(uid, true)
		message.GmailID = fmt.Sprint(uid)
		messages = append(messages, message)
	}
	if _, err := checker.Check(context.Background(), "a", "INBOX", messages, Options{}); err != nil {
		t.Fatal(err)
	}
	var state arrivalState
	if err := readJSON(filepath.Join(directory, "arrivals-"+digest("a\x00INBOX")+".json"), &state); err != nil {
		t.Fatal(err)
	}
	if len(state.Seen) > maxArrivalIdentities || len(state.Order) > maxArrivalIdentities {
		t.Fatalf("unbounded arrival history: %d %d", len(state.Seen), len(state.Order))
	}
	if result, err := checker.Check(context.Background(), "a", "INBOX", messages[:10], Options{Enabled: true}); err != nil || result.New != 0 {
		t.Fatalf("evicted old IDs replayed: %+v %v", result, err)
	}
}

func TestReceiptCapacityPreservesAcceptedDeliveryUntilAcknowledged(t *testing.T) {
	directory := t.TempDir()
	receipts := receiptStore{}
	for index := range maxDeliveryReceipts {
		receipts[digest(fmt.Sprint(index))] = deliveryReceipt{ID: uint32(index + 1)}
	}
	if err := atomicJSON(filepath.Join(directory, "receipts.json"), receipts); err != nil {
		t.Fatal(err)
	}
	if _, err := reserveReceipt(context.Background(), directory, "overflow"); err == nil {
		t.Fatal("unacknowledged receipt evicted")
	}
	if sent, err := reserveReceipt(context.Background(), directory, "0"); err != nil || !sent {
		t.Fatalf("accepted delivery lost: %v %v", sent, err)
	}
	if err := acknowledgeReceipt(context.Background(), directory, "0"); err != nil {
		t.Fatal(err)
	}
	if sent, err := reserveReceipt(context.Background(), directory, "overflow"); err != nil || sent {
		t.Fatalf("acknowledged capacity not reusable: %v %v", sent, err)
	}
	if err := completeReceipt(context.Background(), directory, "overflow", 99); err != nil {
		t.Fatal(err)
	}
	if err := releaseReservation(context.Background(), directory, "overflow"); err != nil {
		t.Fatal(err)
	}
	if sent, err := reserveReceipt(context.Background(), directory, "overflow"); err != nil || !sent {
		t.Fatalf("cleanup deleted accepted effect: %v %v", sent, err)
	}
}

func TestGraphEqualTimestampFrontierSurvivesRecentIdentityEviction(t *testing.T) {
	date := time.Date(2026, 9, 22, 0, 0, 0, 0, time.UTC)
	checker := Checker{Directory: t.TempDir(), Sender: func(context.Context, Notification) error { t.Fatal("timestamp frontier replayed"); return nil }}
	latest := mailbox.Message{RemoteID: "latest", Date: date, Unread: true}
	if _, err := checker.Check(context.Background(), "graph", "inbox", []mailbox.Message{latest}, Options{}); err != nil {
		t.Fatal(err)
	}
	var older []mailbox.Message
	for index := range maxArrivalIdentities + 1 {
		older = append(older, mailbox.Message{RemoteID: fmt.Sprint(index), Date: date.Add(-time.Hour), Unread: true})
	}
	if _, err := checker.Check(context.Background(), "graph", "inbox", older, Options{}); err != nil {
		t.Fatal(err)
	}
	if result, err := checker.Check(context.Background(), "graph", "inbox", []mailbox.Message{latest}, Options{Enabled: true}); err != nil || result.New != 0 {
		t.Fatalf("frontier replay: %+v %v", result, err)
	}
}

func TestActivationPollingIgnoresDeliveryHistoryDirectory(t *testing.T) {
	directory := t.TempDir()
	// Malformed history must not be consulted by the active request scanner.
	if err := os.WriteFile(filepath.Join(directory, "delivered-history.json"), []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	token, err := saveActivation(context.Background(), directory, Target{AccountID: "a", Folder: "INBOX", Message: imapMessage(1, true)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := requestOpen(context.Background(), directory, token); err != nil {
		t.Fatal(err)
	}
	got, err := pollOpen(context.Background(), directory, []string{"a"})
	if err != nil || got == nil || got.Message.UID != 1 {
		t.Fatalf("active request lost: %+v %v", got, err)
	}
	path, _ := tokenPath(directory, "request", token)
	if filepath.Dir(path) != filepath.Join(directory, "request") {
		t.Fatal("active requests share the historical state directory")
	}
}

func TestGraphInitialBaselineIncludesTimestampTiesAcrossPages(t *testing.T) {
	date := time.Date(2026, 9, 22, 0, 0, 0, 0, time.UTC)
	pages := &inboxPages{pages: map[uint32]mailbox.Page{
		0: {Messages: []mailbox.Message{{RemoteID: "first", Date: date, Unread: true}}, NextBefore: 1},
		1: {Messages: []mailbox.Message{{RemoteID: "second", Date: date, Unread: true}}, NextBefore: 2},
		2: {Messages: []mailbox.Message{{RemoteID: "old", Date: date.Add(-time.Second), Unread: true}}},
	}}
	checker := Checker{Directory: t.TempDir(), Sender: func(context.Context, Notification) error { t.Fatal("preexisting timestamp tie notified"); return nil }}
	if result, err := checker.CheckInbox(context.Background(), "graph", "inbox", pages, nil, Options{Enabled: true}); err != nil || !result.Baseline || result.New != 0 {
		t.Fatalf("baseline: %+v %v", result, err)
	}
	if result, err := checker.CheckInbox(context.Background(), "graph", "inbox", pages, nil, Options{Enabled: true}); err != nil || result.New != 0 {
		t.Fatalf("unchanged Inbox notified: %+v %v", result, err)
	}
}

func TestAcknowledgingAbsentReceiptDoesNotRewriteStorage(t *testing.T) {
	directory := t.TempDir()
	if err := acknowledgeReceipt(context.Background(), directory, "missing"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(directory, "receipts.json")); !os.IsNotExist(err) {
		t.Fatal("absent acknowledgement created storage")
	}
}
