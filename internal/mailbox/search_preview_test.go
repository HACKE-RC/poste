package mailbox

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestPersistentPreviewIsLocalBoundedAndPreservesDraftIdentity(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store := searchTestStore(t, "preview@example.test")
	for uid := uint32(1); uid <= 3; uid++ {
		msg := Message{UID: uid, Validity: 77, GmailID: "native-draft-" + string(rune('a'+uid)), IsDraft: true, Subject: "Draft", Date: time.Unix(int64(uid), 0)}
		store.SaveLetter("Drafts", Letter{Message: msg, Body: "cobalt draft", HTMLKnown: true})
	}
	// A nil provider panics on any network/folders/list/read access, proving
	// this capability does not rely on a provider failure or an offline stub.
	service := WithStore(nil, store).(*Persistent)
	preview, ok := As[SearchPreviewer](service)
	if !ok {
		t.Fatal("persistent capability unavailable")
	}
	page, err := preview.SearchPreview(context.Background(), "Drafts", "cobalt", 1)
	if err != nil || page.Total != 3 || len(page.Messages) != 1 || page.NextBefore != 0 || page.Validity != 0 {
		t.Fatalf("preview invented pagination or ignored its limit: %#v %v", page, err)
	}
	msg := page.Messages[0]
	if msg.UID != 3 || msg.Validity != 77 || !msg.IsDraft || msg.GmailID == "" || msg.Source != nil {
		t.Fatal("preview changed native draft identity")
	}
	if letter, err := store.Letter("Drafts", msg); err != nil || letter.Body != "cobalt draft" {
		t.Fatal("preview row cannot select its native cached draft")
	}
	if !strings.Contains(page.Notice, "Incomplete local preview") || !strings.Contains(page.Notice, LocalCacheNotice) {
		t.Fatal("preview did not disclose its local incomplete scope")
	}
	if _, err := preview.SearchPreview(context.Background(), "Drafts", "has:attachment", 1); err == nil {
		t.Fatal("provider-only syntax was silently reinterpreted")
	}
	if _, err := preview.SearchPreview(context.Background(), "Drafts", "cobalt", 0); err == nil {
		t.Fatal("invalid preview limit accepted")
	}
}

func TestPreviewProjectsChangedJournalOnWarmIndex(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store := searchTestStore(t, "journal-preview@example.test")
	msg := Message{UID: 4, Validity: 2, Unread: true, Subject: "cobalt"}
	store.SavePage("INBOX", "", 0, Page{Messages: []Message{msg}, Validity: 2})
	service := WithStore(nil, store).(*Persistent)
	changes := []Mutation{{Kind: MutationFlag, Folder: "INBOX", Message: msg, Flag: FlagSeen, Value: true}}
	service.SetPendingChanges(func(time.Time) ([]Mutation, error) { return changes, nil })
	page, err := service.SearchPreview(context.Background(), "INBOX", "is:read cobalt", 20)
	if err != nil || page.Total != 1 || page.Messages[0].Unread {
		t.Fatal("queued read state was not searchable")
	}
	reads := store.search.contentReads
	changes = nil
	page, err = service.SearchPreview(context.Background(), "INBOX", "is:unread cobalt", 20)
	if err != nil || page.Total != 1 || !page.Messages[0].Unread {
		t.Fatal("cancelled intent did not reveal unmodified cached state")
	}
	changes = []Mutation{{Kind: MutationMove, Folder: "INBOX", Message: msg, Destination: "Archive"}}
	page, err = service.SearchPreview(context.Background(), "INBOX", "cobalt", 20)
	if err != nil || page.Total != 0 {
		t.Fatal("queued move left the source row visible")
	}
	if store.search.contentReads != reads {
		t.Fatal("journal changes forced a cache body rescan")
	}
	cached, _, err := store.Page("INBOX", "", 0)
	if err != nil || !cached.Messages[0].Unread {
		t.Fatal("preview persisted journal projection into provider snapshot")
	}
}

func TestPreviewCancellationBeforeAndDuringWork(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store := searchTestStore(t, "cancel-preview@example.test")
	store.SaveLetter("INBOX", Letter{Message: Message{UID: 1, Validity: 1}, Body: "needle"})
	service := WithStore(nil, store).(*Persistent)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := service.SearchPreview(ctx, "INBOX", "needle", 20); !errors.Is(err, context.Canceled) || store.search != nil {
		t.Fatal("cancelled preview started content work")
	}
	cachedSearch(t, store, "INBOX", "needle")
	reads := store.search.contentReads
	store.searchGate <- struct{}{}
	written := make(chan struct{})
	go func() {
		store.SaveLetter("INBOX", Letter{Message: Message{UID: 2, Validity: 1}, Body: "other"})
		close(written)
	}()
	select {
	case <-written:
	case <-time.After(time.Second):
		<-store.searchGate
		t.Fatal("speculative index gate blocked provider cache persistence")
	}
	ctx, cancel = context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := service.SearchPreview(ctx, "INBOX", "needle", 20)
		done <- err
	}()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Error("blocked preview did not report cancellation")
		}
	case <-time.After(time.Second):
		t.Error("cancelled preview waited for another index reader")
	}
	<-store.searchGate
	if store.search.contentReads != reads {
		t.Fatal("cancelled gate waiter read content")
	}
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	service.SetPendingChanges(func(time.Time) ([]Mutation, error) {
		cancel()
		return nil, nil
	})
	if _, err := service.SearchPreview(ctx, "INBOX", "needle", 20); !errors.Is(err, context.Canceled) {
		t.Fatal("preview published a result cancelled during journal projection")
	}
}

func TestUnifiedPreviewUsesCachedMappingsAndDisconnectedJournals(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	first := searchTestStore(t, "first-preview@example.test")
	second := searchTestStore(t, "second-preview@example.test")
	unmapped := searchTestStore(t, "unmapped-preview@example.test")
	first.SaveFolders([]Folder{{Path: "NativeInboxA", Role: FolderInbox}, {Path: "NativeAllA", Role: FolderAll}})
	second.SaveFolders([]Folder{{Path: "NativeInboxB", Role: FolderInbox}})
	unmapped.SaveFolders([]Folder{{Path: "INBOX", Role: FolderRegular}})
	msg := Message{UID: 12, Validity: 6, Unread: true, Subject: "cobalt", IsDraft: true}
	first.SaveLetter("NativeInboxA", Letter{Message: msg, Body: "first cache"})
	first.SaveLetter("NativeAllA", Letter{Message: msg, Body: "all mail only"})
	second.SaveLetter("NativeInboxB", Letter{Message: msg, Body: "second cache"})
	unmapped.SaveLetter("INBOX", Letter{Message: msg, Body: "must not guess"})
	opened := 0
	open := func() (Service, error) {
		opened++
		t.Error("preview attempted provider sign-in")
		return nil, ErrOffline
	}
	sourceA := &UnifiedSource{Key: "a", Store: first, Open: open, PendingChanges: func(time.Time) ([]Mutation, error) {
		return []Mutation{{Kind: MutationFlag, Folder: "NativeInboxA", Message: msg, Flag: FlagSeen, Value: true}}, nil
	}}
	sourceB := &UnifiedSource{Key: "b", Store: second, Open: open}
	unified := NewUnified([]*UnifiedSource{sourceA, sourceB, {Key: "unmapped", Store: unmapped, Open: open}})
	// Simulate a live provider connection holding its lock. Local preview must
	// still use the explicitly installed journal without waiting on that work.
	sourceA.mu.Lock()
	page, err := unified.SearchPreview(context.Background(), "inbox", "is:read cobalt", 20)
	sourceA.mu.Unlock()
	if err != nil || page.Total != 1 || len(page.Messages) != 1 || opened != 0 {
		t.Fatalf("disconnected preview failed: total=%d err=%v opened=%d", page.Total, err, opened)
	}
	row := page.Messages[0]
	if row.Source == nil || row.Source.Account != "a" || row.Source.Folder != "NativeInboxA" || row.Source.Message.UID != msg.UID || row.Source.Message.Validity != msg.Validity || row.Source.Message.Unread || !row.IsDraft {
		t.Fatal("merged preview lost projected native identity")
	}
	if letter, err := unified.CachedLetter(row); err != nil || letter.Body != "first cache" {
		t.Fatal("merged preview selected the wrong account's body")
	}
	page, err = unified.SearchPreview(context.Background(), "inbox", "cobalt", 1)
	if err != nil || page.Total != 2 || len(page.Messages) != 1 || page.NextBefore != 0 || page.Validity != 0 {
		t.Fatal("merged preview count, limit, or pagination was not local")
	}
	page, err = unified.SearchPreview(context.Background(), "all", `"all mail only"`, 20)
	if err != nil || page.Total != 1 || page.Messages[0].Source.Folder != "NativeAllA" {
		t.Fatal("all-mail preview guessed a missing account folder mapping")
	}
	if _, err := unified.SearchPreview(context.Background(), "inbox", "in:anywhere", 20); err == nil {
		t.Fatal("unified preview accepted unknown local syntax")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := unified.SearchPreview(ctx, "inbox", "cobalt", 20); !errors.Is(err, context.Canceled) {
		t.Fatal("unified preview ignored cancellation")
	}
}
