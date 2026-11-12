package mailbox

import (
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
)

// An unfiltered page is the newest rows below its cursor. Asking the server
// for every UID in the mailbox to find them (UID SEARCH ALL) returned tens of
// thousands of numbers per page from a large Inbox, and Gmail answers each
// command about a third of a second after it is sent. listPlain therefore
// searches only a window of UIDs just below the cursor, and remembers where a
// page ended: listing the same page again is one UID FETCH from that floor. A
// mailbox the request itself has just selected needs no search either: its
// newest rows are its last sequence numbers.

const (
	// pageSlack is how many UIDs below a page are remembered with it, so the
	// page still fills from one command after that many of its messages left.
	pageSlack = 10
	// A remembered first page is open-ended above: everything that arrived
	// since comes back with it. Past this age the window search is used.
	firstPageMemoLife = 10 * time.Minute
	// windowMargin is how many times the wanted rows the first window is
	// sized to hold at the mailbox's average density. Recent mail is often
	// sparser than the average, and a second search costs a whole command
	// where a wider first one costs a few hundred more numbers.
	windowMargin = 4
	// Search continuations share an exact UID snapshot, never a first-page
	// result. Bound both its age and retained payload per account.
	searchSnapshotLife  = 2 * time.Minute
	searchSnapshotLimit = 16
	searchSnapshotBytes = 4 << 20
)

type pageMemoKey struct {
	folder string
	before uint32
	limit  int
}

// pageMemo is what the last listing of a page learned about where it ends.
type pageMemo struct {
	validity uint32
	floor    uint32 // the page's rows, and up to pageSlack below them, are at or above this UID
	more     bool   // older messages existed below floor
	at       time.Time
}

type mailboxSize struct {
	validity uint32
	messages int
}

type searchMemoKey struct {
	folder   string
	query    string
	validity uint32
}

type searchMemo struct {
	uids []uint32 // ascending and immutable after publication
	at   time.Time
}

func searchMemoBytes(key searchMemoKey, memo searchMemo) int {
	return len(key.folder) + len(key.query) + 4*cap(memo.uids)
}

// gmailListings is shared by an account's sessions; its zero value is ready.
type gmailListings struct {
	mu               sync.Mutex
	pages            map[pageMemoKey]pageMemo
	totals           map[string]mailboxSize
	searches         map[searchMemoKey]searchMemo
	searchBytes      int
	searchGeneration uint64 // prevents in-flight results undoing refresh/invalidation
}

func (l *gmailListings) page(key pageMemoKey, validity uint32) (pageMemo, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	memo, ok := l.pages[key]
	if !ok || memo.validity != validity || (key.before == 0 && time.Since(memo.at) > firstPageMemoLife) {
		return pageMemo{}, false
	}
	return memo, true
}

func (l *gmailListings) rememberPage(key pageMemoKey, memo pageMemo) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if memo.floor == 0 {
		delete(l.pages, key)
		return
	}
	if l.pages == nil || len(l.pages) >= 256 {
		l.pages = map[pageMemoKey]pageMemo{}
	}
	memo.at = time.Now()
	l.pages[key] = memo
}

func (l *gmailListings) total(folder string, validity uint32) (int, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	size, ok := l.totals[folder]
	return size.messages, ok && size.validity == validity
}

func (l *gmailListings) rememberTotal(folder string, validity uint32, messages int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.totals == nil || len(l.totals) >= 256 {
		l.totals = map[string]mailboxSize{}
	}
	l.totals[folder] = mailboxSize{validity, messages}
}

// searchSnapshot returns only continuations. Starting a new search forgets the
// old result immediately, including when its replacement later fails.
func (l *gmailListings) searchSnapshot(key searchMemoKey, before uint32) ([]uint32, uint64, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, memo := range l.searches {
		if time.Since(memo.at) >= searchSnapshotLife {
			l.searchBytes -= searchMemoBytes(k, memo)
			delete(l.searches, k)
		}
	}
	if memo, ok := l.searches[key]; ok {
		if before != 0 {
			return memo.uids, l.searchGeneration, true
		}
		l.searchBytes -= searchMemoBytes(key, memo)
		delete(l.searches, key)
	}
	l.searchGeneration++
	return nil, l.searchGeneration, false
}

// rememberSearch takes ownership of uids; readers only slice its backing array.
func (l *gmailListings) rememberSearch(key searchMemoKey, uids []uint32, generation uint64) {
	memo := searchMemo{uids: uids, at: time.Now()}
	size := searchMemoBytes(key, memo)
	l.mu.Lock()
	defer l.mu.Unlock()
	if generation != l.searchGeneration || size > searchSnapshotBytes {
		return
	}
	if old, ok := l.searches[key]; ok {
		l.searchBytes -= searchMemoBytes(key, old)
		delete(l.searches, key)
	}
	for len(l.searches) >= searchSnapshotLimit || l.searchBytes+size > searchSnapshotBytes {
		var oldest searchMemoKey
		var at time.Time
		for k, entry := range l.searches {
			if at.IsZero() || entry.at.Before(at) {
				oldest, at = k, entry.at
			}
		}
		l.searchBytes -= searchMemoBytes(oldest, l.searches[oldest])
		delete(l.searches, oldest)
	}
	if l.searches == nil {
		l.searches = make(map[searchMemoKey]searchMemo)
	}
	// A substring supplied by a caller must not retain an uncounted buffer.
	key.folder, key.query = strings.Clone(key.folder), strings.Clone(key.query)
	l.searches[key] = memo
	l.searchBytes += size
}

// A Gmail mutation may affect queries in any label/mailbox, including All Mail.
// Advancing the generation also rejects searches overlapping that mutation.
func (l *gmailListings) invalidateSearches() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.searches = nil
	l.searchBytes = 0
	l.searchGeneration++
}

// listedRow is a fetched row with its sequence number in the session's view.
// The newest message's sequence number is the number of messages there.
type listedRow struct {
	Message
	seq uint32
}

// fetchRows runs fetch, the client's FETCH or UID FETCH, and gathers its rows.
func fetchRows(fetch func(*imap.SeqSet, []imap.FetchItem, chan *imap.Message) error, set *imap.SeqSet, items []imap.FetchItem, validity uint32) ([]listedRow, error) {
	var rows []listedRow
	ch := make(chan *imap.Message, 32)
	done := make(chan error, 1)
	go func() { done <- fetch(set, items, ch) }()
	for raw := range ch {
		if raw.Envelope != nil {
			rows = append(rows, listedRow{envelope(raw, validity), raw.SeqNum})
		}
	}
	return rows, <-done
}

// listPlain lists the limit newest messages below before (zero: the newest of
// the mailbox) without a search over the whole mailbox. selected says that
// this request selected the mailbox, so box holds the server's own count of
// its messages as of now.
func (l *gmailListings) listPlain(c *client.Client, box *imap.MailboxStatus, selected bool, folder string, before uint32, limit int) (Page, error) {
	items, err := fetchMetadata(c)
	if err != nil {
		return Page{}, err
	}
	validity := box.UidValidity
	key := pageMemoKey{folder, before, limit}

	var rows []listedRow
	// Every message from floor up to the cursor is in rows or in spare, the
	// UIDs found below the page but not fetched. beyond says whether messages
	// exist below floor; until something is known, assume they do.
	floor, spare, beyond := before, 0, true
	// A page below the first also asks for "*", the mailbox's newest message:
	// its sequence number is how many messages there are now. Without it the
	// total shown on such a page is the one its first page last saw.
	var newest listedRow
	keep := func(fetched []listedRow, low, top uint32) {
		for _, row := range fetched {
			if before != 0 && row.UID >= before && row.UID > newest.UID {
				newest = row
			}
			// "low:*" names the newest message even when it lies below low.
			if row.UID >= low && (top == 0 || row.UID < top) {
				rows = append(rows, row)
			}
		}
	}
	memo, remembered := l.page(key, validity)
	switch {
	case remembered:
		set := new(imap.SeqSet)
		if before == 0 {
			set.AddRange(memo.floor, 0)
		} else {
			set.AddRange(memo.floor, before-1)
			set.AddNum(0)
		}
		fetched, err := fetchRows(c.UidFetch, set, items, validity)
		if err != nil {
			return Page{}, err
		}
		keep(fetched, memo.floor, before)
		floor, beyond = memo.floor, memo.more
	case selected && before == 0:
		// Sequence numbers count the messages in UID order, and the server
		// reports no removal while it answers a FETCH, so the last ones are
		// the newest rows. A mailbox that has stayed selected is not listed
		// this way: go-imap v1 does not lower its count when a message goes.
		count := box.Messages
		low := uint32(1)
		if span := uint32(limit + pageSlack); count > span {
			low = count - span + 1
		}
		beyond = low > 1
		if count > 0 {
			set := new(imap.SeqSet)
			set.AddRange(low, 0)
			if rows, err = fetchRows(c.Fetch, set, items, validity); err != nil {
				return Page{}, err
			}
		}
		for _, row := range rows {
			if floor == 0 || row.UID < floor {
				floor = row.UID
			}
		}
	}
	if len(rows) <= limit && beyond {
		// Nothing remembered, or the messages remembered below the page are
		// gone: find the next UIDs down and fetch the rows still missing. A
		// page that is exactly full finds out here whether anything older is
		// left, which what it remembered no longer says.
		uids, more, err := newestUIDsBelow(c, box, floor, limit+pageSlack-len(rows))
		if err != nil {
			return Page{}, err
		}
		beyond = more
		if len(uids) > 0 {
			missing := uids[:min(len(uids), limit-len(rows))]
			if len(missing) > 0 {
				set := new(imap.SeqSet)
				set.AddNum(missing...)
				if before != 0 {
					set.AddNum(0)
				}
				fetched, err := fetchRows(c.UidFetch, set, items, validity)
				if err != nil {
					return Page{}, err
				}
				keep(fetched, 0, floor)
			}
			floor, spare = uids[len(uids)-1], len(uids)-len(missing)
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].UID > rows[j].UID })
	if len(rows) > limit+pageSlack {
		// New mail pushed the remembered rows down: keep the slack, drop the rest.
		floor, beyond = rows[limit+pageSlack-1].UID, true
	}
	if len(rows) == 0 {
		floor = 0 // nothing to remember
	}
	l.rememberPage(key, pageMemo{validity: validity, floor: floor, more: beyond})

	page := Page{Validity: validity}
	switch {
	case before == 0:
		if len(rows) > 0 {
			page.Total = int(rows[0].seq)
		}
		l.rememberTotal(folder, validity, page.Total)
	case newest.seq != 0:
		page.Total = int(newest.seq)
		l.rememberTotal(folder, validity, page.Total)
	default:
		if total, known := l.total(folder, validity); known {
			page.Total = total
		} else {
			page.Total = int(box.Messages)
		}
	}
	older := len(rows) > limit || spare > 0 || beyond
	rows = rows[:min(len(rows), limit)]
	for _, row := range rows {
		page.Messages = append(page.Messages, row.Message)
	}
	if older && len(rows) > 0 {
		page.NextBefore = rows[len(rows)-1].UID
	}
	return page, nil
}

// newestUIDsBelow returns, newest first, up to want UIDs below top (zero: no
// upper bound), and whether older messages exist beyond them. It searches a
// window of UIDs under top and widens it downward until the window holds more
// than want messages or reaches the start of the mailbox.
func newestUIDsBelow(c *client.Client, box *imap.MailboxStatus, top uint32, want int) (uids []uint32, more bool, err error) {
	if top == 1 {
		return nil, false, nil
	}
	edge, high := top, top-1 // high is inclusive; zero stands for "*"
	if top == 0 {
		edge, high = box.UidNext, 0
	}
	if edge == 0 {
		// The server did not say where its UIDs end: ask for all of them.
		edge = 1
	}
	// The first window is sized to hold windowMargin times the wanted rows if
	// messages are spread evenly over the UIDs handed out so far. A mailbox
	// with no more messages than that is asked for all of them at once: its
	// UIDs can run into the tens of thousands with nothing left in it.
	span := uint64(windowMargin * want)
	switch {
	case uint64(box.Messages) <= span:
		span = uint64(edge)
	case box.UidNext > box.Messages:
		span = span * uint64(box.UidNext) / uint64(box.Messages)
	}
	for {
		low := uint32(1)
		if uint64(edge) > span {
			low = edge - uint32(span)
		}
		window := new(imap.SeqSet)
		window.AddRange(low, high)
		criteria := imap.NewSearchCriteria()
		criteria.Uid = window
		found, err := c.UidSearch(criteria)
		if err != nil {
			return nil, false, err
		}
		for _, uid := range found {
			if uid >= low && (high == 0 || uid <= high) {
				uids = append(uids, uid)
			}
		}
		if len(uids) > want || low == 1 {
			break
		}
		edge, high = low, low-1
		span *= 8
	}
	sort.Slice(uids, func(i, j int) bool { return uids[i] > uids[j] })
	if len(uids) > want {
		return uids[:want], true, nil
	}
	return uids, false, nil
}
