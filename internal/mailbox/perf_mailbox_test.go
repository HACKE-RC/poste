package mailbox

import (
	"bytes"
	"context"
	"errors"
	"testing"
)

func TestStoreHasCompleteLetter(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store, err := OpenStore("complete@example.test")
	if err != nil {
		t.Fatal(err)
	}
	msg := Message{UID: 7, Validity: 3, Subject: "Hi"}
	if store.HasCompleteLetter("INBOX", msg) {
		t.Fatal("missing letter reported as complete")
	}
	store.SaveLetter("INBOX", Letter{Message: msg, Body: "text", HTMLKnown: false})
	if store.HasCompleteLetter("INBOX", msg) {
		t.Fatal("HTMLKnown=false letter reported as complete")
	}
	store.SaveLetter("INBOX", Letter{
		Message:     msg,
		Body:        "text",
		HTML:        "<p>html</p>",
		HTMLKnown:   true,
		Attachments: []Attachment{{Name: "big.bin", Data: bytes.Repeat([]byte("A"), 1<<20)}},
	})
	if !store.HasCompleteLetter("INBOX", msg) {
		t.Fatal("complete cached letter not detected")
	}
}

func TestMicrosoftUndoRejectsNonUndoableReceipt(t *testing.T) {
	g := &Microsoft{Email: "user@example.test"}
	if err := g.Undo(Receipt{Undoable: false}); !errors.Is(err, ErrUndoUnavailable) {
		t.Fatalf("Undo(Undoable=false) = %v, want ErrUndoUnavailable", err)
	}
}

func TestCleanUTF8ZeroAllocs(t *testing.T) {
	text := "Hello — résumé 日本語 👍🏽\n\tsecond line"
	if got := Clean(text); got != text {
		t.Fatalf("Clean(%q) = %q", text, got)
	}
	allocs := testing.AllocsPerRun(50, func() {
		_ = Clean(text)
	})
	if allocs != 0 {
		t.Fatalf("Clean(UTF-8) allocated %.1f times, want 0", allocs)
	}
}

func BenchmarkDraftFingerprint5MiB(b *testing.B) {
	d := Draft{
		To:      "alice@example.test",
		Subject: "Report",
		Body:    "Please see attached.",
		Attachments: []Attachment{{
			Name:        "report.pdf",
			ContentType: "application/pdf",
			Data:        bytes.Repeat([]byte("x"), 5<<20),
		}},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		_ = DraftFingerprint(d)
	}
}

func BenchmarkCleanUTF8(b *testing.B) {
	s := "Re: Q4 roadmap — résumé & café notes for 東京 team 👍"
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		_ = Clean(s)
	}
}

func BenchmarkParseStreaming(b *testing.B) {
	raw := []byte("From: a@example.test\r\nTo: b@example.test\r\nSubject: Hi\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" +
		string(bytes.Repeat([]byte("Hello world — café.\r\n"), 200)))
	msg := Message{UID: 1, Validity: 1}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, err := Parse(bytes.NewReader(raw), msg); err != nil {
			b.Fatal(err)
		}
	}
}

func TestCachedReadEachDeliversCachedBeforeNetwork(t *testing.T) {
	hit := Message{UID: 1, Validity: 1}
	miss := Message{UID: 2, Validity: 1}
	hitDelivered := make(chan struct{}, 1)
	releaseNet := make(chan struct{})
	svc := &blockingReadService{
		onRead: func(msg Message) (Letter, error) {
			if msg.UID == miss.UID {
				<-releaseNet
			}
			return Letter{Message: msg, Body: "body", HTMLKnown: true}, nil
		},
	}
	cache := NewCache(svc)
	if _, err := cache.Read(context.Background(), "INBOX", hit); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		cache.ReadEach(context.Background(), "INBOX", []Message{miss, hit}, func(n int, r ReadResult) {
			if n == 1 && r.Err == nil {
				hitDelivered <- struct{}{}
			}
		})
		close(done)
	}()
	<-hitDelivered
	close(releaseNet)
	<-done
}

type blockingReadService struct {
	Offline
	onRead func(Message) (Letter, error)
}

func (s *blockingReadService) Read(_ context.Context, _ string, msg Message) (Letter, error) {
	return s.onRead(msg)
}
