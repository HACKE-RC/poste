package mailbox

import (
	"context"
	"io"
	"log"
	"testing"
	"time"

	"github.com/emersion/go-imap/backend/memory"
	"github.com/emersion/go-imap/client"
	"github.com/emersion/go-imap/server"
)

func connectionFixture(t *testing.T) *Gmail {
	t.Helper()
	listener, dial := testTLS(t)
	srv := server.New(memory.New())
	srv.ErrorLog = log.New(io.Discard, "", 0)
	go func() { _ = srv.Serve(listener) }()
	t.Cleanup(func() { _ = srv.Close() })
	g := &Gmail{Email: "username", Password: "password", dialTLS: dial}
	t.Cleanup(g.Close)
	if _, err := g.Folders(); err != nil {
		t.Fatal(err)
	}
	return g
}

func TestIdleOutlivesOrdinaryCommandTimeout(t *testing.T) {
	g := connectionFixture(t)
	g.listing.client.Timeout = 100 * time.Millisecond
	if err := g.WaitForMailboxUpdate(context.Background(), "INBOX", 350*time.Millisecond); err != nil {
		t.Fatalf("IDLE inherited the short command timeout: %v", err)
	}
	if g.listing.client.Timeout != 100*time.Millisecond {
		t.Fatal("ordinary command timeout was not restored")
	}
	if _, err := g.Folders(); err != nil {
		t.Fatalf("connection was unusable after IDLE: %v", err)
	}
}

func TestCommandDeadlineDoesNotKillUnusedSession(t *testing.T) {
	g := connectionFixture(t)
	for _, background := range []bool{false, true} {
		run := g.withClient
		if background {
			run = func(command func(*client.Client) error) error {
				return g.withBackground(context.Background(), command)
			}
			// Its first request rides on the listing session while it signs in.
			if err := run(func(c *client.Client) error { return c.Noop() }); err != nil {
				t.Fatal(err)
			}
			requireSignedIn(t, &g.background)
		}
		var original *client.Client
		if err := run(func(c *client.Client) error {
			original = c
			c.Timeout = 100 * time.Millisecond
			return c.Noop()
		}); err != nil {
			t.Fatal(err)
		}
		select {
		case <-original.LoggedOut():
			t.Fatalf("background=%v: finished command left a socket deadline", background)
		case <-time.After(250 * time.Millisecond):
		}
		if err := run(func(c *client.Client) error {
			if c != original {
				t.Fatal("healthy session was replaced")
			}
			return c.Noop()
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestClosedReaderReconnectsBeforeNextCommand(t *testing.T) {
	g := connectionFixture(t)
	original := g.listing.client
	if err := g.listing.conn.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-original.LoggedOut():
	case <-time.After(time.Second):
		t.Fatal("reader did not detect the closed socket")
	}
	if _, err := g.Folders(); err != nil {
		t.Fatalf("next command reused the dead reader: %v", err)
	}
	if g.listing.client == original {
		t.Fatal("dead session was reused")
	}
}
