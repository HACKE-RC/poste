package account

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/gofrs/flock"
)

// holdLock takes a config-directory lock the way another Poste process would.
func holdLock(t *testing.T, name string) {
	t.Helper()
	directory, err := ensureDir()
	if err != nil {
		t.Fatal(err)
	}
	held := flock.New(filepath.Join(directory, name))
	if locked, err := held.TryLock(); err != nil || !locked {
		t.Fatalf("could not take %s: %v", name, err)
	}
	t.Cleanup(func() { _ = held.Unlock() })
}

func TestLockHeldPastItsTimeoutIsReportedAsBusy(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	holdLock(t, "work.lock")
	busy := errors.New("busy in another process")
	ran := false
	run := func() error { ran = true; return nil }

	if err := withFileLock("work.lock", lockTimeout(30*time.Millisecond, 5*time.Millisecond), busy, run); err != busy || ran {
		t.Fatalf("held lock reported %v, ran=%v", err, ran)
	}
	deadline, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := withFileLock("work.lock", lockPolling(deadline, 5*time.Millisecond), busy, run); err != busy || ran {
		t.Fatalf("lock held past the caller's deadline reported %v, ran=%v", err, ran)
	}
	// A caller that gave up is not told the lock was busy.
	gaveUp, cancel := context.WithCancel(context.Background())
	cancel()
	if err := withFileLock("work.lock", lockPolling(gaveUp, 5*time.Millisecond), busy, run); !errors.Is(err, context.Canceled) || ran {
		t.Fatalf("cancelled wait reported %v, ran=%v", err, ran)
	}
}

// What the user sees when the other process still holds an account's lock.
func TestReminderEditDuringDeliverySaysRetry(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	r, now := reminderFixture(t, ReminderFollowUp)
	name, err := reminderFile(r.ID, ".lock")
	if err != nil {
		t.Fatal(err)
	}
	holdLock(t, name)
	if err := CancelReminder(r.ID, now); !errors.Is(err, errReminderBusy) {
		t.Fatalf("edit during delivery reported %v", err)
	}
}
