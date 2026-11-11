package mailbox

import (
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
	l, e := service.Read("INBOX", m)
	if e != nil || l.Body != "offline" {
		t.Fatal("offline cache not usable")
	}
	m.UID++
	if _, e = service.Read("INBOX", m); e != ErrOffline {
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
		p, e := d.ListPage("INBOX", "", before, 1, 20)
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
