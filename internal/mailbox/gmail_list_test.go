package mailbox

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-imap/backend/memory"
	"github.com/emersion/go-imap/server"
)

// commandLog records the IMAP commands an account sends, without their tags.
type commandLog struct {
	mu       sync.Mutex
	pending  []byte
	commands []string
}

func (l *commandLog) written(p []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pending = append(l.pending, p...)
	for {
		line, rest, found := bytes.Cut(l.pending, []byte("\r\n"))
		if !found {
			return
		}
		l.pending = rest
		if _, command, ok := strings.Cut(string(line), " "); ok {
			l.commands = append(l.commands, command)
		}
	}
}

// since returns the commands sent after the previous call.
func (l *commandLog) since() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	sent := l.commands
	l.commands = nil
	return sent
}

type loggedConn struct {
	net.Conn
	log *commandLog
}

func (c loggedConn) Write(p []byte) (int, error) {
	c.log.written(p)
	return c.Conn.Write(p)
}

// sparseInbox is an Inbox whose UIDs the test chooses, served over IMAP.
type sparseInbox struct {
	mu    sync.Mutex
	inbox *memory.Mailbox
}

func (s *sparseInbox) set(uids []uint32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	messages := make([]*memory.Message, 0, len(uids))
	for _, uid := range uids {
		body := fmt.Sprintf("From: sample@example.com\r\nSubject: Sample %d\r\n\r\nBody", uid)
		messages = append(messages, &memory.Message{Uid: uid, Date: time.Unix(int64(uid), 0), Size: uint32(len(body)), Body: []byte(body)})
	}
	s.inbox.Messages = messages
}

func listingFixture(t *testing.T, uids []uint32) (*Gmail, *sparseInbox, *commandLog) {
	t.Helper()
	backend := memory.New()
	user, err := backend.Login(nil, "username", "password")
	if err != nil {
		t.Fatal(err)
	}
	mailbox, err := user.GetMailbox("INBOX")
	if err != nil {
		t.Fatal(err)
	}
	inbox := &sparseInbox{inbox: mailbox.(*memory.Mailbox)}
	inbox.set(uids)
	listener, dial := testTLS(t)
	srv := server.New(backend)
	srv.ErrorLog = log.New(io.Discard, "", 0)
	go func() { _ = srv.Serve(listener) }()
	sent := &commandLog{}
	g := &Gmail{Email: "username", Password: "password", dialTLS: func(addr string) (net.Conn, error) {
		conn, err := dial(addr)
		if err != nil {
			return nil, err
		}
		return loggedConn{conn, sent}, nil
	}}
	t.Cleanup(func() { g.Close(); _ = srv.Close() })
	return g, inbox, sent
}

func descendingUIDs(uids []uint32) []uint32 {
	sorted := append([]uint32(nil), uids...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] > sorted[j] })
	return sorted
}

// requirePages lists the whole mailbox page by page and compares every page
// with the rows a listing of all UIDs would have produced.
func requirePages(t *testing.T, g *Gmail, uids []uint32, limit int, context_ string) {
	t.Helper()
	want := descendingUIDs(uids)
	var before, validity uint32
	for start := 0; ; start += limit {
		page, err := g.ListPage(context.Background(), "INBOX", "", before, validity, limit)
		if err != nil {
			t.Fatalf("%s: page at %d: %v", context_, start, err)
		}
		end := min(start+limit, len(want))
		var got []uint32
		for _, message := range page.Messages {
			got = append(got, message.UID)
		}
		if fmt.Sprint(got) != fmt.Sprint(want[min(start, len(want)):end]) {
			t.Fatalf("%s: page at %d listed %v, want %v", context_, start, got, want[min(start, len(want)):end])
		}
		if start == 0 && page.Total != len(want) {
			t.Fatalf("%s: first page counted %d messages of %d", context_, page.Total, len(want))
		}
		if more := end < len(want); more != (page.NextBefore != 0) {
			t.Fatalf("%s: page at %d says more=%v with %d of %d listed", context_, start, page.NextBefore != 0, end, len(want))
		}
		if page.NextBefore == 0 {
			return
		}
		before, validity = page.NextBefore, page.Validity
	}
}

func uidRun(from, to, step uint32) []uint32 {
	var uids []uint32
	for uid := from; uid <= to; uid += step {
		uids = append(uids, uid)
	}
	return uids
}

func searchesWholeMailbox(commands []string) bool {
	for _, command := range commands {
		if strings.HasPrefix(command, "UID SEARCH") && !strings.Contains(command, " UID ") {
			return true
		}
	}
	return false
}

func TestPlainPagesNeverSearchTheWholeMailbox(t *testing.T) {
	// 3000 messages with gaps: every third UID of 1..9000.
	uids := uidRun(1, 9000, 3)
	g, _, sent := listingFixture(t, uids)
	requirePages(t, g, uids, 20, "sparse mailbox")
	commands := sent.since()
	if searchesWholeMailbox(commands) {
		t.Fatalf("a plain page searched the whole mailbox: %q", commands)
	}
	// 150 pages; anything near one search plus one fetch each is fine.
	if len(commands) > 2*150+10 {
		t.Fatalf("150 pages took %d commands", len(commands))
	}
}

func searchCommands(commands []string) int {
	searches := 0
	for _, command := range commands {
		if strings.HasPrefix(command, "UID SEARCH") {
			searches++
		}
	}
	return searches
}

// selectInbox leaves the Inbox selected without listing a plain page of it,
// as a search does.
func selectInbox(t *testing.T, g *Gmail, sent *commandLog) {
	t.Helper()
	if _, err := g.ListPage(context.Background(), "INBOX", "nothing matches this", 0, 0, 20); err != nil {
		t.Fatal(err)
	}
	sent.since()
}

// Trash and Spam keep handing out UIDs while holding few messages or none: an
// empty Trash here had given out ten thousand. Walking down such a mailbox a
// window at a time took four commands to find nothing.
func TestSmallAndSparseMailboxesAreFoundWithFewSearches(t *testing.T) {
	for name, test := range map[string]struct {
		uids     []uint32
		searches int
	}{
		"a few messages far apart":   {[]uint32{10, 500000, 900000}, 1},
		"old mail under a long gap":  {append(uidRun(1, 200, 1), 2000000), 2},
		"no messages":                {nil, 1},
		"fewer messages than a page": {uidRun(100000, 100011, 1), 1},
	} {
		t.Run(name, func(t *testing.T) {
			g, _, sent := listingFixture(t, test.uids)
			selectInbox(t, g, sent)
			page, err := g.ListPage(context.Background(), "INBOX", "", 0, 0, 20)
			if err != nil {
				t.Fatal(err)
			}
			if want := min(len(test.uids), 20); len(page.Messages) != want || page.Total != len(test.uids) {
				t.Fatalf("listed %d of %d, total %d", len(page.Messages), len(test.uids), page.Total)
			}
			if searches := searchCommands(sent.since()); searches > test.searches {
				t.Fatalf("first page took %d searches", searches)
			}
			requirePages(t, g, test.uids, 20, name)
		})
	}
}

// The first listing of a mailbox selects it, and Gmail takes a third of a
// second per command: the rows must come with the one command after that.
func TestListingAMailboxItJustSelectedTakesOneCommand(t *testing.T) {
	random := rand.New(rand.NewPCG(3, 5))
	mailboxes := map[string][]uint32{
		"large and sparse":         uidRun(1, 9000, 3),
		"a few messages far apart": {10, 500000, 900000},
		"one page and its spares":  uidRun(7, 7+29*4, 4),
		"one more than that":       uidRun(7, 7+30*4, 4),
		"one message":              {41},
		"no messages":              nil,
	}
	for i := range 12 {
		var uids []uint32
		next := uint32(0)
		for range random.IntN(90) {
			next += uint32(1 + random.IntN(50))
			uids = append(uids, next)
		}
		mailboxes[fmt.Sprintf("random %d", i)] = uids
	}
	for name, uids := range mailboxes {
		t.Run(name, func(t *testing.T) {
			g, _, sent := listingFixture(t, uids)
			page, err := g.ListPage(context.Background(), "INBOX", "", 0, 0, 20)
			if err != nil {
				t.Fatal(err)
			}
			var afterSelecting []string
			for _, command := range sent.since() {
				if strings.Contains(command, "FETCH") || strings.Contains(command, "SEARCH") {
					afterSelecting = append(afterSelecting, command)
				}
			}
			if want := min(len(uids), 1); len(afterSelecting) != want {
				t.Fatalf("the first listing sent %q", afterSelecting)
			}
			var got []uint32
			for _, message := range page.Messages {
				got = append(got, message.UID)
			}
			want := descendingUIDs(uids)
			want = want[:min(len(want), 20)]
			if fmt.Sprint(got) != fmt.Sprint(want) || page.Total != len(uids) || (page.NextBefore != 0) != (len(uids) > 20) {
				t.Fatalf("listed %v (total %d, next %d), want %v of %d", got, page.Total, page.NextBefore, want, len(uids))
			}
			// The pages below it, and the first page again, follow from it.
			requirePages(t, g, uids, 20, name)
		})
	}
}

func TestListingAPageAgainTakesOneCommand(t *testing.T) {
	uids := uidRun(1, 900, 3)
	g, inbox, sent := listingFixture(t, uids)
	first, err := g.ListPage(context.Background(), "INBOX", "", 0, 0, 20)
	if err != nil {
		t.Fatal(err)
	}
	second, err := g.ListPage(context.Background(), "INBOX", "", first.NextBefore, first.Validity, 20)
	if err != nil || len(second.Messages) != 20 {
		t.Fatalf("second page: %d rows, %v", len(second.Messages), err)
	}
	sent.since()
	for _, cursor := range []uint32{0, first.NextBefore} {
		if _, err := g.ListPage(context.Background(), "INBOX", "", cursor, first.Validity, 20); err != nil {
			t.Fatal(err)
		}
		if commands := sent.since(); len(commands) != 1 || !strings.HasPrefix(commands[0], "UID FETCH") {
			t.Fatalf("listing the page below %d again sent %q", cursor, commands)
		}
	}

	// New mail and a few removed rows still come back with that one command.
	uids = append(uids, 901, 905)
	kept := uids[:0]
	for _, uid := range uids {
		if uid != 898 && uid != 880 && uid != 850 {
			kept = append(kept, uid)
		}
	}
	uids = kept
	inbox.set(uids)
	page, err := g.ListPage(context.Background(), "INBOX", "", 0, first.Validity, 20)
	if err != nil {
		t.Fatal(err)
	}
	commands := sent.since()
	var got []uint32
	for _, message := range page.Messages {
		got = append(got, message.UID)
	}
	if want := descendingUIDs(uids)[:20]; fmt.Sprint(got) != fmt.Sprint(want) || page.Total != len(uids) || page.NextBefore != want[19] {
		t.Fatalf("refreshed page listed %v (total %d, next %d), want %v of %d", got, page.Total, page.NextBefore, want, len(uids))
	}
	if len(commands) != 1 {
		t.Fatalf("refresh after new mail and removals sent %q", commands)
	}
}

func TestPlainPagesStayCorrectWhileTheMailboxChanges(t *testing.T) {
	random := rand.New(rand.NewPCG(7, 11))
	uids := uidRun(5, 2000, 5)
	g, inbox, sent := listingFixture(t, uids)
	next := uint32(2001)
	for round := range 40 {
		switch random.IntN(5) {
		case 0: // a burst of new mail, sometimes more than a page
			for range 1 + random.IntN(45) {
				next += uint32(1 + random.IntN(4))
				uids = append(uids, next)
			}
		case 1: // remove a few of the newest
			for range 1 + random.IntN(4) {
				if len(uids) > 0 {
					newest := descendingUIDs(uids)
					victim := newest[random.IntN(min(len(newest), 25))]
					uids = removeUID(uids, victim)
				}
			}
		case 2: // remove more of the first pages than the slack covers
			newest := descendingUIDs(uids)
			for _, victim := range newest[:min(len(newest), 15+random.IntN(40))] {
				if random.IntN(2) == 0 {
					uids = removeUID(uids, victim)
				}
			}
		case 3: // remove from anywhere
			for range random.IntN(60) {
				if len(uids) > 0 {
					uids = removeUID(uids, uids[random.IntN(len(uids))])
				}
			}
		case 4: // nothing changed
		}
		inbox.set(uids)
		requirePages(t, g, uids, 20, fmt.Sprintf("round %d", round))
	}
	if commands := sent.since(); searchesWholeMailbox(commands) {
		t.Fatal("a plain page searched the whole mailbox")
	}
	uids = nil
	inbox.set(uids)
	requirePages(t, g, uids, 20, "emptied mailbox")
}

func removeUID(uids []uint32, victim uint32) []uint32 {
	kept := uids[:0]
	for _, uid := range uids {
		if uid != victim {
			kept = append(kept, uid)
		}
	}
	return kept
}
