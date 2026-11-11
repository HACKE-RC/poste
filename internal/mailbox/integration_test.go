package mailbox

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emersion/go-imap/backend/memory"
	"github.com/emersion/go-imap/server"
)

func testTLS(t *testing.T) (net.Listener, func(string) (net.Conn, error)) {
	t.Helper()
	httpServer := httptest.NewTLSServer(nil)
	cfg := httpServer.TLS.Clone()
	trusted := httpServer.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	httpServer.Close()
	listener, err := tls.Listen("tcp", "127.0.0.1:0", cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	return listener, func(string) (net.Conn, error) {
		return tls.DialWithDialer(&net.Dialer{Timeout: time.Second}, "tcp", listener.Addr().String(), trusted)
	}
}
func TestIMAPOverTLS(t *testing.T) {
	listener, dial := testTLS(t)
	srv := server.New(memory.New())
	srv.ErrorLog = log.New(io.Discard, "", 0)
	go func() { _ = srv.Serve(listener) }()
	defer srv.Close()
	var dials atomic.Int32
	g := &Gmail{Email: "username", Password: "password", dialTLS: func(addr string) (net.Conn, error) {
		dials.Add(1)
		return dial(addr)
	}}
	folders, err := g.Folders()
	if err != nil || len(folders) != 1 || folders[0].Role != FolderInbox {
		t.Fatalf("folders: %#v %v", folders, err)
	}
	page, err := g.List("INBOX", "", 50)
	if err != nil || page.Total != 1 {
		t.Fatalf("list: %#v %v", page, err)
	}
	item := page.Messages[0]
	if item.UID != 6 || item.Unread {
		t.Fatalf("envelope %#v", item)
	}
	letter, err := g.Read(context.Background(), "INBOX", item)
	if err != nil || !strings.Contains(letter.Body, "Hi there") {
		t.Fatalf("read: %#v %v", letter, err)
	}
	if err = g.Flag("INBOX", item, FlagSeen, false); err != nil {
		t.Fatal(err)
	}
	page, err = g.List("INBOX", "", 50)
	if err != nil || !page.Messages[0].Unread {
		t.Fatalf("flag not persisted %v", err)
	}
	// PEEK must leave the unread flag alone.
	if _, err = g.Read(context.Background(), "INBOX", page.Messages[0]); err != nil {
		t.Fatal(err)
	}
	page, err = g.List("INBOX", "", 50)
	if err != nil || !page.Messages[0].Unread {
		t.Fatal("preview marked mail read")
	}
	found, err := g.List("INBOX", "Hi there", 50)
	if err != nil || found.Total != 1 {
		t.Fatalf("search: %#v %v", found, err)
	}
	missing, err := g.List("INBOX", "does-not-exist", 50)
	if err != nil || missing.Total != 0 {
		t.Fatalf("empty search: %#v %v", missing, err)
	}
	// The first read used the listing session while the reader signed in.
	requireSignedIn(t, &g.reader)
	if dials.Load() != 2 {
		t.Fatalf("listing and reading used %d IMAP sessions", dials.Load())
	}
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store, err := OpenStore(g.Email)
	if err != nil {
		t.Fatal(err)
	}
	wrapped := NewCache(WithStore(g, store))
	if _, err = ListPageBackground(context.Background(), wrapped, "INBOX", "", 0, 0, 20); err != nil {
		t.Fatal(err)
	}
	requireSignedIn(t, &g.background)
	if g.background.client == g.listing.client || g.reader.client == g.listing.client || g.reader.client == g.background.client {
		t.Fatal("background paging and reading did not get independent IMAP sessions")
	}
	if _, err = g.Read(context.Background(), "INBOX", page.Messages[0]); err != nil || dials.Load() != 3 {
		t.Fatal("read did not retain its IMAP session")
	}
	if _, err = ListPageBackground(context.Background(), wrapped, "INBOX", "", 0, 0, 20); err != nil || dials.Load() != 3 {
		t.Fatal("background paging did not retain its IMAP session")
	}
	stale := item
	stale.Validity++
	if err = g.Flag("INBOX", stale, FlagSeen, true); err == nil {
		t.Fatal("stale UIDVALIDITY accepted")
	}
	if err = g.Move("INBOX", item, "Trash"); err == nil {
		t.Fatalf("unsafe move fallback: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err = g.WaitForMailboxUpdate(ctx, "INBOX", time.Hour); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("IDLE did not stop with its context: %v", err)
	}
	bad := &Gmail{Email: g.Email, Password: "wrong-secret", dialTLS: dial}
	if _, err = bad.Folders(); err == nil || strings.Contains(err.Error(), bad.Password) {
		t.Fatalf("login error exposed secret: %v", err)
	}
}
func TestIMAPCursorPages(t *testing.T) {
	backend := memory.New()
	u, err := backend.Login(nil, "username", "password")
	if err != nil {
		t.Fatal(err)
	}
	inbox, err := u.GetMailbox("INBOX")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 44; i++ {
		body := fmt.Sprintf("From: sample@example.com\r\nSubject: Sample %d\r\n\r\nBody", i)
		if err := inbox.CreateMessage(nil, time.Now(), strings.NewReader(body)); err != nil {
			t.Fatal(err)
		}
	}
	listener, dial := testTLS(t)
	srv := server.New(backend)
	srv.ErrorLog = log.New(io.Discard, "", 0)
	go func() { _ = srv.Serve(listener) }()
	defer srv.Close()
	g := &Gmail{Email: "username", Password: "password", dialTLS: dial}
	seen := map[uint32]bool{}
	var before, validity uint32
	for _, want := range []int{20, 20, 5} {
		p, err := g.ListPage(context.Background(), "INBOX", "", before, validity, 20)
		if err != nil || len(p.Messages) != want || p.Total != 45 {
			t.Fatalf("page length=%d total=%d error=%v", len(p.Messages), p.Total, err)
		}
		for _, m := range p.Messages {
			if seen[m.UID] || (before != 0 && m.UID >= before) {
				t.Fatal("overlapping pages")
			}
			seen[m.UID] = true
		}
		before, validity = p.NextBefore, p.Validity
	}
	if before != 0 || len(seen) != 45 {
		t.Fatal("incomplete pagination")
	}
	if _, err := g.ListPage(context.Background(), "INBOX", "", 10, validity+1, 20); !errors.Is(err, ErrMailboxChanged) {
		t.Fatal("stale page accepted")
	}
	if _, err := g.ListPage(context.Background(), "INBOX", "", 0, 0, 0); err == nil {
		t.Fatal("invalid page size accepted")
	}
}

func TestSMTPOverTLS(t *testing.T) {
	listener, dial := testTLS(t)
	received := make(chan []byte, 1)
	serverErr := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			serverErr <- err
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		p := textproto.NewConn(conn)
		if err = p.PrintfLine("220 test ESMTP"); err != nil {
			serverErr <- err
			return
		}
		for {
			line, err := p.ReadLine()
			if err != nil {
				serverErr <- err
				return
			}
			verb := strings.Fields(line)[0]
			switch verb {
			case "EHLO":
				err = p.PrintfLine("250-test\r\n250 AUTH PLAIN")
			case "AUTH":
				err = p.PrintfLine("235 accepted")
			case "MAIL", "RCPT":
				err = p.PrintfLine("250 accepted")
			case "DATA":
				if err = p.PrintfLine("354 go ahead"); err == nil {
					var b []byte
					b, err = p.ReadDotBytes()
					if err == nil {
						received <- b
						err = p.PrintfLine("250 queued")
					}
				}
			case "QUIT":
				serverErr <- nil
				return
			default:
				err = p.PrintfLine("500 unsupported")
			}
			if err != nil {
				serverErr <- err
				return
			}
		}
	}()
	g := &Gmail{Email: "you@gmail.com", Password: "test-password", dialTLS: dial}
	if err := g.Send(Draft{To: "mira@example.com", Subject: "Test", Body: "Nothing leaves this local test server."}); err != nil {
		t.Fatal(err)
	}
	if err := <-serverErr; err != nil {
		t.Fatal(err)
	}
	select {
	case b := <-received:
		if !strings.Contains(string(b), "Nothing leaves this local test server.") {
			t.Fatalf("bad message %q", b)
		}
	case <-time.After(time.Second):
		t.Fatal("SMTP did not receive DATA")
	}
}
