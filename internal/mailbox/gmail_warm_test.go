package mailbox

import (
	"context"
	"io"
	"log"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emersion/go-imap/backend/memory"
	"github.com/emersion/go-imap/server"
)

// gatedDials is a Gmail account on a local server whose connections the test
// can count, and hold back after the first.
type gatedDials struct {
	g      *Gmail
	dialed atomic.Int32
	hold   chan struct{} // closed: connections after the first may be dialed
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

func (d *gatedDials) requireDialed(t *testing.T, connections int32) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); d.dialed.Load() < connections; {
		if time.Now().After(deadline) {
			t.Fatalf("%d of %d connections were opened", d.dialed.Load(), connections)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func requireFirstMessage(t *testing.T, g *Gmail) {
	t.Helper()
	read := make(chan error, 1)
	go func() {
		letter, err := g.Read(context.Background(), "INBOX", Message{UID: 6, Validity: 1})
		if err == nil && !strings.Contains(letter.Body, "Hi there") {
			err = io.ErrUnexpectedEOF
		}
		read <- err
	}()
	select {
	case err := <-read:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("message never opened")
	}
}

// Signing a session in takes Gmail more than a second, sometimes several. The
// first message must not wait for the reader's sign-in while the session that
// listed the mailbox sits idle.
func TestFirstMessageDoesNotWaitForTheReaderSessionToSignIn(t *testing.T) {
	d := gatedGmail(t, true)
	if _, err := d.g.Folders(); err != nil {
		t.Fatal(err)
	}
	requireFirstMessage(t, d.g) // the reader's connection is still held back
	close(d.hold)
	for deadline := time.Now().Add(5 * time.Second); !d.g.readerOpen.Load(); {
		if time.Now().After(deadline) {
			t.Fatal("reader session never opened")
		}
		time.Sleep(2 * time.Millisecond)
	}
	// From here on reads have their own session.
	requireFirstMessage(t, d.g)
	if dialed := d.dialed.Load(); dialed != 2 {
		t.Fatalf("listing and reading use %d connections", dialed)
	}
}

// The refresh that follows a sign-in has its own session. Opened beside the
// account's first command, it does not add its sign-in to the wait.
func TestWarmedSessionServesTheFirstRefresh(t *testing.T) {
	d := gatedGmail(t, false)
	Warm(NewCache(d.g))
	d.requireDialed(t, 1)
	page, err := d.g.ListPageBackground(context.Background(), "INBOX", "", 0, 0, 20)
	if err != nil || len(page.Messages) != 1 {
		t.Fatalf("first refresh: %v", err)
	}
	if dialed := d.dialed.Load(); dialed != 1 {
		t.Fatalf("first refresh opened connection %d", dialed)
	}
	// A service that keeps no connections has nothing to warm.
	Warm(NewDemo())
}
