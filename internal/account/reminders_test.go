package account

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hacke-rc/poste/internal/localfs"
	"github.com/hacke-rc/poste/internal/mailbox"
)

func reminderFixture(t *testing.T, kind ReminderKind) (Reminder, time.Time) {
	t.Helper()
	now := time.Date(2026, 9, 22, 10, 0, 0, 0, time.UTC)
	r, err := ScheduleReminder("one@example.test", "INBOX", mailbox.Message{UID: 7, Validity: 10, GmailID: "123456", Subject: "Synthetic reminder"}, kind, now.Add(time.Hour), now)
	if err != nil {
		t.Fatal(err)
	}
	return r, now
}

func TestReminderPersistsDeadlineAndOverdueReappearance(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	r, now := reminderFixture(t, ReminderSnooze)
	reloaded, err := ReminderRecords("ONE@example.test")
	if err != nil || len(reloaded) != 1 {
		t.Fatalf("reload reminder: %v, %v", reloaded, err)
	}
	if !reloaded[0].Hidden(now.Add(59*time.Minute)) || reloaded[0].Hidden(r.Due) {
		t.Fatal("snooze did not end at its persisted deadline")
	}
	stats, err := ProcessReminders(context.Background(), now.Add(2*time.Hour), func(string) bool { return false }, nil)
	if err != nil || stats.Disabled != 1 {
		t.Fatalf("process overdue without desktop delivery: %+v, %v", stats, err)
	}
	reloaded, err = ReminderRecords("")
	if err != nil || len(reloaded) != 1 || reloaded[0].State != ReminderDue || !reloaded[0].DeliveryDisabled {
		t.Fatalf("disabled notification silently lost reminder: %+v, %v", reloaded, err)
	}
	if reloaded[0].Hidden(now) {
		t.Fatal("clock rollback re-hid an already-released snooze")
	}
	d, err := localfs.ConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(d, "reminder-"+r.ID+".json"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("reminder is not private: %v, %v", info, err)
	}
	stats, err = ProcessReminders(context.Background(), now.Add(3*time.Hour), func(string) bool { return true }, func(context.Context, Reminder) error { return nil })
	if err != nil || stats.Delivered != 1 {
		t.Fatalf("re-enabling delivery lost overdue reminder: %+v, %v", stats, err)
	}
}

func TestCanceledReminderDoesNotFireAndCanResume(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	r, now := reminderFixture(t, ReminderSnooze)
	if err := CancelReminder(r.ID, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	calls := 0
	deliver := func(context.Context, Reminder) error { calls++; return nil }
	if _, err := ProcessReminders(context.Background(), r.Due, func(string) bool { return true }, deliver); err != nil {
		t.Fatal(err)
	}
	records, err := ReminderRecords(r.Account)
	if err != nil || calls != 0 || records[0].Hidden(now) {
		t.Fatalf("canceled deadline remained active: calls=%d records=%+v err=%v", calls, records, err)
	}
	newDue := r.Due.Add(2 * time.Hour)
	if err := RescheduleReminder(r.ID, newDue, r.Due); err != nil {
		t.Fatal(err)
	}
	if _, err := ProcessReminders(context.Background(), newDue, func(string) bool { return true }, deliver); err != nil || calls != 1 {
		t.Fatalf("resumed reminder did not fire once: %d %v", calls, err)
	}
	if err := CancelReminder("../../credentials", now); err == nil {
		t.Fatal("invalid reminder ID was accepted")
	}
}

func TestReminderSourceIdentitySurvivesMergedUIDAndAccountSwitch(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	r, now := reminderFixture(t, ReminderSnooze)
	merged := mailbox.Message{UID: 999, Validity: 99, Source: &mailbox.Source{Account: r.Account, Folder: r.Folder, Message: r.Message}}
	other := merged
	other.UID = 1000
	other.Source = &mailbox.Source{Account: "two@example.test", Folder: r.Folder, Message: r.Message}
	changed := r.Message
	changed.UID, changed.Validity = 101, 200
	rows := []mailbox.Message{merged, other}
	visible := FilterReminders(rows, "all-accounts", "inbox", []Reminder{r}, now)
	if len(visible) != 1 || visible[0].Source.Account != "two@example.test" {
		t.Fatalf("snooze crossed accounts or used merged UID: %+v", visible)
	}
	visible = FilterReminders([]mailbox.Message{changed}, r.Account, "Other label", []Reminder{r}, now)
	if len(visible) != 0 {
		t.Fatal("stable Gmail identity was lost after folder/UID change")
	}
	if len(FilterReminders(rows, "all-accounts", "inbox", []Reminder{r}, r.Due)) != 2 || len(rows) != 2 {
		t.Fatal("local filter mutated its source or failed to reappear at deadline")
	}
	stored, err := ScheduleReminder("wrong@example.test", "Wrong", merged, ReminderFollowUp, r.Due, now)
	if err != nil || stored.Account != r.Account || stored.Folder != r.Folder || stored.Message.UID != r.Message.UID || stored.Message.Source != nil {
		t.Fatalf("saved merged identity rather than provider source: %+v, %v", stored, err)
	}
	if len(FilterReminders(rows, "all-accounts", "inbox", []Reminder{stored}, now)) != 2 {
		t.Fatal("follow-up reminder hid mail")
	}
	imap := mailbox.Message{UID: 7, Validity: 10, MessageID: "<same@example.test>"}
	oldKey, err := ReminderMessageKey(r.Account, "INBOX", imap)
	if err != nil {
		t.Fatal(err)
	}
	imap.Validity++
	newKey, _ := ReminderMessageKey(r.Account, "INBOX", imap)
	otherFolder, _ := ReminderMessageKey(r.Account, "Archive", imap)
	if oldKey == newKey || otherFolder == newKey {
		t.Fatal("bare IMAP UID was reused across UIDVALIDITY or mailbox")
	}
	imap.Validity = 0
	if _, err := ReminderMessageKey(r.Account, "INBOX", imap); err == nil {
		t.Fatal("accepted an unsafe bare UID identity")
	}
}

func TestReminderRetriesDeliveryAndDeduplicatesSuccess(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	r, _ := reminderFixture(t, ReminderFollowUp)
	calls := 0
	deliver := func(context.Context, Reminder) error {
		calls++
		if calls == 1 {
			return errors.New("desktop session unavailable")
		}
		return nil
	}
	stats, err := ProcessReminders(context.Background(), r.Due, func(string) bool { return true }, deliver)
	if err == nil || stats.Failed != 1 {
		t.Fatalf("failure falsely marked delivered: %+v, %v", stats, err)
	}
	records, err := ReminderRecords(r.Account)
	if err != nil || records[0].State != ReminderDue || records[0].Error == "" || records[0].Hidden(r.Due) {
		t.Fatalf("failed reminder was lost: %+v, %v", records, err)
	}
	if _, err := ProcessReminders(context.Background(), r.Due.Add(30*time.Second), func(string) bool { return true }, deliver); err != nil || calls != 1 {
		t.Fatalf("retry deadline ignored: calls=%d err=%v", calls, err)
	}
	for range 2 {
		stats, err = ProcessReminders(context.Background(), r.Due.Add(time.Minute), func(string) bool { return true }, deliver)
		if err != nil {
			t.Fatal(err)
		}
	}
	if calls != 2 {
		t.Fatalf("successful notification delivered again: %d calls", calls)
	}
	records, _ = ReminderRecords(r.Account)
	if records[0].State != ReminderNotified || records[0].Attempts != 2 || !records[0].RetryAt.IsZero() {
		t.Fatalf("successful retry not persisted: %+v", records[0])
	}
}

func TestReminderNotificationClaimExcludesConcurrentWorker(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	r, _ := reminderFixture(t, ReminderFollowUp)
	started, release, finished := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	var calls atomic.Int32
	go func() {
		_, err := ProcessReminders(context.Background(), r.Due, func(string) bool { return true }, func(context.Context, Reminder) error {
			calls.Add(1)
			close(started)
			<-release
			return nil
		})
		finished <- err
	}()
	select {
	case <-started:
	case err := <-finished:
		t.Fatalf("worker ended before claiming reminder: %v", err)
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("worker did not claim reminder")
	}
	_, err := ProcessReminders(context.Background(), r.Due, func(string) bool { return true }, func(context.Context, Reminder) error { calls.Add(1); return nil })
	close(release)
	if firstErr := <-finished; firstErr != nil || err != nil || calls.Load() != 1 {
		t.Fatalf("claim did not exclude concurrent delivery: calls=%d first=%v second=%v", calls.Load(), firstErr, err)
	}
}

func TestReminderClaimSurvivesWorkerCrash(t *testing.T) {
	if os.Getenv("POSTE_REMINDER_CRASH_HELPER") == "1" {
		records, err := ReminderRecords("")
		if err != nil || len(records) != 1 {
			os.Exit(2)
		}
		_, _ = ProcessReminders(context.Background(), records[0].Due, func(string) bool { return true }, func(context.Context, Reminder) error { os.Exit(23); return nil })
		os.Exit(3)
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	r, _ := reminderFixture(t, ReminderFollowUp)
	command := exec.Command(os.Args[0], "-test.run=^TestReminderClaimSurvivesWorkerCrash$")
	command.Env = append(os.Environ(), "POSTE_REMINDER_CRASH_HELPER=1")
	var exit *exec.ExitError
	if err := command.Run(); !errors.As(err, &exit) || exit.ExitCode() != 23 {
		t.Fatalf("crash helper did not stop during claimed delivery: %v", err)
	}
	calls := 0
	stats, err := ProcessReminders(context.Background(), r.Due, func(string) bool { return true }, func(context.Context, Reminder) error { calls++; return nil })
	if err != nil || calls != 1 || stats.Delivered != 1 {
		t.Fatalf("crashed worker claim stranded reminder: %+v calls=%d err=%v", stats, calls, err)
	}
}

func TestInvalidExactReminderDeadlineDoesNotReplaceSchedule(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	r, now := reminderFixture(t, ReminderSnooze)
	if err := RescheduleReminder(r.ID, now, now); err == nil {
		t.Fatal("accepted nonfuture deadline")
	}
	records, err := ReminderRecords(r.Account)
	if err != nil || len(records) != 1 || !records[0].Due.Equal(r.Due) {
		t.Fatalf("invalid reschedule changed saved deadline: %+v %v", records, err)
	}
	retryKey := records[0].NotificationKey()
	if err := RescheduleReminder(r.ID, r.Due.Add(time.Hour), now); err != nil {
		t.Fatal(err)
	}
	records, err = ReminderRecords(r.Account)
	if err != nil || records[0].NotificationKey() == retryKey {
		t.Fatalf("rescheduled deadline reused prior notification dedup identity: %+v %v", records, err)
	}
}

func TestReminderRescheduleSurvivesReceiptCleanupFailure(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	r, now := reminderFixture(t, ReminderSnooze)
	directory, err := localfs.ConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	blockedState := filepath.Join(directory, "notifications")
	if err := os.WriteFile(blockedState, []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	due := r.Due.Add(time.Hour)
	if err := RescheduleReminder(r.ID, due, now); err != nil {
		t.Fatalf("receipt outage blocked atomic accepted replacement: %v", err)
	}
	records, err := ReminderRecords(r.Account)
	if err != nil || len(records) != 1 || records[0].State != ReminderScheduled || !records[0].Due.Equal(due) || !records[0].Hidden(now) {
		t.Fatalf("reschedule lost accepted deadline: %+v, %v", records, err)
	}
	if len(records[0].RetiredNotificationKeys) != 1 || records[0].RetiredNotificationKeys[0] != r.NotificationKey() {
		t.Fatalf("old receipt key not durably retained: %+v", records[0])
	}
	if _, err := ProcessReminders(context.Background(), now, nil, nil); err == nil {
		t.Fatal("expected failed cleanup while state directory is unavailable")
	}
	records, err = ReminderRecords(r.Account)
	if err != nil || !records[0].Due.Equal(due) || !records[0].Hidden(now) || len(records[0].RetiredNotificationKeys) != 1 {
		t.Fatalf("cleanup failure changed replacement deadline: %+v, %v", records, err)
	}
	if err := os.Remove(blockedState); err != nil {
		t.Fatal(err)
	}
	if _, err := ProcessReminders(context.Background(), now, nil, nil); err != nil {
		t.Fatal(err)
	}
	records, err = ReminderRecords(r.Account)
	if err != nil || len(records[0].RetiredNotificationKeys) != 0 || !records[0].Hidden(now) {
		t.Fatalf("future reminder cleanup lost accepted schedule: %+v, %v", records, err)
	}
}

func TestReminderRetirementBackpressurePreservesCurrentDeadline(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	r, now := reminderFixture(t, ReminderSnooze)
	for i := 1; i <= maxRetiredReminderKeys; i++ {
		if err := RescheduleReminder(r.ID, r.Due.Add(time.Duration(i)*time.Hour), now); err != nil {
			t.Fatal(err)
		}
	}
	before, err := readReminder(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := RescheduleReminder(r.ID, before.Due.Add(time.Hour), now); err == nil {
		t.Fatal("unbounded receipt retirement queue accepted")
	}
	after, err := readReminder(r.ID)
	if err != nil || !after.Due.Equal(before.Due) || after.State != before.State || !after.Hidden(now) || len(after.RetiredNotificationKeys) != maxRetiredReminderKeys {
		t.Fatalf("capacity rejection lost current deadline: before=%+v after=%+v err=%v", before, after, err)
	}
}

func TestReminderCanReturnToPreviouslyRetiredDeadline(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	r, now := reminderFixture(t, ReminderSnooze)
	if err := RescheduleReminder(r.ID, r.Due.Add(time.Hour), now); err != nil {
		t.Fatal(err)
	}
	if err := RescheduleReminder(r.ID, r.Due, now); err != nil {
		t.Fatal(err)
	}
	reloaded, err := readReminder(r.ID)
	if err != nil || !reloaded.Due.Equal(r.Due) || !reloaded.Hidden(now) {
		t.Fatalf("returning to old time corrupted reminder: %+v, %v", reloaded, err)
	}
	for _, key := range reloaded.RetiredNotificationKeys {
		if key == reloaded.NotificationKey() {
			t.Fatal("active notification key also scheduled for retirement")
		}
	}
}
