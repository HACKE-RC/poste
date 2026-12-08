package mailbox

import (
	"context"
	"testing"
)

func TestSplitPagesKeepsEveryCursor(t *testing.T) {
	for _, count := range []int{0, 1, 20, 21, 59, 60} {
		batch := Page{Total: 100, Validity: 7, NextBefore: 41}
		for i := 0; i < count; i++ {
			batch.Messages = append(batch.Messages, Message{UID: uint32(100 - i), Validity: 7})
		}
		pages := SplitPages(batch)
		seen := 0
		for i, p := range pages {
			seen += len(p.Messages)
			if len(p.Messages) > 20 || p.Total != 100 || p.Validity != 7 {
				t.Fatal("invalid split page")
			}
			if i+1 < len(pages) && p.NextBefore != p.Messages[len(p.Messages)-1].UID {
				t.Fatal("invalid intermediate cursor")
			}
		}
		if seen != count || pages[len(pages)-1].NextBefore != 41 {
			t.Fatal("lost messages or final cursor")
		}
	}
}

func TestPersistentBatchStoresThreeSeparatePages(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store, _ := OpenStore("test@example.com")
	d := NewDemo()
	for uid := uint32(10); uid <= 75; uid++ {
		d.letters[uid] = Letter{Message: Message{UID: uid, Validity: 1}}
		d.folders[uid] = "INBOX"
	}
	service := WithStore(d, store)
	batch, err := service.ListPage(context.Background(), "INBOX", "", 0, 0, 60)
	if err != nil || len(batch.Messages) != 60 {
		t.Fatal("batch fetch failed")
	}
	var before uint32
	seen := map[uint32]bool{}
	for i := 0; i < 3; i++ {
		p, _, err := store.Page("INBOX", "", before)
		if err != nil || len(p.Messages) != 20 {
			t.Fatal("missing cached page")
		}
		for _, msg := range p.Messages {
			if seen[msg.UID] {
				t.Fatal("cached pages overlap")
			}
			seen[msg.UID] = true
		}
		before = p.NextBefore
	}
	if before != batch.NextBefore {
		t.Fatal("lost batch boundary")
	}
}

type opaqueCursorStub struct {
	Service
	page Page
}

func (*opaqueCursorStub) opaqueCursors() bool { return true }
func (s *opaqueCursorStub) ListPage(context.Context, string, string, uint32, uint32, int) (Page, error) {
	return s.page, nil
}

func TestPersistentPreservesOpaqueCursors(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store, err := OpenStore("microsoft:test@outlook.com")
	if err != nil {
		t.Fatal(err)
	}
	batch := Page{Total: 50, Validity: 9, NextBefore: 777}
	for i := 0; i < 25; i++ {
		batch.Messages = append(batch.Messages, Message{UID: uint32(100 + i), Validity: 9})
	}
	stub := &opaqueCursorStub{Service: NewDemo(), page: batch}
	// Wrap in NewCache to also verify Unwrap() detection.
	service := WithStore(NewCache(stub), store)
	got, err := service.ListPage(context.Background(), "INBOX", "", 0, 0, 25)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Messages) != 25 || got.NextBefore != 777 {
		t.Fatalf("unexpected live page: len=%d next=%d", len(got.Messages), got.NextBefore)
	}
	cached, _, err := store.Page("INBOX", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(cached.Messages) != 25 || cached.NextBefore != 777 {
		t.Fatalf("cached page was split or cursor corrupted: len=%d next=%d", len(cached.Messages), cached.NextBefore)
	}
	if _, _, err := store.Page("INBOX", "", batch.Messages[PageSize-1].UID); err == nil {
		t.Fatal("synthesized a UID-keyed page for an opaque-cursor provider")
	}
	if !hasOpaqueCursors(&Microsoft{}) {
		t.Fatal("Microsoft must be recognized as an opaque-cursor provider")
	}
}
