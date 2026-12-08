package background

import (
	"context"
	"io"
	"log"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hacke-rc/poste/internal/account"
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

func TestRememberedAccountTracksConnectionFieldsOnly(t *testing.T) {
	base := account.Identity{
		Email:        "person@example.com",
		Provider:     account.CustomProvider,
		IMAPHost:     "imap1.example.com",
		IMAPPort:     993,
		IMAPSecurity: "tls",
		IMAPUser:     "u1",
		SMTPHost:     "smtp1.example.com",
		SMTPPort:     465,
		SMTPSecurity: "tls",
		SMTPUser:     "u1",
		Name:         "Alice",
		Signature:    "Best",
	}
	displayOnly := base
	displayOnly.Name = "Alice Updated"
	displayOnly.Signature = "Regards"
	if rememberedAccountFor(base) != rememberedAccountFor(displayOnly) {
		t.Fatal("display-only Name/Signature change triggered a worker restart")
	}
	mutated := []account.Identity{
		func(id account.Identity) account.Identity { id.IMAPHost = "imap2.example.com"; return id }(base),
		func(id account.Identity) account.Identity { id.IMAPPort = 143; return id }(base),
		func(id account.Identity) account.Identity { id.IMAPSecurity = "starttls"; return id }(base),
		func(id account.Identity) account.Identity { id.IMAPUser = "u2"; return id }(base),
		func(id account.Identity) account.Identity { id.SMTPHost = "smtp2.example.com"; return id }(base),
		func(id account.Identity) account.Identity { id.SMTPPort = 587; return id }(base),
		func(id account.Identity) account.Identity { id.SMTPSecurity = "starttls"; return id }(base),
		func(id account.Identity) account.Identity { id.SMTPUser = "u2"; return id }(base),
		func(id account.Identity) account.Identity { id.Tenant = "organizations"; return id }(base),
		func(id account.Identity) account.Identity { id.Provider = account.FastmailProvider; return id }(base),
	}
	for i, changed := range mutated {
		if rememberedAccountFor(base) == rememberedAccountFor(changed) {
			t.Fatalf("connection-relevant edit #%d did not change rememberedAccount", i)
		}
	}
}

func TestDaemonWaitsForOldWorkerBeforeStartingReplacement(t *testing.T) {
	const email = "person@example.com"
	updates := make(chan rememberedAccount, 1)
	current := rememberedAccount{key: email, imapHost: "imap1.example.com"}
	var active atomic.Int32
	var overlap atomic.Bool
	firstStarted := make(chan struct{})
	secondStarted := make(chan struct{})
	var starts atomic.Int32

	d := daemon{
		accounts: func() (map[string]rememberedAccount, error) {
			select {
			case current = <-updates:
			default:
			}
			return map[string]rememberedAccount{email: current}, nil
		},
		runAccount: func(ctx context.Context, _ string, _ *log.Logger) {
			if active.Add(1) > 1 {
				overlap.Store(true)
			}
			defer active.Add(-1)
			n := starts.Add(1)
			if n == 1 {
				close(firstStarted)
			} else if n == 2 {
				close(secondStarted)
			}
			<-ctx.Done()
			if n == 1 {
				time.Sleep(40 * time.Millisecond)
			}
		},
		reminders: func(ctx context.Context, _ *log.Logger) { <-ctx.Done() },
		scan:      5 * time.Millisecond,
		grace:     time.Second,
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.run(ctx, io.Discard) }()
	defer func() {
		cancel()
		<-done
	}()

	select {
	case <-firstStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("initial worker never started")
	}
	updates <- rememberedAccount{key: email, imapHost: "imap2.example.com"}
	select {
	case <-secondStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("replacement worker never started")
	}
	if overlap.Load() {
		t.Fatal("replacement worker started before previous worker exited")
	}
}
