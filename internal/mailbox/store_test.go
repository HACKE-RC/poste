package mailbox

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStorePersistsPrivatelyAcrossInstances(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	s, _ := OpenStore("you@example.com")
	folders := []Folder{{Name: "Inbox", Path: "INBOX", Role: FolderInbox}}
	msg := Message{UID: 42, Validity: 7, Unread: true}
	p := Page{Messages: []Message{msg}, Total: 45, NextBefore: 42, Validity: 7}
	s.SaveFolders(folders)
	s.SavePage("INBOX", "", 0, p)
	s.SaveLetter("INBOX", Letter{Message: msg, Body: "cached body", Attachments: []Attachment{{Name: "note.txt", Data: []byte("hi")}}})
	s.SaveRemoteImages("INBOX", msg, []RemoteImage{{URL: "https://cdn.example/logo.png", ContentType: "image/png", Data: []byte("png"), Saved: time.Now()}})
	again, _ := OpenStore("you@example.com")
	loaded, _, err := again.Page("INBOX", "", 0)
	if err != nil || loaded.NextBefore != 42 || len(loaded.Messages) != 1 {
		t.Fatalf("cache reload: %#v %v", loaded, err)
	}
	fresh := msg
	fresh.Unread = false
	l, err := again.Letter("INBOX", fresh)
	if err != nil || l.Unread || l.Body != "cached body" || string(l.Attachments[0].Data) != "hi" {
		t.Fatalf("cached body/envelope: %#v %v", l, err)
	}
	remote, err := again.RemoteImages("INBOX", fresh)
	if err != nil || len(remote) != 1 || remote[0].URL != "https://cdn.example/logo.png" || string(remote[0].Data) != "png" {
		t.Fatalf("remote image cache: %#v %v", remote, err)
	}
	entries, _ := os.ReadDir(s.dir)
	for _, e := range entries {
		st, _ := e.Info()
		if st.Mode().Perm() != 0600 {
			t.Fatalf("cache file %s is not private", e.Name())
		}
	}
	st, _ := os.Stat(s.dir)
	if st.Mode().Perm() != 0700 {
		t.Fatal("account cache directory is not private")
	}
	other, _ := OpenStore("other@example.com")
	if _, _, err = other.Page("INBOX", "", 0); err == nil {
		t.Fatal("account caches overlap")
	}
	msg.Validity++
	if _, err = again.Letter("INBOX", msg); err == nil {
		t.Fatal("UID validity not part of body cache key")
	}
	if err = s.Clear(); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(s.dir); !os.IsNotExist(err) {
		t.Fatal("clear cache failed")
	}
}
func TestPersistentReadWorksOffline(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	s, _ := OpenStore("test@example.com")
	m := Message{UID: 1, Validity: 1}
	s.SaveLetter("INBOX", Letter{Message: m, Body: "offline"})
	service := WithStore(Offline{}, s)
	l, e := service.Read(context.Background(), "INBOX", m)
	if e != nil || l.Body != "offline" {
		t.Fatal("offline cache not usable")
	}
	m.UID++
	if _, e = service.Read(context.Background(), "INBOX", m); e != ErrOffline {
		t.Fatal("uncached body should report offline")
	}
}
func TestCorruptCacheFailsOpen(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	s, _ := OpenStore("test@example.com")
	_ = os.MkdirAll(s.dir, 0700)
	_ = os.WriteFile(filepath.Join(s.dir, pageFile("INBOX", "", 0)), []byte("partial json"), 0600)
	if _, _, e := s.Page("INBOX", "", 0); e == nil {
		t.Fatal("corrupt cache accepted")
	}
}
func TestUIDPagesAreDisjointAndBounded(t *testing.T) {
	d := NewDemo()
	d.mu.Lock()
	for uid := uint32(10); uid <= 55; uid++ {
		d.letters[uid] = Letter{Message: Message{UID: uid, Validity: 1}}
		d.folders[uid] = "INBOX"
	}
	d.mu.Unlock()
	var before uint32
	seen := map[uint32]bool{}
	for i := 0; i < 3; i++ {
		p, e := d.ListPage(context.Background(), "INBOX", "", before, 1, 20)
		if e != nil {
			t.Fatal(e)
		}
		if len(p.Messages) > 20 {
			t.Fatal("page exceeds 20")
		}
		for _, m := range p.Messages {
			if seen[m.UID] {
				t.Fatal("message repeated across pages")
			}
			seen[m.UID] = true
		}
		before = p.NextBefore
	}
	if len(seen) != 55 || before != 0 {
		t.Fatalf("paging missed messages: %d", len(seen))
	}
}

func TestUnwritableCacheDoesNotHideProviderMail(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store, _ := OpenStore("you@example.com")
	service := WithStore(NewDemo(), store)
	if _, err := service.Folders(); err != nil || store.Warning() != nil {
		t.Fatalf("first cache write: %v %v", err, store.Warning())
	}
	if err := os.Chmod(store.dir, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(store.dir, 0700) })
	page, err := service.ListPage(context.Background(), "INBOX", "", 0, 0, PageSize)
	if err != nil || len(page.Messages) == 0 {
		t.Fatalf("provider page was lost with the cache write: %#v %v", page, err)
	}
	if store.Warning() == nil {
		t.Fatal("failed cache write was not reported")
	}
	if err := os.Chmod(store.dir, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := service.ListPage(context.Background(), "INBOX", "", 0, 0, PageSize); err != nil || store.Warning() != nil {
		t.Fatalf("cache did not recover: %v %v", err, store.Warning())
	}
	if cached, _, err := store.Page("INBOX", "", 0); err != nil || len(cached.Messages) != len(page.Messages) {
		t.Fatalf("recovered cache holds %#v %v", cached, err)
	}
}

// A process killed mid-write leaves its temporary file behind. Such files must
// not accumulate outside the cache budget, but another process's write that is
// still in flight must survive.
func TestPruneRemovesOnlyAbandonedTemporaryFiles(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store, _ := OpenStore("you@example.com")
	folders := []Folder{{Name: "Inbox", Path: "INBOX", Role: FolderInbox}}
	store.SaveFolders(folders)
	abandoned, inFlight := filepath.Join(store.dir, writeTemp+"crashed"), filepath.Join(store.dir, writeTemp+"other-process")
	for _, path := range []string{abandoned, inFlight} {
		if err := os.WriteFile(path, []byte(`{"Page":{"Messages":[`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-2 * abandonedWriteAge)
	if err := os.Chtimes(abandoned, old, old); err != nil {
		t.Fatal(err)
	}
	// The process that crashed is gone; the next one finds what it left.
	store, _ = OpenStore("you@example.com")
	store.SetBudget(0)
	store.SaveFolders(folders)
	if err := store.Warning(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(abandoned); !os.IsNotExist(err) {
		t.Fatalf("abandoned temporary file survived pruning: %v", err)
	}
	if _, err := os.Stat(inFlight); err != nil {
		t.Fatalf("in-flight write of another process was removed: %v", err)
	}
	if cached, err := store.Folders(); err != nil || len(cached) != 1 {
		t.Fatalf("cache unreadable beside leftovers: %#v %v", cached, err)
	}
}

func cacheUsage(t *testing.T, s *Store) (files int, bytes int64) {
	t.Helper()
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if info, err := entry.Info(); err == nil {
			files++
			bytes += info.Size()
		}
	}
	return files, bytes
}

// The file cap used to be 512, which evicted messages with an eighth of the
// byte budget used: every evicted message costs a provider read to reopen.
func TestCacheKeepsOrdinaryMailUntilItsByteBudget(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store, _ := OpenStore("you@example.com")
	store.SetBudget(0)
	body := strings.Repeat("ordinary message text ", 400) // about 9 KB
	for uid := uint32(1); uid <= 1500; uid++ {
		store.SaveLetter("INBOX", Letter{Message: Message{UID: uid, Validity: 1}, Body: body, HTMLKnown: true})
	}
	if err := store.Warning(); err != nil {
		t.Fatal(err)
	}
	for _, uid := range []uint32{1, 750, 1500} {
		if _, err := store.Letter("INBOX", Message{UID: uid, Validity: 1}); err != nil {
			t.Fatalf("message %d was evicted with %d MiB of the budget unused: %v", uid, (diskBudget>>20)-14, err)
		}
	}
}

func TestCacheStaysWithinItsBudgetAndKeepsTheInbox(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store, _ := OpenStore("you@example.com")
	store.SetBudget(32)
	store.SaveFolders([]Folder{{Name: "Inbox", Path: "INBOX", Role: FolderInbox}})
	store.SavePage("INBOX", "", 0, Page{Messages: []Message{{UID: 1, Validity: 1}}, Total: 1, Validity: 1})
	attachment := bytes.Repeat([]byte{0x5a}, 1<<20) // about 1.4 MB on disk
	for uid := uint32(1); uid <= 60; uid++ {
		store.SaveLetter("INBOX", Letter{Message: Message{UID: uid, Validity: 1}, Body: "see attachment", HTMLKnown: true, Attachments: []Attachment{{Name: "file.bin", Data: attachment}}})
	}
	if err := store.Warning(); err != nil {
		t.Fatal(err)
	}
	// Between measurements the cache may run past its budget by pruneBytes
	// and the write that reached it.
	if _, bytes := cacheUsage(t, store); bytes > 32<<20+pruneBytes+2<<20 {
		t.Fatalf("cache holds %d MiB with a 32 MiB budget", bytes>>20)
	}
	if _, err := store.Letter("INBOX", Message{UID: 1, Validity: 1}); err == nil {
		t.Fatal("oldest message survived a cache three times over its budget")
	}
	if _, err := store.Letter("INBOX", Message{UID: 60, Validity: 1}); err != nil {
		t.Fatalf("newest message was evicted: %v", err)
	}
	if _, err := store.Folders(); err != nil {
		t.Fatalf("folder list was evicted: %v", err)
	}
	if _, _, err := store.Page("INBOX", "", 0); err != nil {
		t.Fatalf("first Inbox page was evicted: %v", err)
	}

	// A smaller budget applies with the next write.
	store.SetBudget(64)
	store.SetBudget(32)
	store.SaveLetter("INBOX", Letter{Message: Message{UID: 61, Validity: 1}, Body: "small", HTMLKnown: true})
	if _, bytes := cacheUsage(t, store); bytes > 32<<20 {
		t.Fatalf("cache holds %d MiB right after its budget was set to 32 MiB", bytes>>20)
	}
}

func TestCacheFileCountIsBounded(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store, _ := OpenStore("you@example.com")
	store.SetBudget(0)
	for uid := uint32(1); uid <= diskFiles+3*pruneWrites; uid++ {
		store.SaveLetter("INBOX", Letter{Message: Message{UID: uid, Validity: 1}, Body: "tiny", HTMLKnown: true})
	}
	if files, _ := cacheUsage(t, store); files > diskFiles+pruneWrites {
		t.Fatalf("cache holds %d files", files)
	}
}

// Unread totals and queued operations are written through stores of their
// own, which nobody told the budget. Such a store must leave alone a cache
// whose owner allowed more than the default.
func TestStoreThatWasNotToldTheBudgetPrunesNothing(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	owner, _ := OpenStore("you@example.com")
	owner.SetBudget(256)
	folders := []Folder{{Name: "Inbox", Path: "INBOX", Role: FolderInbox}}
	owner.SaveFolders(folders)
	// 150 MiB of cached mail, as sparse files: more than the 128 MiB default.
	for n := range 5 {
		path := filepath.Join(owner.dir, fmt.Sprintf("letter-large-%d.json", n))
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(path, 30<<20); err != nil {
			t.Fatal(err)
		}
	}
	visitor, _ := OpenStore("you@example.com")
	visitor.SaveFolders(folders)
	if _, bytes := cacheUsage(t, owner); bytes < 150<<20 {
		t.Fatalf("a store that was not told the budget cut the cache to %d MiB", bytes>>20)
	}
	// The owner still keeps it within what it allowed.
	owner.SetBudget(64)
	owner.SaveFolders(folders)
	if _, bytes := cacheUsage(t, owner); bytes > 64<<20 {
		t.Fatalf("the owner's store left %d MiB in a 64 MiB cache", bytes>>20)
	}
}

func TestCachePruningProtectsOutlookInboxPage(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store, _ := OpenStore("microsoft:person@outlook.com")
	store.SetBudget(32)
	const outlookInboxID = "AAMkAGI2TG93AAA="
	store.SaveFolders([]Folder{
		{Name: "Inbox", Path: outlookInboxID, Role: FolderInbox},
		{Name: "Sent", Path: "AAMkAGI2SENTAAA=", Role: FolderSent},
	})
	store.SavePage(outlookInboxID, "", 0, Page{Messages: []Message{{UID: 1, Validity: 1}}, Total: 1, Validity: 1})
	attachment := bytes.Repeat([]byte{0x5a}, 1<<20)
	for uid := uint32(1); uid <= 60; uid++ {
		store.SaveLetter(outlookInboxID, Letter{Message: Message{UID: uid, Validity: 1}, Body: "body", HTMLKnown: true, Attachments: []Attachment{{Name: "file.bin", Data: attachment}}})
	}
	if err := store.Warning(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Letter(outlookInboxID, Message{UID: 1, Validity: 1}); err == nil {
		t.Fatal("oldest message survived pruning")
	}
	if _, _, err := store.Page(outlookInboxID, "", 0); err != nil {
		t.Fatalf("Outlook first Inbox page was evicted: %v", err)
	}
}

func TestSetBudgetResetsToDefault(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store, err := OpenStore("reset@example.com")
	if err != nil {
		t.Fatal(err)
	}
	folders := []Folder{{Name: "Inbox", Path: "INBOX", Role: FolderInbox}}
	store.SetBudget(256)
	store.SaveFolders(folders)
	// 150 MiB of sparse files: fits in 256 MiB, exceeds the 128 MiB default.
	for n := range 5 {
		path := filepath.Join(store.dir, fmt.Sprintf("letter-reset-%d.json", n))
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(path, 30<<20); err != nil {
			t.Fatal(err)
		}
	}
	store.SaveFolders(folders)
	if _, bytes := cacheUsage(t, store); bytes < 150<<20 {
		t.Fatalf("expected 150 MiB under 256 MiB budget, got %d MiB", bytes>>20)
	}
	// Resetting to default (0) must lower the budget back to 128 MiB and prune on next write.
	store.SetBudget(0)
	store.SaveFolders(folders)
	if _, bytes := cacheUsage(t, store); bytes > diskBudget {
		t.Fatalf("cache holds %d MiB after SetBudget(0) reset to default %d MiB", bytes>>20, diskBudget>>20)
	}
}
