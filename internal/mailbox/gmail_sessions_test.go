package mailbox

import (
	"context"
	"io"
	"log"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emersion/go-imap/backend/memory"
	"github.com/emersion/go-imap/server"
)

// gatedDials is a Gmail account on a local server whose connections the test
// can count, and hold back after the first.
type gatedDials struct {
	g       *Gmail
	dialed  atomic.Int32
	hold    chan struct{} // closed: connections after the first may be dialed
	mu      sync.Mutex
	dialing int
	most    int // the most sign-ins under way at once
}

func gatedGmail(t *testing.T, held bool) *gatedDials {
	t.Helper()
	listener, dial := testTLS(t)
	srv := server.New(memory.New())
	srv.ErrorLog = log.New(io.Discard, "", 0)
	go func() { _ = srv.Serve(listener) }()
	d := &gatedDials{hold: make(chan struct{})}
	if !held {
		close(d.hold)
	}
	d.g = &Gmail{Email: "username", Password: "password", dialTLS: func(addr string) (net.Conn, error) {
		if d.dialed.Add(1) > 1 {
			<-d.hold
		}
		d.mu.Lock()
		d.dialing++
		d.most = max(d.most, d.dialing)
		d.mu.Unlock()
		defer func() {
			d.mu.Lock()
			d.dialing--
			d.mu.Unlock()
		}()
		time.Sleep(20 * time.Millisecond) // long enough for sign-ins to overlap if they could
		return dial(addr)
	}}
	t.Cleanup(func() {
		select {
		case <-d.hold:
		default:
			close(d.hold)
		}
		d.g.Close()
		_ = srv.Close()
	})
	return d
}

func requireSignedIn(t *testing.T, s *gmailSession) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !s.open.Load(); {
		if time.Now().After(deadline) {
			t.Fatal("session never signed in")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// within fails the test unless run returns in time: the request waited for a
// connection that is being held back.
func within(t *testing.T, what string, run func() error) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- run() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("%s waited for another session to sign in", what)
	}
}

func readFirstMessage(g *Gmail) error {
	letter, err := g.Read(context.Background(), "INBOX", Message{UID: 6, Validity: 1})
	if err == nil && !strings.Contains(letter.Body, "Hi there") {
		return io.ErrUnexpectedEOF
	}
	return err
}

func refreshInbox(g *Gmail) error {
	page, err := g.ListPageBackground(context.Background(), "INBOX", "", 0, 0, 20)
	if err == nil && len(page.Messages) != 1 {
		return io.ErrUnexpectedEOF
	}
	return err
}

// Signing a session in takes Gmail more than a second, sometimes several. The
// first refresh and the first message after connecting must not wait for a
// second sign-in while the session that listed the folders is idle.
func TestFirstRequestsDoNotWaitForASecondSignIn(t *testing.T) {
	d := gatedGmail(t, true)
	if _, err := d.g.Folders(); err != nil {
		t.Fatal(err)
	}
	// Every connection after the first is still held back.
	within(t, "first refresh", func() error { return refreshInbox(d.g) })
	within(t, "first message", func() error { return readFirstMessage(d.g) })
	close(d.hold)
	requireSignedIn(t, &d.g.background)
	requireSignedIn(t, &d.g.reader)
	// From here on each kind of work has its own session.
	within(t, "later message", func() error { return readFirstMessage(d.g) })
	within(t, "later refresh", func() error { return refreshInbox(d.g) })
	if dialed := d.dialed.Load(); dialed != 3 {
		t.Fatalf("the account uses %d connections", dialed)
	}
	if d.g.reader.client == d.g.listing.client || d.g.background.client == d.g.listing.client || d.g.background.client == d.g.reader.client {
		t.Fatal("sessions share a connection")
	}
}

// Of two sign-ins to one Gmail account that overlapped, one was often answered
// only after five to ten seconds.
func TestSessionsSignInOneAtATime(t *testing.T) {
	d := gatedGmail(t, false)
	var work sync.WaitGroup
	work.Go(func() { _, _ = d.g.Folders() })
	work.Go(func() { _ = refreshInbox(d.g) })
	work.Go(func() { _ = readFirstMessage(d.g) })
	work.Wait()
	// Whichever sessions the requests above did not sign in are signed in now.
	within(t, "refresh", func() error { return refreshInbox(d.g) })
	requireSignedIn(t, &d.g.background)
	within(t, "message", func() error { return readFirstMessage(d.g) })
	requireSignedIn(t, &d.g.reader)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.most != 1 {
		t.Fatalf("%d sign-ins overlapped", d.most)
	}
}

// A sign-in still on its way when the account is closed must not leave a
// connection behind, and closing must not wait for it.
func TestClosingDoesNotWaitForASessionStillSigningIn(t *testing.T) {
	d := gatedGmail(t, true)
	if _, err := d.g.Folders(); err != nil {
		t.Fatal(err)
	}
	within(t, "first refresh", func() error { return refreshInbox(d.g) }) // starts the housekeeping sign-in
	within(t, "close", func() error { d.g.Close(); return nil })
	close(d.hold)
	for deadline := time.Now().Add(5 * time.Second); d.g.background.opening.Load(); {
		if time.Now().After(deadline) {
			t.Fatal("background sign-in never finished")
		}
		time.Sleep(2 * time.Millisecond)
	}
	d.g.background.mu.Lock()
	defer d.g.background.mu.Unlock()
	if d.g.background.client != nil {
		t.Fatal("a session stayed signed in after the account was closed")
	}
}

// Closing is final. A request that comes afterwards used to sign the account
// in again, and nothing closed that connection.
func TestRequestsAfterClosingDoNotSignInAgain(t *testing.T) {
	d := gatedGmail(t, false)
	if _, err := d.g.Folders(); err != nil {
		t.Fatal(err)
	}
	d.g.Close()
	if _, err := d.g.Folders(); err == nil {
		t.Fatal("a closed account listed its folders")
	}
	if err := refreshInbox(d.g); err == nil {
		t.Fatal("a closed account listed its Inbox")
	}
	if err := readFirstMessage(d.g); err == nil {
		t.Fatal("a closed account read a message")
	}
	if dialed := d.dialed.Load(); dialed != 1 {
		t.Fatalf("a closed account opened %d more connections", dialed-1)
	}
}
