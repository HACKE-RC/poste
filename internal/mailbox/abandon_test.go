package mailbox

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emersion/go-imap/backend/memory"
	"github.com/emersion/go-imap/server"
)

// abandonable starts list with a context the returned function ends.
func abandonable(list func(context.Context) (Page, error)) (abandon context.CancelFunc, done chan error) {
	ctx, abandon := context.WithCancel(context.Background())
	done = make(chan error, 1)
	go func() {
		_, err := list(ctx)
		done <- err
	}()
	return abandon, done
}

func requireAbandoned(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("abandoned listing returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("abandoned listing kept running")
	}
}

// stallingConn holds back writes while stalled, like a link that went silent
// in the middle of a command.
type stallingConn struct {
	net.Conn
	stalled atomic.Bool
	blocked chan struct{} // receives when a write is held back
	resumed chan struct{}
	closed  chan struct{}
	once    sync.Once
}

func (c *stallingConn) Write(p []byte) (int, error) {
	if c.stalled.Load() {
		select {
		case c.blocked <- struct{}{}:
		default:
		}
		select {
		case <-c.resumed:
		case <-c.closed:
			return 0, net.ErrClosed
		}
	}
	return c.Conn.Write(p)
}

func (c *stallingConn) resume() {
	c.stalled.Store(false)
	close(c.resumed)
}

func (c *stallingConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return c.Conn.Close()
}

// stalledSearch connects a Gmail account to a local server, then starts a
// search whose command is stuck on a stalled connection. conns lists every
// connection the account has opened.
func stalledSearch(t *testing.T, grace time.Duration) (g *Gmail, conns *[]*stallingConn, abandon context.CancelFunc, search chan error) {
	t.Helper()
	listener, dial := testTLS(t)
	srv := server.New(memory.New())
	srv.ErrorLog = log.New(io.Discard, "", 0)
	go func() { _ = srv.Serve(listener) }()
	t.Cleanup(func() { _ = srv.Close() })
	conns = new([]*stallingConn)
	g = &Gmail{Email: "username", Password: "password", abandonGrace: grace, dialTLS: func(addr string) (net.Conn, error) {
		conn, err := dial(addr)
		if err != nil {
			return nil, err
		}
		stalling := &stallingConn{Conn: conn, blocked: make(chan struct{}, 1), resumed: make(chan struct{}), closed: make(chan struct{})}
		*conns = append(*conns, stalling)
		return stalling, nil
	}}
	t.Cleanup(g.Close)
	if _, err := g.Folders(); err != nil {
		t.Fatal(err)
	}
	first := (*conns)[0]
	first.stalled.Store(true)
	abandon, search = abandonable(func(ctx context.Context) (Page, error) {
		return g.ListPage(ctx, "INBOX", "slow search", 0, 0, 20)
	})
	select {
	case <-first.blocked:
	case <-time.After(5 * time.Second):
		t.Fatal("search never reached the server connection")
	}
	return g, conns, abandon, search
}

func TestStuckAbandonedGmailListingIsCutOff(t *testing.T) {
	g, conns, abandon, stuck := stalledSearch(t, 20*time.Millisecond)
	// A search queued behind the stuck one is abandoned before it starts.
	abandonQueued, queued := abandonable(func(ctx context.Context) (Page, error) {
		return g.ListPage(ctx, "INBOX", "next search", 0, 0, 20)
	})
	abandonQueued()
	abandon()
	requireAbandoned(t, stuck)
	requireAbandoned(t, queued)
	if len(*conns) != 1 {
		t.Fatalf("abandoned listings opened %d extra connections", len(*conns)-1)
	}
	page, err := g.ListPage(context.Background(), "INBOX", "", 0, 0, 20)
	if err != nil || page.Total != 1 || len(*conns) != 2 {
		t.Fatalf("account did not answer on a fresh session: %#v %v connections=%d", page, err, len(*conns))
	}
}

// Reconnecting costs more than letting a nearly finished command complete, so
// an abandoned listing that returns within the grace period keeps its session.
func TestAbandonedGmailListingMayFinishWithinGrace(t *testing.T) {
	g, conns, abandon, search := stalledSearch(t, time.Minute)
	abandon()
	(*conns)[0].resume()
	select {
	case err := <-search:
		if err != nil {
			t.Fatalf("listing that finished in time reported %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("resumed listing never finished")
	}
	if _, err := g.ListPage(context.Background(), "INBOX", "", 0, 0, 20); err != nil || len(*conns) != 1 {
		t.Fatalf("session was not kept: %v connections=%d", err, len(*conns))
	}
}

func TestAbandonedGraphListingStopsItsRequest(t *testing.T) {
	started, stopped := make(chan struct{}, 1), make(chan struct{})
	g, _ := graphFixture(t, func(_ http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-r.Context().Done()
		close(stopped)
	})
	abandon, done := abandonable(func(ctx context.Context) (Page, error) {
		return g.ListPage(ctx, "inbox", "slow search", 0, 0, 20)
	})
	<-started
	abandon()
	requireAbandoned(t, done)
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("Graph request outlived its abandoned listing")
	}
}

// An abandoned listing is not a provider outage: it must not be answered with
// the cached page or a local search, which nobody is waiting for.
func TestAbandonedListingIsNotAnsweredFromCache(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store, _ := OpenStore("you@example.com")
	provider := &mergedFixture{}
	service := WithStore(provider, store)
	if _, err := service.ListPage(context.Background(), "native-inbox", "", 0, 0, 20); err != nil {
		t.Fatal(err)
	}
	provider.stalled = make(chan struct{})
	for _, query := range []string{"", "cached words"} {
		ctx, abandon := context.WithCancel(context.Background())
		type answer struct {
			page Page
			err  error
		}
		done := make(chan answer, 1)
		go func() {
			page, err := service.ListPage(ctx, "native-inbox", query, 0, 0, 20)
			done <- answer{page, err}
		}()
		<-provider.stalled
		abandon()
		if got := <-done; !errors.Is(got.err, context.Canceled) || len(got.page.Messages) != 0 {
			t.Fatalf("query %q: abandoned listing answered with %d messages, %v", query, len(got.page.Messages), got.err)
		}
	}
}

func TestAbandonedUnifiedListingStopsEveryAccount(t *testing.T) {
	slow := &mergedFixture{stalled: make(chan struct{})}
	u := NewUnified([]*UnifiedSource{{Key: "healthy", Service: &mergedFixture{}}, {Key: "slow", Service: slow}})
	abandon, done := abandonable(func(ctx context.Context) (Page, error) {
		return u.ListPage(ctx, "inbox", "old search", 0, 0, 20)
	})
	<-slow.stalled
	abandon()
	requireAbandoned(t, done)
	slow.stalled = nil
	page, err := u.ListPage(context.Background(), "inbox", "new search", 0, 0, 20)
	if err != nil || len(page.Messages) != 20 || page.Total != 130 || page.Notice != "" {
		t.Fatalf("listing after an abandoned one: %d messages total=%d notice=%q err=%v", len(page.Messages), page.Total, page.Notice, err)
	}
}
