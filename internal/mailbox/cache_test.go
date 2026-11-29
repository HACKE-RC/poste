package mailbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

type countedReader struct {
	Service
	mu    sync.Mutex
	calls int
	fail  bool
	delay time.Duration
}

func (c *countedReader) Read(_ context.Context, folder string, m Message) (Letter, error) {
	c.mu.Lock()
	c.calls++
	fail := c.fail
	c.mu.Unlock()
	time.Sleep(c.delay)
	if fail {
		return Letter{}, fmt.Errorf("offline")
	}
	return Letter{Message: m, Body: "body", HTMLKnown: true}, nil
}
func TestCacheCoalescesAndUsesFreshMetadata(t *testing.T) {
	raw := &countedReader{delay: 10 * time.Millisecond}
	cache := NewCache(raw)
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := cache.Read(context.Background(), "INBOX", Message{UID: 1, Validity: 1}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if raw.calls != 1 {
		t.Fatalf("%d reads; expected one", raw.calls)
	}
	fresh := Message{UID: 1, Validity: 1, Unread: true, Starred: true, Subject: "Fresh"}
	l, err := cache.Read(context.Background(), "INBOX", fresh)
	if err != nil || l.Message != fresh {
		t.Fatalf("cached envelope stale: %#v", l)
	}
	for _, m := range []Message{{UID: 1, Validity: 2}, {UID: 2, Validity: 1}} {
		_, _ = cache.Read(context.Background(), "INBOX", m)
	}
	_, _ = cache.Read(context.Background(), "Sent", fresh)
	if raw.calls != 4 {
		t.Fatal("cache crossed folder/UID validity boundary")
	}
}
func TestCacheEvictsAndDoesNotRememberErrors(t *testing.T) {
	raw := &countedReader{fail: true}
	cache := NewCache(raw)
	_, _ = cache.Read(context.Background(), "INBOX", Message{UID: 1})
	raw.fail = false
	if _, err := cache.Read(context.Background(), "INBOX", Message{UID: 1}); err != nil {
		t.Fatal("failed read cached")
	}
	for uid := uint32(2); uid <= 34; uid++ {
		_, _ = cache.Read(context.Background(), "INBOX", Message{UID: uid})
	}
	if cache.lru.Len() != 32 {
		t.Fatal("unbounded cache")
	}
	before := raw.calls
	_, _ = cache.Read(context.Background(), "INBOX", Message{UID: 1})
	if raw.calls != before+1 {
		t.Fatal("old entry not evicted")
	}
}
func TestReadableTextKeepsParagraphsAndIndentation(t *testing.T) {
	input := "\n\nHello\n \n\n\t\n    code\n    more code\n\n\nBye\n\n"
	want := "Hello\n\n    code\n    more code\n\nBye"
	if got := readableText(input); got != want {
		t.Fatalf("%q", got)
	}
}
func TestGmailSearchIsOneQuotedArgument(t *testing.T) {
	query := "from:name@example.com subject:\"hello there\"\r\nTAG DELETE INBOX"
	cmd := gmailSearchCommand(query)
	if cmd.Name != "UID SEARCH" || len(cmd.Arguments) != 2 || cmd.Arguments[1] != query {
		t.Fatal("query must remain an IMAP string, not command text")
	}
	if _, ok := cmd.Arguments[1].(string); !ok {
		t.Fatal("query is not a quoted string")
	}
	if !strings.Contains(fmt.Sprint(cmd.Arguments[0]), "X-GM-RAW") {
		t.Fatal("not Gmail syntax")
	}
}

func TestLoginFailureSeparatesCredentialsFromConnectivity(t *testing.T) {
	for _, tc := range []struct {
		err  error
		auth bool
	}{{errors.New("Invalid credentials (Failure)"), true}, {errors.New("Application-specific password required"), true}, {errors.New("temporarily unavailable"), false}, {io.EOF, false}} {
		if got := errors.Is(loginFailure(gmailServer, tc.err), ErrAuthentication); got != tc.auth {
			t.Fatalf("%v classified auth=%v", tc.err, got)
		}
	}
}
