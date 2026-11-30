package background

import (
	"context"
	"io"
	"log"
	"sync/atomic"
	"testing"
	"time"
)

// An already-running password worker must not keep reconnecting with its old
// in-memory password after the same mailbox is upgraded to browser sign-in.
func TestDaemonReopensAccountWhenAuthorizationChanges(t *testing.T) {
	const email = "person@example.com"
	updates := make(chan rememberedAccount, 2)
	current := rememberedAccount{key: email}
	type event struct {
		id      int32
		started bool
	}
	events := make(chan event, 8)
	var starts atomic.Int32
	d := daemon{
		accounts: func() (map[string]rememberedAccount, error) {
			select {
			case current = <-updates:
			default:
			}
			return map[string]rememberedAccount{email: current}, nil
		},
		runAccount: func(ctx context.Context, key string, _ *log.Logger) {
			if key != email {
				t.Errorf("worker opened %q instead of its account", key)
			}
			id := starts.Add(1)
			events <- event{id, true}
			<-ctx.Done()
			events <- event{id, false}
		},
		reminders: func(ctx context.Context, _ *log.Logger) { <-ctx.Done() },
		scan:      time.Millisecond,
		grace:     time.Second,
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.run(ctx, io.Discard) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(2 * time.Second):
			t.Error("account workers did not stop")
		}
	})
	await := func() event {
		t.Helper()
		select {
		case e := <-events:
			return e
		case <-time.After(2 * time.Second):
			t.Fatal("account worker did not react to authorization change")
			return event{}
		}
	}
	if first := await(); first != (event{1, true}) {
		t.Fatalf("initial worker: %+v", first)
	}
	for i, identity := range []rememberedAccount{
		{key: email, auth: "google", clientID: "first-client"},
		{key: email, auth: "google", clientID: "replacement-client"},
		{key: email, auth: "fastmail", clientID: "fastmail-client"},
		{key: email, auth: "fastmail", clientID: "replacement-fastmail-client"},
		{key: email},
	} {
		updates <- identity
		seen := map[event]bool{await(): true, await(): true}
		if !seen[event{int32(i + 1), false}] || !seen[event{int32(i + 2), true}] {
			t.Fatalf("authorization change left the old connection running: %+v", seen)
		}
	}
}
