package mailbox

import (
	"context"
	"errors"
	"testing"
	"time"
)

// The wrappers forward no optional capability by hand, so every caller relies
// on As reaching the right layer of NewCache(WithStore(provider, store)).
func TestAsFindsOutermostLayerProvidingCapability(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store, err := OpenStore("capabilities@example.com")
	if err != nil {
		t.Fatal(err)
	}
	demo := NewDemo()
	persistent := WithStore(demo, store).(*Persistent)
	wrapped := NewCache(persistent)

	if got, ok := As[*Demo](wrapped); !ok || got != demo {
		t.Fatal("provider not reachable beneath both wrappers")
	}
	if got, ok := As[Reversible](wrapped); !ok || got != Reversible(demo) {
		t.Fatal("capability no wrapper intercepts must resolve to the provider")
	}
	if got, ok := As[UnreadCounter](wrapped); !ok || got != UnreadCounter(persistent) {
		t.Fatal("unread counts bypassed the layer that caches them")
	}
	if got, ok := As[Threader](wrapped); !ok || got != Threader(persistent) {
		t.Fatal("conversations bypassed the layer that caches them")
	}
	if got, ok := As[BackgroundPager](wrapped); !ok || got != BackgroundPager(persistent) {
		t.Fatal("background pages bypassed the layer that caches them")
	}
	if _, ok := As[interface {
		SetPendingChanges(func(time.Time) ([]Mutation, error))
	}](wrapped); !ok {
		t.Fatal("operation journal cannot attach through the memory cache")
	}
	if _, ok := As[DraftService](wrapped); ok {
		t.Fatal("a wrapper invented a capability its provider lacks")
	}
	if _, ok := As[Reversible](nil); ok {
		t.Fatal("nil service provided a capability")
	}
}

func TestMissingCapabilityKeepsItsFallbackBeneathWrappers(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store, err := OpenStore("capabilities@example.com")
	if err != nil {
		t.Fatal(err)
	}
	bare := struct{ Service }{Offline{}}
	wrapped := NewCache(WithStore(bare, store))

	if _, err := Apply(wrapped, Mutation{Kind: MutationFlag}); !errors.Is(err, ErrOffline) {
		t.Fatalf("Apply did not fall back to Flag: %v", err)
	}
	if err := Undo(wrapped, Receipt{Undoable: true}); !errors.Is(err, ErrUndoUnavailable) {
		t.Fatalf("Undo: %v", err)
	}
	if _, err := ListPageBackground(context.Background(), NewCache(bare), "INBOX", "", 0, 0, PageSize); !errors.Is(err, ErrOffline) {
		t.Fatalf("ListPageBackground did not fall back to ListPage: %v", err)
	}
	threads, _ := As[Threader](wrapped)
	if _, err := threads.Thread("INBOX", "1", 0, 0); !errors.Is(err, ErrThreadUnavailable) {
		t.Fatalf("Thread: %v", err)
	}
	if _, err := unreadCounts(NewCache(bare)); !errors.Is(err, ErrUnreadUnsupported) {
		t.Fatalf("unread counts: %v", err)
	}
	if _, err := ReconcileMutation(wrapped, Mutation{Kind: MutationMove}); !errors.Is(err, ErrReconcileUnavailable) {
		t.Fatalf("ReconcileMutation: %v", err)
	}
}
