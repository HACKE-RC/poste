package mailbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func searchTestStore(t *testing.T, account string) *Store {
	t.Helper()
	store, err := OpenStore(account)
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func cachedSearch(t *testing.T, store *Store, folder, query string) Page {
	t.Helper()
	page, err := store.SearchCached(folder, query, 0, 0, 20)
	if err != nil {
		t.Fatal(err)
	}
	return page
}

func TestSearchIndexWarmQueriesReadNoCacheContent(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store := searchTestStore(t, "warm@example.test")
	for uid := uint32(1); uid <= 8; uid++ {
		msg := Message{UID: uid, Validity: 7, Subject: "Quarterly REPORT", From: "Ada", Unread: true}
		store.SaveLetter("INBOX", Letter{Message: msg, Body: "A COBALT launch", HTML: "html-only-secret", Attachments: []Attachment{{Name: "file", Data: []byte("attachment-only-secret")}}})
	}
	if page := cachedSearch(t, store, "INBOX", "cobalt"); page.Total != 8 {
		t.Fatalf("cold projection missed body matches: %d", page.Total)
	}
	reads, reconciliations := store.search.contentReads, store.search.reconciliations
	for _, query := range []string{"cobalt", "subject:report", "from:ada is:unread", "missing", "html-only-secret", "attachment-only-secret"} {
		page := cachedSearch(t, store, "INBOX", query)
		if strings.Contains(query, "secret") && page.Total != 0 {
			t.Fatal("indexed non-searchable payload")
		}
	}
	if store.search.contentReads != reads || store.search.reconciliations != reconciliations {
		t.Fatalf("warm queries reread content or rescanned metadata: reads %d -> %d, scans %d -> %d", reads, store.search.contentReads, reconciliations, store.search.reconciliations)
	}
}

func TestSearchIndexReconcilesOtherStoreChangesAndEviction(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	writer := searchTestStore(t, "shared@example.test")
	reader := searchTestStore(t, "shared@example.test")
	msg := Message{UID: 3, Validity: 8, GmailID: "draft-native", IsDraft: true, Subject: "old title"}
	writer.SavePage("Drafts", "", 0, Page{Messages: []Message{msg}, Validity: 8})
	writer.SaveLetter("Drafts", Letter{Message: msg, Body: "old body"})
	other := Message{UID: 4, Validity: 8, Subject: "unchanged"}
	writer.SaveLetter("Drafts", Letter{Message: other, Body: "other body"})
	cachedSearch(t, reader, "Drafts", "body")
	reads := reader.search.contentReads
	writer.SaveLetter("Drafts", Letter{Message: msg, Body: "replacement cobalt"})
	page := cachedSearch(t, reader, "Drafts", "cobalt")
	if page.Total != 1 || page.Messages[0].UID != msg.UID || page.Messages[0].GmailID != msg.GmailID || !page.Messages[0].IsDraft {
		t.Fatal("changed body lost native draft identity")
	}
	if reader.search.contentReads != reads+1 {
		t.Fatalf("one replacement reread unrelated cache files: %d", reader.search.contentReads-reads)
	}
	if page := cachedSearch(t, reader, "Drafts", `"old body"`); page.Total != 0 {
		t.Fatal("replaced body remained searchable")
	}
	msg.Subject = "new title"
	writer.SavePage("Drafts", "", 0, Page{Messages: []Message{msg}, Validity: 8})
	if page := cachedSearch(t, reader, "Drafts", "subject:new cobalt"); page.Total != 1 {
		t.Fatal("newest envelope did not retain cached body")
	}
	writer.mu.Lock()
	writer.budget = 1
	err := writer.pruneLocked()
	writer.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if page := cachedSearch(t, reader, "Drafts", "cobalt"); page.Total != 0 {
		t.Fatal("pruned body remained indexed")
	}
	writer.SaveLetter("Drafts", Letter{Message: msg, Body: "after prune"})
	cachedSearch(t, reader, "Drafts", "after")
	if err := writer.Clear(); err != nil {
		t.Fatal(err)
	}
	if page := cachedSearch(t, reader, "Drafts", "after"); page.Total != 0 || reader.search.bytes != 0 {
		t.Fatal("Clear left searchable content in another Store")
	}
	writer.SaveLetter("Drafts", Letter{Message: msg, Body: "recreated directory"})
	if page := cachedSearch(t, reader, "Drafts", "recreated"); page.Total != 1 {
		t.Fatal("replacement cache directory did not rebuild")
	}
}

func TestSearchIndexDropsCorruptReplacementsAndUnknownFiles(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	writer := searchTestStore(t, "corrupt@example.test")
	reader := searchTestStore(t, "corrupt@example.test")
	msg := Message{UID: 1, Validity: 1}
	writer.SaveLetter("INBOX", Letter{Message: msg, Body: "needle"})
	cachedSearch(t, reader, "INBOX", "needle")
	writer.write(letterFile("INBOX", msg), "not a letter")
	writer.write("page-corrupt.json", []string{"not", "a", "page"})
	writer.write("credentials.json", map[string]string{"password": "needle"})
	if page := cachedSearch(t, reader, "INBOX", "needle"); page.Total != 0 {
		t.Fatal("corrupt or unrelated files supplied search results")
	}
	reads := reader.search.contentReads
	cachedSearch(t, reader, "INBOX", "needle")
	if reader.search.contentReads != reads {
		t.Fatal("unchanged corrupt files were repeatedly decoded")
	}
	writer.SaveLetter("INBOX", Letter{Message: msg, Body: "repaired needle"})
	if page := cachedSearch(t, reader, "INBOX", "needle"); page.Total != 1 {
		t.Fatal("repaired file was not reindexed")
	}
}

func TestSearchIndexProjectionFloorAndUIDValidity(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store := searchTestStore(t, "fence@example.test")
	msg := Message{UID: 9, Validity: 4, Subject: "needle", Unread: true}
	store.SavePage("INBOX", "", 0, Page{Messages: []Message{msg}, Validity: 4})
	store.SaveLetter("INBOX", Letter{Message: msg, Body: "buried cobalt"})
	cachedSearch(t, store, "INBOX", "cobalt")
	if err := store.AdvanceProjectionFloor(time.Now()); err != nil {
		t.Fatal(err)
	}
	if page := cachedSearch(t, store, "INBOX", "cobalt"); page.Total != 0 {
		t.Fatal("warm index revived a pre-fence envelope")
	}
	msg.Unread = false
	store.SavePage("INBOX", "", 0, Page{Messages: []Message{msg}, Validity: 4})
	if page := cachedSearch(t, store, "INBOX", "is:read cobalt"); page.Total != 1 {
		t.Fatal("fresh envelope could not reuse pre-fence body")
	}
	msg.Validity = 5
	store.SavePage("INBOX", "", 0, Page{Messages: []Message{msg}, Validity: 5})
	if page := cachedSearch(t, store, "INBOX", "cobalt"); page.Total != 0 {
		t.Fatal("old UIDVALIDITY body attached to replacement message")
	}
	page := cachedSearch(t, store, "INBOX", "needle")
	if len(page.Messages) != 1 || page.Messages[0].Validity != 5 {
		t.Fatal("replacement UIDVALIDITY lost")
	}
}

func TestSearchIndexLegacyPagesAndFolderIsolation(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store := searchTestStore(t, "legacy@example.test")
	msg := Message{UID: 5, Validity: 3, Subject: "legacy needle"}
	store.write(pageFile("INBOX", "", 0), pageSnapshot{Page{Messages: []Message{msg}, Validity: 3}, time.Now()})
	store.write(letterFile("INBOX", msg), Letter{Message: msg, Body: "legacy cobalt"})
	if page := cachedSearch(t, store, "INBOX", "cobalt"); page.Total != 1 {
		t.Fatal("legacy snapshot identity could not be recovered")
	}
	if page := cachedSearch(t, store, "Other", "needle"); page.Total != 0 {
		t.Fatal("legacy folder identity was guessed")
	}
}

func TestSearchIndexBoundsTextAndRetainedProjection(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store := searchTestStore(t, "bounds@example.test")
	body := "prefix " + strings.Repeat("x", searchBodyBytes) + " omitted-suffix"
	for uid := uint32(1); uid <= 280; uid++ {
		store.SaveLetter("INBOX", Letter{Message: Message{UID: uid, Validity: 1}, Body: body})
	}
	preview := func(query string) Page {
		t.Helper()
		page, err := (&Persistent{Store: store}).SearchPreview(context.Background(), "INBOX", query, 20)
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	page := preview("prefix")
	if page.Total == 0 || page.Total >= 280 || store.search.bytes > searchIndexBytes || store.search.rows > searchIndexRows || len(store.search.files) > diskFiles {
		t.Fatalf("projection was empty or exceeded its budget: total=%d bytes=%d rows=%d", page.Total, store.search.bytes, store.search.rows)
	}
	if page := preview("omitted-suffix"); page.Total != 0 {
		t.Fatal("per-body bound was not applied")
	}
	reads := store.search.contentReads
	preview("prefix")
	if store.search.contentReads != reads {
		t.Fatal("budget omissions forced warm content scans")
	}
	// A malformed oversize cache file must not allocate its advertised size.
	oversized := filepath.Join(store.dir, "letter-oversized.json")
	f, err := os.Create(oversized)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(searchFileBytes + 1); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()
	preview("prefix")
	if store.search.contentReads != reads {
		t.Fatal("oversize or unchanged budget-omitted files were read")
	}
	if page := cachedSearch(t, store, "INBOX", "omitted-suffix"); page.Total != 280 {
		t.Fatal("preview limits hid existing cached text from offline search")
	}
	if page := cachedSearch(t, store, "INBOX", "prefix -omitted-suffix"); page.Total != 0 {
		t.Fatal("offline search accepted a negative term hidden beyond the preview limit")
	}
}

func TestSearchIndexFileMetadataBudget(t *testing.T) {
	dir := t.TempDir()
	for i := range diskFiles + 3 {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("letter-%05d.json", i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	files, limited, err := searchCacheFiles(context.Background(), dir, diskFiles)
	if err != nil || !limited || len(files) != diskFiles {
		t.Fatalf("metadata scan not bounded: count=%d limited=%v err=%v", len(files), limited, err)
	}
}

func TestSearchIndexConcurrentReadersAndWriter(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	writer := searchTestStore(t, "concurrent@example.test")
	reader := searchTestStore(t, "concurrent@example.test")
	msg := Message{UID: 1, Validity: 1}
	writer.SaveLetter("INBOX", Letter{Message: msg, Body: "needle"})
	var wg sync.WaitGroup
	wg.Add(3)
	for range 2 {
		go func() {
			defer wg.Done()
			for range 15 {
				page, err := reader.SearchCached("INBOX", "needle", 0, 0, 20)
				if err != nil && !errors.Is(err, ErrMailboxChanged) {
					t.Error(err)
				}
				if len(page.Messages) > 1 {
					t.Error("concurrent replacement duplicated native identity")
				}
			}
		}()
	}
	go func() {
		defer wg.Done()
		for i := range 15 {
			writer.SaveLetter("INBOX", Letter{Message: msg, Body: fmt.Sprintf("needle %d", i)})
		}
	}()
	wg.Wait()
	if page := cachedSearch(t, reader, "INBOX", `"needle 14"`); page.Total != 1 {
		t.Fatal("final cross-Store version did not converge")
	}
}

// Run cold and warm together: content-reads/op makes the avoided full body scan
// visible independently of filesystem page-cache effects on ns/op.
func BenchmarkSearchCachedIndex(b *testing.B) {
	b.Setenv("XDG_CACHE_HOME", b.TempDir())
	store, err := OpenStore("benchmark@example.test")
	if err != nil {
		b.Fatal(err)
	}
	body := strings.Repeat("synthetic cached text ", 400) + "cobalt launch"
	for uid := uint32(1); uid <= 512; uid++ {
		store.SaveLetter("INBOX", Letter{Message: Message{UID: uid, Validity: 1, Subject: "Synthetic"}, Body: body})
	}
	if err := store.Warning(); err != nil {
		b.Fatal(err)
	}
	for _, cold := range []bool{true, false} {
		name := "Warm"
		if cold {
			name = "Cold"
		}
		b.Run(name, func(b *testing.B) {
			if _, err := store.SearchCached("INBOX", "cobalt", 0, 0, 20); err != nil {
				b.Fatal(err)
			}
			var reads uint64
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				if cold {
					store.search = nil
				}
				var before uint64
				if store.search != nil {
					before = store.search.contentReads
				}
				if _, err := store.SearchCached("INBOX", "cobalt", 0, 0, 20); err != nil {
					b.Fatal(err)
				}
				reads += store.search.contentReads - before
			}
			b.ReportMetric(float64(reads)/float64(b.N), "content-reads/op")
		})
	}
}
