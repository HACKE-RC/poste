package mailbox

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestOfflineSearchFindsNewQueryInCachedBody(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store, err := OpenStore("offline@example.test")
	if err != nil {
		t.Fatal(err)
	}
	message := Message{UID: 7, Validity: 4, GmailID: "700", Subject: "Quarterly notes", From: "Ada", Address: "ada@example.test", To: "reader@example.test", Unread: true, Starred: true, Date: time.Date(2026, 9, 12, 10, 0, 0, 0, time.UTC)}
	store.SavePage("INBOX", "", 0, Page{Messages: []Message{message}, Validity: 4, Total: 50})
	store.SaveLetter("INBOX", Letter{Message: message, Body: "The cobalt launch has approval.", HTMLKnown: true})
	service := WithStore(Offline{}, store)
	page, err := service.List("INBOX", `"cobalt launch" from:ada to:reader subject:notes is:unread is:starred after:2026-09-01 before:2026-10-01`, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Messages) != 1 || page.Messages[0].GmailID != "700" || page.Total != 1 {
		t.Fatalf("local body search returned %#v", page)
	}
	if !strings.Contains(page.Notice, "Local cached mail only") {
		t.Fatalf("search scope not disclosed: %q", page.Notice)
	}
	page, err = service.List("INBOX", "is:read cobalt", 20)
	if err != nil || len(page.Messages) != 0 {
		t.Fatalf("unread predicate ignored: %#v %v", page, err)
	}
}

func TestOfflineSearchRejectsUnsupportedOperators(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store, _ := OpenStore("offline@example.test")
	for _, query := range []string{"has:attachment", "in:anywhere", "newer_than:7d", "is:important", "date:tomorrow", "one OR two", `subject:"unfinished`} {
		if _, err := store.SearchCached("INBOX", query, 0, 0, 20); err == nil {
			t.Errorf("unsupported query accepted: %q", query)
		}
	}
}

func TestOfflineSearchDoesNotCrossFolderOrAccount(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	first, _ := OpenStore("first@example.test")
	second, _ := OpenStore("second@example.test")
	message := Message{UID: 7, Validity: 1, GmailID: "123"}
	first.SaveLetter("Secret", Letter{Message: message, Body: "only-first"})
	second.SaveLetter("INBOX", Letter{Message: message, Body: "only-second"})
	page, err := first.SearchCached("INBOX", "only", 0, 0, 20)
	if err != nil || len(page.Messages) != 0 {
		t.Fatalf("cache scope leaked: %#v %v", page, err)
	}
	page, err = first.SearchCached("Secret", "only-first", 0, 0, 20)
	if err != nil || len(page.Messages) != 1 {
		t.Fatalf("standalone cached body lost: %#v %v", page, err)
	}
}

func TestOfflineFallbackKeepsPendingIntentWithoutMutatingSnapshot(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store, _ := OpenStore("offline@example.test")
	message := Message{UID: 4, Validity: 2, GmailID: "44", Unread: true}
	store.SavePage("INBOX", "", 0, Page{Messages: []Message{message}, Total: 1, Validity: 2})
	store.SaveLetter("INBOX", Letter{Message: message, Body: "buried phrase"})
	service := WithStore(Offline{}, store).(*Persistent)
	service.SetPendingChanges(func(time.Time) ([]Mutation, error) {
		return []Mutation{{Kind: MutationFlag, Folder: "INBOX", Message: message, Flag: FlagSeen, Value: true}}, nil
	})
	page, err := service.List("INBOX", "is:read buried", 20)
	if err != nil || len(page.Messages) != 1 || page.Messages[0].Unread {
		t.Fatalf("pending flag not searchable: %#v %v", page, err)
	}
	page, _, err = store.Page("INBOX", "", 0)
	if err != nil || !page.Messages[0].Unread {
		t.Fatal("projection overwrote provider snapshot")
	}
	service.SetPendingChanges(nil)
	page, err = service.List("INBOX", "is:unread buried", 20)
	if err != nil || len(page.Messages) != 1 {
		t.Fatal("cancel did not reveal original snapshot")
	}
}

func TestOfflineSearchRejectsChangedPagination(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store, _ := OpenStore("offline@example.test")
	for uid := uint32(1); uid <= 3; uid++ {
		store.SaveLetter("INBOX", Letter{Message: Message{UID: uid, Validity: 1}, Body: "term"})
	}
	page, err := store.SearchCached("INBOX", "term", 0, 0, 1)
	if err != nil || page.NextBefore == 0 {
		t.Fatalf("missing local continuation: %#v %v", page, err)
	}
	store.SaveLetter("INBOX", Letter{Message: Message{UID: 4, Validity: 1}, Body: "term"})
	if _, err := store.SearchCached("INBOX", "term", page.NextBefore, page.Validity, 1); err != ErrMailboxChanged {
		t.Fatalf("changed local result reused stale offset: %v", err)
	}
}

func TestProjectionFloorRejectsFetchStartedBeforeHistoryPrune(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store, _ := OpenStore("offline@example.test")
	started := time.Now().Add(-time.Minute)
	if err := store.AdvanceProjectionFloor(time.Now()); err != nil {
		t.Fatal(err)
	}
	service := WithStore(Offline{}, store).(*Persistent)
	page := Page{Messages: []Message{{UID: 1, Validity: 1, Unread: true}}, Total: 1, Validity: 1}
	if _, err := service.pageResult(context.Background(), "INBOX", "", 0, 0, 20, page, nil, started); err != ErrMailboxChanged {
		t.Fatalf("in-flight stale page escaped journal fence: %v", err)
	}
	if _, _, err := store.Page("INBOX", "", 0); err == nil {
		t.Fatal("stale in-flight page became a valid disk baseline")
	}
	if _, err := service.pageResult(context.Background(), "INBOX", "", 0, 0, 20, page, nil, time.Now()); err != nil {
		t.Fatalf("fresh page rejected after cache rebuild: %v", err)
	}
}
