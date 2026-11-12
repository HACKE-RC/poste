package mailbox

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-imap"
)

type searchTestMailbox struct {
	uids     []uint32
	matches  map[string][]uint32
	seen     map[uint32]bool
	validity uint32
}

type searchTestServer struct {
	mu         sync.Mutex
	folders    map[string]*searchTestMailbox
	selected   map[net.Conn]string
	queries    []string
	failSearch bool
	failFetch  bool
	failLabel  bool
}

// Use the same authenticated IMAP fixture as the listing/unread tests. Search
// membership and FETCH existence are separate, so expunges exercise real paging.
func searchListingFixture(t *testing.T, folders map[string]*searchTestMailbox) (*Gmail, *searchTestServer) {
	t.Helper()
	s := &searchTestServer{folders: folders, selected: make(map[net.Conn]string)}
	_, g := serveScriptedIMAP(t, "IMAP4rev1 X-GM-EXT-1 MOVE", func(conn net.Conn, command string) bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		box := s.folders[s.selected[conn]]
		switch {
		case strings.HasPrefix(command, "LIST "):
			for folder := range s.folders {
				fmt.Fprintf(conn, "* LIST (\\HasNoChildren) \"/\" %q\r\n", folder)
			}
		case strings.HasPrefix(command, "RENAME ") || strings.HasPrefix(command, "DELETE "):
			fields := strings.Fields(command)
			name := strings.Trim(fields[1], "\"")
			destination := ""
			if fields[0] == "RENAME" {
				destination = strings.Trim(fields[2], "\"")
				s.folders[destination] = s.folders[name]
			}
			delete(s.folders, name)
			for _, mailbox := range s.folders {
				matches := mailbox.matches["label:"+name]
				delete(mailbox.matches, "label:"+name)
				if destination != "" {
					mailbox.matches["label:"+destination] = matches
				}
			}
			if s.failLabel {
				s.failLabel = false
				// The provider changed membership, but its acknowledgement
				// was lost. A failed mutation must still drop old snapshots.
				_ = conn.Close()
			}
		case strings.HasPrefix(command, "EXAMINE ") || strings.HasPrefix(command, "SELECT "):
			_, folder, _ := strings.Cut(command, " ")
			folder = strings.Trim(folder, "\"")
			s.selected[conn] = folder
			box = s.folders[folder]
			if box == nil {
				return false
			}
			fmt.Fprintf(conn, "* FLAGS (\\Seen)\r\n* %d EXISTS\r\n* OK [UIDVALIDITY %d] stable\r\n", len(box.uids), box.validity)
		case strings.HasPrefix(command, "UID SEARCH X-GM-RAW "):
			query, err := strconv.Unquote(strings.TrimPrefix(command, "UID SEARCH X-GM-RAW "))
			if err != nil {
				t.Errorf("search grammar was not one quoted argument: %v", err)
				return false
			}
			s.queries = append(s.queries, query)
			if s.failSearch {
				s.failSearch = false
				_ = conn.Close()
				return true
			}
			matches := box.matches[query]
			if query == "is:unread" {
				matches = box.uids
			}
			fmt.Fprint(conn, "* SEARCH")
			// Deliberately do not assume that SEARCH results arrive sorted.
			for i := len(matches) - 1; i >= 0; i-- {
				uid := matches[i]
				if slices.Contains(box.uids, uid) && (query != "is:unread" || !box.seen[uid]) {
					fmt.Fprintf(conn, " %d", uid)
				}
			}
			fmt.Fprint(conn, "\r\n")
		case strings.HasPrefix(command, "UID FETCH "):
			if s.failFetch {
				s.failFetch = false
				_ = conn.Close()
				return true
			}
			setText, _, _ := strings.Cut(strings.TrimPrefix(command, "UID FETCH "), " ")
			set, err := imap.ParseSeqSet(setText)
			if err != nil {
				t.Errorf("invalid FETCH set: %v", err)
				return false
			}
			for i, uid := range box.uids {
				if set.Contains(uid) {
					row := envelopeRow(uint32(i+1), uid)
					if box.seen[uid] {
						row = strings.Replace(row, "FLAGS ()", "FLAGS (\\Seen)", 1)
					}
					fmt.Fprint(conn, row)
				}
			}
		case strings.HasPrefix(command, "UID STORE "):
			fields := strings.Fields(command)
			uid, err := strconv.ParseUint(fields[2], 10, 32)
			if err != nil {
				return false
			}
			if box.seen == nil {
				box.seen = make(map[uint32]bool)
			}
			box.seen[uint32(uid)] = fields[3] == "+FLAGS.SILENT"
		case strings.HasPrefix(command, "UID MOVE "):
			fields := strings.Fields(command)
			uid, err := strconv.ParseUint(fields[2], 10, 32)
			if err != nil {
				return false
			}
			box.uids = slices.DeleteFunc(box.uids, func(n uint32) bool { return n == uint32(uid) })
		default:
			return false
		}
		return true
	})
	return g, s
}

func searchBox(uids []uint32) *searchTestMailbox {
	return &searchTestMailbox{uids: uids, validity: 1, matches: map[string][]uint32{"all": slices.Clone(uids)}}
}

func requireSearchPage(t *testing.T, g *Gmail, folder, query string, before, validity uint32, limit, total int, next uint32, want ...uint32) Page {
	t.Helper()
	page, err := g.ListPage(context.Background(), folder, query, before, validity, limit)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]uint32, len(page.Messages))
	for i, msg := range page.Messages {
		got[i] = msg.UID
		if msg.Validity != page.Validity {
			t.Fatal("message validity differs from page")
		}
	}
	if !slices.Equal(got, want) || page.Total != total || page.NextBefore != next {
		t.Fatalf("rows %v total %d next %d; want %v total %d next %d", got, page.Total, page.NextBefore, want, total, next)
	}
	return page
}

func TestSearchSnapshotPagesKeepExactTotalsAndCursor(t *testing.T) {
	g, server := searchListingFixture(t, map[string]*searchTestMailbox{"INBOX": searchBox([]uint32{1, 7, 300, 900, 40000, 900000})})
	first := requireSearchPage(t, g, "INBOX", "all", 0, 0, 2, 6, 40000, 900000, 40000)
	requireSearchPage(t, g, "INBOX", "all", first.NextBefore, first.Validity, 2, 6, 300, 900, 300)
	requireSearchPage(t, g, "INBOX", "all", 300, first.Validity, 2, 6, 0, 7, 1)
	// Revisit the middle with a different size: earlier slicing must not have
	// overwritten the shared snapshot, including its total and oldest UIDs.
	requireSearchPage(t, g, "INBOX", "all", 40000, first.Validity, 3, 6, 7, 900, 300, 7)
	requireSearchPage(t, g, "INBOX", "all", 1, first.Validity, 2, 6, 0)
	server.mu.Lock()
	defer server.mu.Unlock()
	if len(server.queries) != 1 {
		t.Fatalf("continuations repeated full SEARCH %d times", len(server.queries))
	}
}

func TestSearchFirstPageRefreshesMembershipAndQuotedGrammar(t *testing.T) {
	const query = `subject:"Quarterly report" -is:spam`
	box := searchBox([]uint32{1, 3, 7})
	box.matches[query] = []uint32{1, 3, 7}
	g, server := searchListingFixture(t, map[string]*searchTestMailbox{"INBOX": box})
	first := requireSearchPage(t, g, "INBOX", query, 0, 0, 1, 3, 7, 7)
	server.mu.Lock()
	box.uids = []uint32{1, 3, 7, 9}
	box.matches[query] = []uint32{1, 3, 9}
	server.mu.Unlock()
	requireSearchPage(t, g, "INBOX", query, 0, first.Validity, 1, 3, 9, 9)
	requireSearchPage(t, g, "INBOX", query, 9, first.Validity, 2, 3, 0, 3, 1)
	server.mu.Lock()
	defer server.mu.Unlock()
	if !slices.Equal(server.queries, []string{query, query}) {
		t.Fatal("first-page refresh did not preserve the provider query")
	}
}

func TestSearchUnreadRefreshAndLocalMutationsInvalidate(t *testing.T) {
	for _, operation := range []string{"remote refresh", "flag continuation", "move continuation"} {
		t.Run(operation, func(t *testing.T) {
			box := searchBox([]uint32{1, 2, 3, 4, 5})
			g, server := searchListingFixture(t, map[string]*searchTestMailbox{"INBOX": box})
			first := requireSearchPage(t, g, "INBOX", "is:unread", 0, 0, 2, 5, 4, 5, 4)
			message := Message{UID: 3, Validity: first.Validity}
			switch operation {
			case "remote refresh":
				server.mu.Lock()
				box.seen = map[uint32]bool{3: true, 5: true}
				server.mu.Unlock()
				requireSearchPage(t, g, "INBOX", "is:unread", 0, 0, 2, 3, 2, 4, 2)
			case "flag continuation":
				if err := g.Flag("INBOX", message, FlagSeen, true); err != nil {
					t.Fatal(err)
				}
				requireSearchPage(t, g, "INBOX", "is:unread", 4, first.Validity, 2, 4, 0, 2, 1)
			case "move continuation":
				if err := g.Move("INBOX", message, "Archive"); err != nil {
					t.Fatal(err)
				}
				requireSearchPage(t, g, "INBOX", "is:unread", 4, first.Validity, 2, 4, 0, 2, 1)
			}
		})
	}
}

func TestSearchSnapshotsIsolateQueriesFoldersAccountsAndValidity(t *testing.T) {
	box := searchBox([]uint32{1, 2, 3, 4})
	box.matches["other"] = []uint32{1, 3}
	g, server := searchListingFixture(t, map[string]*searchTestMailbox{"INBOX": box, "Archive": searchBox([]uint32{10, 20})})
	first := requireSearchPage(t, g, "INBOX", "all", 0, 0, 1, 4, 4, 4)
	requireSearchPage(t, g, "INBOX", "other", 4, 1, 2, 2, 0, 3, 1)
	requireSearchPage(t, g, "Archive", "all", 4, 1, 2, 2, 0)
	other, _ := searchListingFixture(t, map[string]*searchTestMailbox{"INBOX": searchBox([]uint32{1, 3})})
	requireSearchPage(t, other, "INBOX", "all", 4, 1, 2, 2, 0, 3, 1)
	server.mu.Lock()
	box.validity = 2
	box.uids = []uint32{1, 2}
	box.matches["all"] = []uint32{1, 2}
	server.mu.Unlock()
	if page, err := g.ListPage(context.Background(), "INBOX", "all", first.NextBefore, first.Validity, 2); !errors.Is(err, ErrMailboxChanged) || len(page.Messages) != 0 {
		t.Fatalf("stale cursor returned a page: %v", err)
	}
	requireSearchPage(t, g, "INBOX", "all", 4, 2, 2, 2, 0, 2, 1)
}

func TestSearchContinuationRepairsExpungedRows(t *testing.T) {
	box := searchBox([]uint32{1, 2, 3, 4, 5, 6})
	g, server := searchListingFixture(t, map[string]*searchTestMailbox{"INBOX": box})
	first := requireSearchPage(t, g, "INBOX", "all", 0, 0, 2, 6, 5, 6, 5)
	server.mu.Lock()
	box.uids = []uint32{1, 2, 4, 5, 6}
	server.mu.Unlock()
	requireSearchPage(t, g, "INBOX", "all", first.NextBefore, first.Validity, 2, 5, 2, 4, 2)
	server.mu.Lock()
	box.uids = []uint32{5, 6}
	server.mu.Unlock()
	requireSearchPage(t, g, "INBOX", "all", 2, first.Validity, 2, 2, 0)
}

func TestSearchFailuresNeverServeOrPublishOldSnapshots(t *testing.T) {
	for _, failure := range []string{"refresh search", "cached fetch", "fresh fetch"} {
		t.Run(failure, func(t *testing.T) {
			box := searchBox([]uint32{1, 2, 3, 4})
			g, server := searchListingFixture(t, map[string]*searchTestMailbox{"INBOX": box})
			first := requireSearchPage(t, g, "INBOX", "all", 0, 0, 2, 4, 3, 4, 3)
			before := uint32(0)
			server.mu.Lock()
			if failure == "refresh search" {
				server.failSearch = true
			} else {
				server.failFetch = true
				if failure == "cached fetch" {
					before = first.NextBefore
				}
			}
			server.mu.Unlock()
			if page, err := g.ListPage(context.Background(), "INBOX", "all", before, first.Validity, 2); err == nil || len(page.Messages) != 0 || page.Total != 0 {
				t.Fatalf("provider failure returned data or no error: %v", err)
			}
			server.mu.Lock()
			box.matches["all"] = []uint32{1, 3, 4}
			server.mu.Unlock()
			requireSearchPage(t, g, "INBOX", "all", 3, first.Validity, 2, 3, 0, 1)
		})
	}
}

func TestSearchSnapshotLifetimeBoundsAndExactKeys(t *testing.T) {
	var listings gmailListings
	key := searchMemoKey{folder: "INBOX", query: "all", validity: 1}
	_, generation, _ := listings.searchSnapshot(key, 0)
	listings.rememberSearch(key, []uint32{1, 2, 3}, generation)
	for _, distinct := range []searchMemoKey{{"Archive", "all", 1}, {"INBOX", " all", 1}, {"INBOX", "all", 2}} {
		if _, _, ok := listings.searchSnapshot(distinct, 2); ok {
			t.Fatal("snapshot crossed an exact cache key")
		}
	}
	listings.mu.Lock()
	memo := listings.searches[key]
	memo.at = time.Now().Add(-searchSnapshotLife)
	listings.searches[key] = memo
	listings.mu.Unlock()
	if _, _, ok := listings.searchSnapshot(key, 2); ok {
		t.Fatal("expired continuation was reused")
	}
	for i := range searchSnapshotLimit + 3 {
		k := searchMemoKey{folder: "INBOX", query: fmt.Sprint(i), validity: 1}
		_, ticket, _ := listings.searchSnapshot(k, 0)
		listings.rememberSearch(k, []uint32{1, 2}, ticket)
	}
	if len(listings.searches) != searchSnapshotLimit {
		t.Fatalf("snapshot count was not bounded: %d", len(listings.searches))
	}
	listings.invalidateSearches()
	// Capacity, not merely length, is retained by a subslice.
	_, generation, _ = listings.searchSnapshot(key, 0)
	listings.rememberSearch(key, make([]uint32, 1, searchSnapshotBytes/4+1), generation)
	if len(listings.searches) != 0 || listings.searchBytes != 0 {
		t.Fatal("oversized backing array was retained")
	}
	for i := range 3 {
		k := searchMemoKey{folder: "INBOX", query: fmt.Sprint(i), validity: 1}
		_, ticket, _ := listings.searchSnapshot(k, 0)
		listings.rememberSearch(k, make([]uint32, searchSnapshotBytes/8), ticket)
	}
	if len(listings.searches) != 1 || listings.searchBytes > searchSnapshotBytes {
		t.Fatal("aggregate snapshot payload exceeded its bound")
	}
}

func TestSearchSnapshotsRejectInFlightResultsAfterInvalidation(t *testing.T) {
	var listings gmailListings
	key := searchMemoKey{"INBOX", "all", 1}
	_, old, _ := listings.searchSnapshot(key, 0)
	listings.invalidateSearches()
	listings.rememberSearch(key, []uint32{1, 2}, old)
	if _, _, ok := listings.searchSnapshot(key, 2); ok {
		t.Fatal("mutation allowed an old in-flight search to repopulate the cache")
	}
	_, old, _ = listings.searchSnapshot(key, 0)
	_, fresh, _ := listings.searchSnapshot(key, 0)
	listings.rememberSearch(key, []uint32{1, 3}, fresh)
	listings.rememberSearch(key, []uint32{1, 2}, old)
	if got, _, ok := listings.searchSnapshot(key, 3); !ok || !slices.Equal(got, []uint32{1, 3}) {
		t.Fatal("older concurrent search replaced an explicit refresh")
	}
}

func TestSearchSnapshotReadersNeverMutateSharedUIDs(t *testing.T) {
	var listings gmailListings
	key := searchMemoKey{"INBOX", "all", 1}
	uids := uidRun(1, 500, 1)
	_, generation, _ := listings.searchSnapshot(key, 0)
	listings.rememberSearch(key, uids, generation)
	var readers sync.WaitGroup
	for before := uint32(2); before < 100; before++ {
		readers.Go(func() {
			got, _, ok := listings.searchSnapshot(key, before)
			if !ok {
				t.Error("snapshot disappeared")
				return
			}
			page, _ := searchUIDPage(got, before, 10)
			if page[len(page)-1] != before-1 {
				t.Error("concurrent page had the wrong upper bound")
			}
		})
	}
	readers.Wait()
	if !slices.Equal(uids, uidRun(1, 500, 1)) {
		t.Fatal("pagination mutated a shared snapshot")
	}
}

func TestSearchEmptyResultsRefreshAndFallbackSearchStillPages(t *testing.T) {
	t.Run("empty Gmail result", func(t *testing.T) {
		box := searchBox([]uint32{1, 3})
		g, server := searchListingFixture(t, map[string]*searchTestMailbox{"INBOX": box})
		requireSearchPage(t, g, "INBOX", "absent", 0, 0, 2, 0, 0)
		server.mu.Lock()
		box.matches["absent"] = []uint32{1, 3}
		server.mu.Unlock()
		requireSearchPage(t, g, "INBOX", "absent", 0, 0, 1, 2, 3, 3)
		requireSearchPage(t, g, "INBOX", "absent", 3, 1, 1, 2, 0, 1)
	})
	t.Run("non-Gmail text search", func(t *testing.T) {
		g, _, _ := listingFixture(t, []uint32{1, 3, 7})
		first := requireSearchPage(t, g, "INBOX", "Sample", 0, 0, 2, 3, 3, 7, 3)
		requireSearchPage(t, g, "INBOX", "Sample", first.NextBefore, first.Validity, 2, 3, 0, 1)
	})
}

func TestGmailSeedFoldersDoesNotConnect(t *testing.T) {
	g := &Gmail{dialTLS: func(string) (net.Conn, error) {
		t.Error("seeding saved folders contacted the provider")
		return nil, errors.New("unexpected connection")
	}}
	g.SeedFolders([]Folder{{Path: "Saved Drafts", Role: FolderDrafts}})
	if g.drafts != "Saved Drafts" {
		t.Fatal("saved draft role was not restored")
	}
	g.SeedFolders(nil)
	if g.drafts != "" {
		t.Fatal("seeding empty folders retained an obsolete draft role")
	}
}

func TestSearchLabelManagementRefreshesContinuationMembership(t *testing.T) {
	for _, operation := range []string{"rename", "delete"} {
		for _, uncertain := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/uncertain=%t", operation, uncertain), func(t *testing.T) {
				box := searchBox([]uint32{1, 2, 3, 4, 5})
				box.matches["label:Old"] = []uint32{1, 2, 3, 4}
				g, server := searchListingFixture(t, map[string]*searchTestMailbox{
					"INBOX": box,
					"Old":   searchBox([]uint32{1, 2, 3, 4}),
				})
				first := requireSearchPage(t, g, "INBOX", "label:Old", 0, 0, 2, 4, 3, 4, 3)
				// Rename must invalidate negative snapshots for the new name
				// as well as positive snapshots for the old one.
				requireSearchPage(t, g, "INBOX", "label:New", 0, 0, 2, 0, 0)
				server.mu.Lock()
				server.failLabel = uncertain
				server.mu.Unlock()
				err := g.ManageLabel(operation, "Old", "New")
				if (err != nil) != uncertain {
					t.Fatalf("mutation uncertainty=%t: %v", uncertain, err)
				}
				requireSearchPage(t, g, "INBOX", "label:Old", first.NextBefore, first.Validity, 2, 0, 0)
				if operation == "rename" {
					requireSearchPage(t, g, "INBOX", "label:New", first.NextBefore, first.Validity, 2, 4, 0, 2, 1)
				}
				// Every message still exists: missing-FETCH/expunge repair
				// cannot conceal an obsolete query-membership snapshot.
				requireSearchPage(t, g, "INBOX", "all", 0, 0, 5, 5, 0, 5, 4, 3, 2, 1)
			})
		}
	}
}
