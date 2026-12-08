package notify

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hacke-rc/poste/internal/mailbox"
)

func imapMessage(uid uint32, unread bool) mailbox.Message {
	return mailbox.Message{UID: uid, Validity: 7, GmailID: "gmail-" + string(rune('a'+uid)), Unread: unread, From: "Private Sender <private@example.test>", Subject: "Private subject"}
}

// Check feeds one complete live snapshot straight to the arrival state machine,
// without the paging CheckInbox performs to collect it.
func (c Checker) Check(ctx context.Context, accountID, folder string, messages []mailbox.Message, options Options) (Result, error) {
	return c.check(ctx, accountID, folder, options, func(arrivalState) ([]mailbox.Message, error) { return messages, nil })
}

func TestBaselineOldUnreadAndNewBurst(t *testing.T) {
	var sent []Notification
	checker := Checker{Directory: t.TempDir(), Sender: func(_ context.Context, n Notification) error { sent = append(sent, n); return nil }}
	options := Options{Enabled: true}
	oldRead, oldUnread := imapMessage(10, false), imapMessage(9, true)
	result, err := checker.Check(context.Background(), "a@example.test", "INBOX", []mailbox.Message{oldRead, oldUnread}, options)
	if err != nil || !result.Baseline || result.Delivered {
		t.Fatalf("baseline = %+v, %v", result, err)
	}
	oldRead.Unread = true
	result, err = checker.Check(context.Background(), "a@example.test", "INBOX", []mailbox.Message{oldRead, oldUnread, imapMessage(8, true), imapMessage(11, true), imapMessage(12, true)}, options)
	if err != nil || !result.Delivered || result.New != 2 || len(sent) != 1 {
		t.Fatalf("burst = %+v, %v; delivered %d", result, err, len(sent))
	}
	if sent[0].Summary != "2 new messages" || sent[0].Action.Message.UID != 12 {
		t.Fatalf("burst did not group and target newest mail: %+v", sent[0])
	}
	result, err = checker.Check(context.Background(), "a@example.test", "INBOX", []mailbox.Message{imapMessage(11, true), imapMessage(12, true)}, options)
	if err != nil || result.New != 0 || len(sent) != 1 {
		t.Fatalf("replayed arrivals: %+v, %v", result, err)
	}
}

func TestNotificationDedupAcrossConcurrentInstancesAndRestart(t *testing.T) {
	directory := t.TempDir()
	var delivered atomic.Int32
	sender := func(context.Context, Notification) error { delivered.Add(1); return nil }
	options := Options{Enabled: true}
	first := Checker{Directory: directory, Sender: sender}
	if _, err := first.Check(context.Background(), "a@example.test", "INBOX", []mailbox.Message{imapMessage(1, true)}, options); err != nil {
		t.Fatal(err)
	}
	var wait sync.WaitGroup
	for range 8 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			instance := Checker{Directory: directory, Sender: sender}
			if _, err := instance.Check(context.Background(), "a@example.test", "INBOX", []mailbox.Message{imapMessage(2, true)}, options); err != nil {
				t.Error(err)
			}
		}()
	}
	wait.Wait()
	if got := delivered.Load(); got != 1 {
		t.Fatalf("delivered %d times", got)
	}
	restarted := Checker{Directory: directory, Sender: sender}
	if _, err := restarted.Check(context.Background(), "a@example.test", "INBOX", []mailbox.Message{imapMessage(2, true)}, options); err != nil {
		t.Fatal(err)
	}
	if got := delivered.Load(); got != 1 {
		t.Fatalf("restart redelivered: %d", got)
	}
}

func TestFailedNotificationDeliveryRemainsRetryable(t *testing.T) {
	failure := errors.New("desktop unavailable")
	attempts := 0
	checker := Checker{Directory: t.TempDir(), Sender: func(context.Context, Notification) error {
		attempts++
		if attempts == 1 {
			return failure
		}
		return nil
	}}
	options := Options{Enabled: true}
	if _, err := checker.Check(context.Background(), "a@example.test", "INBOX", nil, options); err != nil {
		t.Fatal(err)
	}
	newMail := []mailbox.Message{imapMessage(1, true)}
	if result, err := checker.Check(context.Background(), "a@example.test", "INBOX", newMail, options); !errors.Is(err, failure) || result.Delivered {
		t.Fatalf("failure acknowledged: %+v, %v", result, err)
	}
	if result, err := checker.Check(context.Background(), "a@example.test", "INBOX", newMail, options); err != nil || !result.Delivered {
		t.Fatalf("retry lost: %+v, %v", result, err)
	}
	if _, err := checker.Check(context.Background(), "a@example.test", "INBOX", newMail, options); err != nil {
		t.Fatal(err)
	}
	if attempts != 2 {
		t.Fatalf("delivery attempts = %d", attempts)
	}
}

func TestGraphOlderUnreadAndUIDValidityResetAreNotNewMail(t *testing.T) {
	date := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	var deliveries int
	checker := Checker{Directory: t.TempDir(), Sender: func(context.Context, Notification) error { deliveries++; return nil }}
	options := Options{Enabled: true}
	baseline := mailbox.Message{RemoteID: "immutable-a", Date: date, Unread: true}
	if _, err := checker.Check(context.Background(), "microsoft:a@example.test", "inbox", []mailbox.Message{baseline}, options); err != nil {
		t.Fatal(err)
	}
	old := mailbox.Message{RemoteID: "immutable-old", Date: date.Add(-time.Hour), Unread: true}
	newer := mailbox.Message{RemoteID: "immutable-new", Date: date.Add(time.Minute), Unread: true}
	if result, err := checker.Check(context.Background(), "microsoft:a@example.test", "inbox", []mailbox.Message{old, newer}, options); err != nil || result.New != 1 {
		t.Fatalf("Graph arrival boundary: %+v, %v", result, err)
	}
	if _, err := checker.Check(context.Background(), "a@example.test", "INBOX", []mailbox.Message{imapMessage(10, true)}, options); err != nil {
		t.Fatal(err)
	}
	reset := imapMessage(20, true)
	reset.Validity++
	if result, err := checker.Check(context.Background(), "a@example.test", "INBOX", []mailbox.Message{reset}, options); err != nil || result.New != 0 {
		t.Fatalf("UID reset notified old mail: %+v, %v", result, err)
	}
	if deliveries != 1 {
		t.Fatalf("deliveries = %d", deliveries)
	}
}

func TestQuietHoursMuteAndPrivacy(t *testing.T) {
	now := time.Date(2026, 9, 20, 23, 0, 0, 0, time.Local)
	var sent []Notification
	checker := Checker{Directory: t.TempDir(), Now: func() time.Time { return now }, Sender: func(_ context.Context, n Notification) error { sent = append(sent, n); return nil }}
	options := Options{Enabled: true, QuietHours: QuietHours{Enabled: true, Start: "22:00", End: "07:00"}}
	if _, err := checker.Check(context.Background(), "private@example.test", "INBOX", nil, options); err != nil {
		t.Fatal(err)
	}
	if result, err := checker.Check(context.Background(), "private@example.test", "INBOX", []mailbox.Message{imapMessage(1, true)}, options); err != nil || !result.Suppressed {
		t.Fatalf("quiet hours = %+v, %v", result, err)
	}
	now = now.Add(9 * time.Hour)
	if result, err := checker.Check(context.Background(), "private@example.test", "INBOX", []mailbox.Message{imapMessage(1, true)}, options); err != nil || result.New != 0 {
		t.Fatalf("quiet backlog replayed = %+v, %v", result, err)
	}
	options.Muted = true
	if result, err := checker.Check(context.Background(), "private@example.test", "INBOX", []mailbox.Message{imapMessage(2, true)}, options); err != nil || !result.Suppressed {
		t.Fatalf("muted = %+v, %v", result, err)
	}
	options.Muted, options.HideEmailAddresses, options.Sound = false, true, true
	if _, err := checker.Check(context.Background(), "private@example.test", "INBOX", []mailbox.Message{imapMessage(3, true)}, options); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 1 || !sent[0].Sound || strings.Contains(strings.ToLower(sent[0].Summary+sent[0].Body), "private") || strings.Contains(sent[0].Summary+sent[0].Body, "@") {
		t.Fatalf("privacy leaked display content: %+v", sent)
	}
	if sent[0].Action.Message.Subject != "" || sent[0].Action.Message.Address != "" {
		t.Fatal("activation contains unneeded private envelope data")
	}
}

func TestQuietHoursBoundariesAndInvalidConfiguration(t *testing.T) {
	quiet := QuietHours{Enabled: true, Start: "22:00", End: "07:00"}
	for _, test := range []struct {
		hour, minute int
		quiet        bool
	}{{21, 59, false}, {22, 0, true}, {6, 59, true}, {7, 0, false}} {
		got, err := quiet.Contains(time.Date(2026, 9, 20, test.hour, test.minute, 0, 0, time.Local))
		if err != nil || got != test.quiet {
			t.Fatalf("%02d:%02d = %v, %v", test.hour, test.minute, got, err)
		}
	}
	quiet.Start = "not a time"
	if _, err := quiet.Contains(time.Now()); err == nil {
		t.Fatal("invalid quiet hours silently ignored")
	}
}

func TestClickTargetsArePrivateSingleUseAndAccountIsolated(t *testing.T) {
	directory, err := privateDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	target := Target{AccountID: "microsoft:a@example.test", Folder: "immutable-inbox", Message: mailbox.Message{RemoteID: "immutable-message", UID: 9, Validity: 2, Subject: "must not persist", Address: "must not persist"}}
	token, err := saveActivation(context.Background(), directory, target)
	if err != nil {
		t.Fatal(err)
	}
	path, _ := tokenPath(directory, "target", token)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 || strings.Contains(string(data), "must not persist") {
		t.Fatal("target not private/minimal")
	}
	if running, err := requestOpen(context.Background(), directory, token); err != nil || running {
		t.Fatalf("queue = %v, %v", running, err)
	}
	if got, err := pollOpen(context.Background(), directory, []string{"a@example.test"}); err == nil || got != nil {
		t.Fatalf("same address, wrong provider accepted: %+v, %v", got, err)
	}
	if _, err := requestOpen(context.Background(), directory, token); err != nil {
		t.Fatal(err)
	}
	got, err := pollOpen(context.Background(), directory, []string{target.AccountID})
	if err != nil || got == nil || got.AccountID != target.AccountID || got.Folder != target.Folder || got.Message.RemoteID != target.Message.RemoteID {
		t.Fatalf("wrong target: %+v, %v", got, err)
	}
	if _, err := requestOpen(context.Background(), directory, token); !os.IsNotExist(err) {
		t.Fatalf("used token replayed: %v", err)
	}
	if _, err := requestOpen(context.Background(), directory, "../../credentials"); err == nil {
		t.Fatal("path traversal token accepted")
	}
	if _, err := os.Stat(filepath.Join(directory, "request", "request-"+token+".json")); !os.IsNotExist(err) {
		t.Fatal("consumed request left behind")
	}
}

func TestExpiredClickDoesNotQueue(t *testing.T) {
	directory, err := privateDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	token, err := saveActivation(context.Background(), directory, Target{AccountID: "a@example.test", Folder: "INBOX", Message: imapMessage(1, true)})
	if err != nil {
		t.Fatal(err)
	}
	path, _ := tokenPath(directory, "target", token)
	if err := atomicJSON(path, activation{Target: Target{AccountID: "a@example.test", Folder: "INBOX", Message: imapMessage(1, true)}, Expires: time.Now().Add(-time.Second)}); err != nil {
		t.Fatal(err)
	}
	if _, err := requestOpen(context.Background(), directory, token); err == nil {
		t.Fatal("expired target accepted")
	}
}

func TestSaveActivationRespectsCanceledContext(t *testing.T) {
	directory, err := privateDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	target := Target{AccountID: "a@example.test", Folder: "INBOX", Message: imapMessage(1, true)}
	if _, err := saveActivation(ctx, directory, target); !errors.Is(err, context.Canceled) {
		t.Fatalf("saveActivation with canceled ctx = %v, want context.Canceled", err)
	}
}

func TestClickPollBehindHeldStateLockSaysBusy(t *testing.T) {
	directory, err := privateDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	held := make(chan struct{})
	release := make(chan struct{})
	go func() {
		_ = withLock(context.Background(), directory, "activation", func() error {
			close(held)
			<-release
			return nil
		})
	}()
	<-held
	defer close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	if _, err := pollOpen(ctx, directory, []string{"a@example.test"}); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("poll behind a held lock reported %v", err)
	}
}
