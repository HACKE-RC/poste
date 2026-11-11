package mailbox

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestUnreadCountsPersistAccountIsolationAndInvalidation(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	first, err := OpenStore("a@example.com")
	if err != nil {
		t.Fatal(err)
	}
	second, err := OpenStore("microsoft:a@example.com")
	if err != nil {
		t.Fatal(err)
	}
	wrapped := NewCache(WithStore(NewDemo(), first))
	counts, err := unreadCounts(wrapped)
	if err != nil || counts["INBOX"] != 3 {
		t.Fatalf("live counts: %v %v", counts, err)
	}
	if _, _, err := second.UnreadCounts(); err == nil {
		t.Fatal("counts crossed provider account boundary")
	}
	reopened, err := OpenStore("A@example.com")
	if err != nil {
		t.Fatal(err)
	}
	cached := NewCache(WithStore(Offline{}, reopened))
	counts, err = unreadCounts(cached)
	if !errors.Is(err, ErrOffline) || counts["INBOX"] != 3 {
		t.Fatalf("offline cache must be marked stale: %v %v", counts, err)
	}
	info, err := os.Stat(filepath.Join(reopened.dir, "unread.json"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("private counts: %v %v", info, err)
	}
	reopened.SaveUnreadCounts(map[string]uint32{"INBOX": 0})
	counts, _, err = reopened.UnreadCounts()
	zero, known := counts["INBOX"]
	if err != nil || !known || zero != 0 {
		t.Fatalf("zero became unknown: %v %v", counts, err)
	}
	reopened.InvalidateUnreadCounts()
	counts, err = unreadCounts(cached)
	if err == nil || counts != nil {
		t.Fatalf("invalidated count survived: %v %v", counts, err)
	}
}

func TestUnreadCountsSuppressRemoteTotalsWhileActionsQueued(t *testing.T) {
	store := &Store{dir: t.TempDir()}
	store.SaveUnreadCounts(map[string]uint32{"INBOX": 3})
	persistent := WithStore(NewDemo(), store).(*Persistent)
	persistent.SetPendingChanges(func(time.Time) ([]Mutation, error) {
		return []Mutation{{Kind: MutationFlag, Folder: "INBOX", Flag: FlagSeen, Value: true}}, nil
	})
	counts, err := persistent.UnreadCounts()
	if !errors.Is(err, ErrUnreadPending) || counts != nil {
		t.Fatalf("queued edits presented unchanged remote counts: %v %v", counts, err)
	}
	if _, _, err = store.UnreadCounts(); err == nil {
		t.Fatal("queued change retained an apparently valid disk count")
	}
}

type unreadMutationDuringRefresh struct {
	*Demo
	queued *bool
}

func (s unreadMutationDuringRefresh) UnreadCounts() (map[string]uint32, error) {
	*s.queued = true
	return s.Demo.UnreadCounts()
}

func TestUnreadRefreshCannotOverwriteConcurrentMutation(t *testing.T) {
	store := &Store{dir: t.TempDir()}
	queued := false
	persistent := WithStore(unreadMutationDuringRefresh{NewDemo(), &queued}, store).(*Persistent)
	persistent.SetPendingChanges(func(time.Time) ([]Mutation, error) {
		if !queued {
			return nil, nil
		}
		return []Mutation{{Kind: MutationMove, Folder: "INBOX", Destination: "Trash"}}, nil
	})
	counts, err := persistent.UnreadCounts()
	if !errors.Is(err, ErrUnreadPending) || counts != nil {
		t.Fatalf("refresh ignored concurrent mutation: %v %v", counts, err)
	}
	if _, _, err := store.UnreadCounts(); err == nil {
		t.Fatal("refresh replaced mutation invalidation with stale totals")
	}
}

func TestDemoUnreadCountsFollowFlagsAndMoves(t *testing.T) {
	demo := NewDemo()
	counts, err := demo.UnreadCounts()
	if err != nil || counts["INBOX"] != 3 || counts["Starred"] != 2 {
		t.Fatalf("initial: %v %v", counts, err)
	}
	message := Message{UID: 9, Validity: 1}
	if err = demo.Flag("INBOX", message, FlagSeen, true); err != nil {
		t.Fatal(err)
	}
	counts, err = demo.UnreadCounts()
	if err != nil || counts["INBOX"] != 2 || counts["Starred"] != 1 || counts["All"] != 2 {
		t.Fatalf("read: %v %v", counts, err)
	}
	if err = demo.Move("INBOX", Message{UID: 7, Validity: 1}, "Trash"); err != nil {
		t.Fatal(err)
	}
	counts, err = demo.UnreadCounts()
	if err != nil || counts["INBOX"] != 1 || counts["Starred"] != 0 || counts["All"] != 1 || counts["Trash"] != 1 {
		t.Fatalf("move: %v %v", counts, err)
	}
}

func TestUnifiedUnreadCountsOnlyInboxAndUnknownSource(t *testing.T) {
	unified := NewUnified([]*UnifiedSource{{Key: "one", Service: NewDemo()}, {Key: "two", Service: NewDemo()}})
	counts, err := unified.UnreadCounts()
	if err != nil || counts["inbox"] != 6 {
		t.Fatalf("overlapping labels affected unified count: %v %v", counts, err)
	}
	if _, known := counts["all"]; known {
		t.Fatal("unified badge invented an all-folders total")
	}
	unified.sources[1].Service = Offline{}
	counts, err = unified.UnreadCounts()
	if err == nil || counts != nil {
		t.Fatalf("partial unified count reported as complete: %v %v", counts, err)
	}
}
