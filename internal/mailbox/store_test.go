package mailbox

import (
	"context"
	"os"
	"path/filepath"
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
