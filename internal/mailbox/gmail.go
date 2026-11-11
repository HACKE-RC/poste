package mailbox

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
)

const maxMessage = 25 << 20

var ErrMailboxChanged = errors.New("mailbox changed; return to the first page")

var ErrAuthentication = errors.New("mail sign-in needs attention")

// defaultAbandonGrace is how long an abandoned command may still finish by
// itself. Cutting it off closes the connection, and the next request then pays
// a TLS handshake and LOGIN, measured at 1.2 to 2.6 seconds against Gmail. An
// ordinary search finishes sooner than that, so cutting it off would make the
// next request slower; waiting as long as a reconnect costs before cutting
// off bounds the delay at twice the better choice.
const defaultAbandonGrace = 3 * time.Second

type Gmail struct {
	Email, Password string
	dialTLS         func(string) (net.Conn, error)
	abandonGrace    time.Duration // defaultAbandonGrace when zero

	// Three sessions, each opened on first use. Gmail answers a command about
	// a third of a second after it is sent and go-imap v1 runs one command at
	// a time per connection, so work that must not wait for other work has
	// its own: listings and mail actions, message bodies, and housekeeping
	// (speculative pages, unread totals).
	mu, readerMu, backgroundMu             sync.Mutex
	client, readerClient, backgroundClient *client.Client
	conn, readerConn, backgroundConn       net.Conn
	readerOpen                             atomic.Bool // the reader session is signed in
	readerOpening                          atomic.Bool // openReaderSoon is signing it in

	listings gmailListings

	folderMu sync.Mutex
	drafts   string // the Drafts mailbox as of the last folder listing
}

// cutoff closes the connection of a command that was abandoned and is still
// running once the grace period is over.
type cutoff struct {
	mu    sync.Mutex
	ended bool // the command returned
	cut   bool // its connection was closed under it
	timer *time.Timer
}

// abandoned starts the grace period; it runs when the command's context ends.
func (c *cutoff) abandoned(conn net.Conn, grace time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ended {
		return
	}
	c.timer = time.AfterFunc(grace, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if !c.ended {
			c.cut = true
			_ = conn.Close()
		}
	})
}

// end reports whether the command was cut off before it returned.
func (c *cutoff) end() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ended = true
	if c.timer != nil {
		c.timer.Stop()
	}
	return c.cut
}

func (g *Gmail) connectLocked(slot **client.Client, connection *net.Conn) (*client.Client, error) {
	if *slot != nil && (*slot).State() != imap.LogoutState {
		select {
		case <-(*slot).LoggedOut():
			// A failed reader can stop without changing the protocol state.
		default:
			return *slot, nil
		}
	}
	if *slot != nil {
		_ = (*slot).Terminate()
		*slot = nil
		*connection = nil
	}
	conn, err := g.dial("imap.gmail.com:993", "imap.gmail.com")
	if err != nil {
		return nil, fmt.Errorf("connect to Gmail: %w", err)
	}
	_ = conn.SetDeadline(time.Now().Add(45 * time.Second))
	c, err := client.New(conn)
	if err != nil {
		conn.Close()
		return nil, err
	}
	c.Timeout = 30 * time.Second
	c.ErrorLog = log.New(io.Discard, "", 0)
	if err = c.Login(g.Email, g.Password); err != nil {
		c.Terminate()
		return nil, loginFailure(err)
	}
	*slot = c
	*connection = conn
	return c, nil
}

// withClient serializes IMAP commands on one authenticated connection. The
// go-imap v1 client is not safe for concurrent commands; keeping one session
// avoids a TLS handshake and LOGIN for every message while preserving that
// constraint. Any failed command drops the session so the next action gets a
// clean connection.
func (g *Gmail) withClient(run func(*client.Client) error) error {
	return g.withSession(context.Background(), &g.mu, &g.client, &g.conn, run)
}

// Message bodies have their own read-only connection. Opening a message then
// never waits for a listing, a mail action or a draft save, and a listing in
// another mailbox does not make the next read select its mailbox again.
//
// Signing that session in takes more than a second, sometimes several. Until
// it is signed in, a read goes to the listing session when that one is open
// and idle at this moment, and the reader is opened meanwhile.
func (g *Gmail) withReader(ctx context.Context, run func(*client.Client) error) error {
	if !g.readerOpen.Load() && g.mu.TryLock() {
		if g.client != nil {
			defer g.mu.Unlock()
			g.openReaderSoon()
			return g.runSession(ctx, &g.client, &g.conn, run)
		}
		g.mu.Unlock()
	}
	return g.withSession(ctx, &g.readerMu, &g.readerClient, &g.readerConn, run)
}

// openReaderSoon signs the reader session in, in the background, with the
// Inbox selected. If that fails, the read that next needs the session opens
// it and reports the failure.
func (g *Gmail) openReaderSoon() {
	if g.readerOpen.Load() || !g.readerOpening.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer g.readerOpening.Store(false)
		_ = g.withSession(context.Background(), &g.readerMu, &g.readerClient, &g.readerConn, selectInbox)
	}()
}

func selectInbox(c *client.Client) error {
	_, err := selectMailbox(c, "INBOX", true)
	return err
}

// Housekeeping has its own read-only connection too: speculative page warming
// and unread totals. A slow Gmail SEARCH/FETCH can then never sit ahead of
// what the reader asked for.
func (g *Gmail) withBackgroundClient(run func(*client.Client) error) error {
	return g.withSession(context.Background(), &g.backgroundMu, &g.backgroundClient, &g.backgroundConn, run)
}

// Warm signs the housekeeping session in, in the background, with the Inbox
// selected. Started while the account's first command is still signing in, it
// is ready for the refresh that follows instead of adding its own sign-in to
// the wait. If it fails, the first refresh opens the session and reports why.
func (g *Gmail) Warm() {
	go func() { _ = g.withBackgroundClient(selectInbox) }()
}

// withSession runs one command sequence on a session. A ctx that ends while
// the request still waits for the session keeps it from starting. go-imap v1
// cannot cancel a command already in flight, so one still running a grace
// period after ctx ended has its connection closed: the blocked command fails
// and the session is dropped, as after any other failure, for the next request
// to reconnect. A command that finishes within the grace period returns its
// result and keeps the session.
func (g *Gmail) withSession(ctx context.Context, mu *sync.Mutex, slot **client.Client, connection *net.Conn, run func(*client.Client) error) error {
	mu.Lock()
	defer mu.Unlock()
	return g.runSession(ctx, slot, connection, run)
}

// runSession is withSession for a caller that already holds the session.
func (g *Gmail) runSession(ctx context.Context, slot **client.Client, connection *net.Conn, run func(*client.Client) error) error {
	if slot == &g.readerClient {
		defer func() { g.readerOpen.Store(g.readerClient != nil) }()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	c, err := g.connectLocked(slot, connection)
	if err != nil {
		return err
	}
	if ctx.Done() == nil {
		err = run(c)
	} else {
		conn, grace := *connection, g.abandonGrace
		if grace == 0 {
			grace = defaultAbandonGrace
		}
		var limit cutoff
		stop := context.AfterFunc(ctx, func() { limit.abandoned(conn, grace) })
		err = run(c)
		stop()
		if limit.end() {
			err = ctx.Err()
		}
	}
	if err == nil {
		// go-imap v1 leaves the last command's socket deadline armed. Clear it
		// while the session is unused; the next command sets its own deadline.
		err = (*connection).SetDeadline(time.Time{})
	}
	if err != nil {
		_ = c.Terminate()
		if *slot == c {
			*slot = nil
			*connection = nil
		}
	}
	return err
}

func (g *Gmail) Close() {
	g.closeSession(&g.mu, &g.client, &g.conn)
	g.closeSession(&g.readerMu, &g.readerClient, &g.readerConn)
	g.closeSession(&g.backgroundMu, &g.backgroundClient, &g.backgroundConn)
}

func (g *Gmail) closeSession(mu *sync.Mutex, slot **client.Client, connection *net.Conn) {
	mu.Lock()
	defer mu.Unlock()
	if *slot != nil {
		_ = (*slot).Terminate()
		*slot = nil
		*connection = nil
	}
	if slot == &g.readerClient {
		g.readerOpen.Store(false)
	}
}

// WaitForMailboxUpdate uses IMAP IDLE and returns after Gmail reports a change
// or maxWait elapses. The caller should refresh the cache after either event.
func (g *Gmail) WaitForMailboxUpdate(ctx context.Context, folder string, maxWait time.Duration) error {
	if maxWait <= 0 {
		maxWait = 20 * time.Minute
	}
	return g.withClient(func(c *client.Client) error {
		if _, err := selectMailbox(c, folder, true); err != nil {
			return err
		}
		// IDLE intentionally waits longer than an ordinary command. Keep its
		// socket deadline beyond the watch window, then restore normal limits.
		commandTimeout := c.Timeout
		stopTimeout := commandTimeout
		if stopTimeout <= 0 {
			stopTimeout = 30 * time.Second
		}
		c.Timeout = maxWait + stopTimeout
		defer func() { c.Timeout = commandTimeout }()
		updates := make(chan client.Update, 64)
		c.Updates = updates
		defer func() { c.Updates = nil }()
		stop := make(chan struct{})
		done := make(chan error, 1)
		go func() { done <- c.Idle(stop, nil) }()
		timer := time.NewTimer(maxWait)
		defer timer.Stop()
		var reason error
		select {
		case <-updates:
		case reason = <-done:
			return reason
		case <-timer.C:
		case <-ctx.Done():
			reason = ctx.Err()
		}
		close(stop)
		// A broken peer may never acknowledge DONE. Bound cancellation without
		// changing Client.Timeout concurrently with the IDLE goroutine.
		stopTimer := time.NewTimer(stopTimeout)
		defer stopTimer.Stop()
		for {
			select {
			case err := <-done:
				if reason != nil {
					return reason
				}
				return err
			case <-updates:
			case <-stopTimer.C:
				_ = c.Terminate()
			}
		}
	})
}

var gmailSystemNames = map[FolderRole]string{
	FolderInbox:     "Inbox",
	FolderAll:       "All mail",
	FolderSent:      "Sent",
	FolderDrafts:    "Drafts",
	FolderTrash:     "Trash",
	FolderSpam:      "Spam",
	FolderStarred:   "Starred",
	FolderImportant: "Important",
}

// gmailRole reads a LIST entry's special-use attributes. A \Noselect entry is
// a hierarchy container, not a mailbox. An extended LIST, such as the one
// that returns STATUS, marks the same container \NonExistent instead.
func gmailRole(info *imap.MailboxInfo) (role FolderRole, selectable bool) {
	role, selectable = FolderLabel, true
	if strings.EqualFold(info.Name, "INBOX") {
		role = FolderInbox
	}
	for _, a := range info.Attributes {
		switch strings.ToLower(a) {
		case `\noselect`, `\nonexistent`:
			selectable = false
		case `\all`:
			role = FolderAll
		case `\sent`:
			role = FolderSent
		case `\drafts`:
			role = FolderDrafts
		case `\trash`:
			role = FolderTrash
		case `\junk`:
			role = FolderSpam
		case `\important`:
			role = FolderImportant
		case `\flagged`:
			role = FolderStarred
		}
	}
	return role, selectable
}

func (g *Gmail) Folders() ([]Folder, error) {
	var folders []Folder
	err := g.withClient(func(c *client.Client) error {
		var err error
		folders, err = listFolders(c)
		return err
	})
	if err != nil {
		return nil, err
	}
	drafts := ""
	for _, folder := range folders {
		if folder.Role == FolderDrafts {
			drafts = folder.Path
		}
	}
	g.folderMu.Lock()
	g.drafts = drafts
	g.folderMu.Unlock()
	return folders, nil
}

// listFolders returns the selectable mailboxes in display order.
func listFolders(c *client.Client) ([]Folder, error) {
	var folders []Folder
	ch := make(chan *imap.MailboxInfo, 32)
	done := make(chan error, 1)
	go func() { done <- c.List("", "*", ch) }()
	for info := range ch {
		role, selectable := gmailRole(info)
		if !selectable {
			continue
		}
		name, system := gmailSystemNames[role]
		if !system {
			name = info.Name
		}
		folders = append(folders, Folder{Name: Clean(name), Path: info.Name, Role: role})
	}
	if err := <-done; err != nil {
		return nil, err
	}
	rank := map[FolderRole]int{FolderInbox: 0, FolderStarred: 1, FolderSent: 2, FolderDrafts: 3, FolderAll: 4, FolderImportant: 5, FolderLabel: 5, FolderSpam: 6, FolderTrash: 7}
	sort.SliceStable(folders, func(i, j int) bool { return rank[folders[i].Role] < rank[folders[j].Role] })
	return folders, nil
}

func (g *Gmail) List(folder, query string, limit int) (Page, error) {
	return g.ListPage(context.Background(), folder, query, 0, 0, limit)
}

func (g *Gmail) ListPage(ctx context.Context, folder, query string, before, validity uint32, limit int) (Page, error) {
	return g.listPage(func(run func(*client.Client) error) error {
		return g.withSession(ctx, &g.mu, &g.client, &g.conn, run)
	}, folder, query, before, validity, limit)
}

func (g *Gmail) ListPageBackground(ctx context.Context, folder, query string, before, validity uint32, limit int) (Page, error) {
	return g.listPage(func(run func(*client.Client) error) error {
		return g.withSession(ctx, &g.backgroundMu, &g.backgroundClient, &g.backgroundConn, run)
	}, folder, query, before, validity, limit)
}

func (g *Gmail) listPage(run func(func(*client.Client) error) error, folder, query string, before, validity uint32, limit int) (Page, error) {
	if limit < 1 {
		return Page{}, fmt.Errorf("page size must be positive")
	}
	var page Page
	err := run(func(c *client.Client) error {
		box, err := selectMailbox(c, folder, true)
		if err != nil {
			return err
		}
		if before != 0 && box.UidValidity != validity {
			return ErrMailboxChanged
		}
		if strings.TrimSpace(query) == "" {
			page, err = g.listings.listPlain(c, box, folder, before, limit)
			return err
		}
		uids, err := searchUIDs(c, query)
		if err != nil {
			return err
		}
		page = Page{Total: len(uids), Validity: box.UidValidity}
		uids, page.NextBefore = newestUIDs(uids, before, limit)
		if len(uids) == 0 {
			return nil
		}
		set := new(imap.SeqSet)
		set.AddNum(uids...)
		items, err := fetchMetadata(c)
		if err != nil {
			return err
		}
		return uidFetch(c, set, items, func(raw *imap.Message) {
			if raw.Envelope != nil {
				page.Messages = append(page.Messages, envelope(raw, box.UidValidity))
			}
		})
	})
	if err != nil {
		return Page{}, err
	}
	sort.Slice(page.Messages, func(i, j int) bool { return page.Messages[i].UID > page.Messages[j].UID })
	return page, nil
}

// newestUIDs keeps, in ascending order, the limit highest UIDs below before
// (zero means unbounded) and returns the cursor for the page preceding them.
func newestUIDs(uids []uint32, before uint32, limit int) ([]uint32, uint32) {
	kept := uids[:0]
	for _, uid := range uids {
		if before == 0 || uid < before {
			kept = append(kept, uid)
		}
	}
	sort.Slice(kept, func(i, j int) bool { return kept[i] < kept[j] })
	if len(kept) <= limit {
		return kept, 0
	}
	kept = kept[len(kept)-limit:]
	return kept, kept[0]
}

// uidFetch hands every fetched message to each. go-imap delivers them on a
// channel while the command is still running, so the reply is drained here.
func uidFetch(c *client.Client, set *imap.SeqSet, items []imap.FetchItem, each func(*imap.Message)) error {
	ch := make(chan *imap.Message, 32)
	done := make(chan error, 1)
	go func() { done <- c.UidFetch(set, items, ch) }()
	for raw := range ch {
		each(raw)
	}
	return <-done
}

func envelope(raw *imap.Message, validity uint32) Message {
	e := raw.Envelope
	m := Message{UID: raw.Uid, Validity: validity, Subject: Clean(e.Subject), Date: e.Date, MessageID: e.MessageId, Unread: true, Size: raw.Size}
	m.ThreadID = extensionID(raw.Items["X-GM-THRID"])
	m.GmailID = extensionID(raw.Items["X-GM-MSGID"])
	m.InReplyTo = Clean(e.InReplyTo)
	var cc []string
	for _, a := range e.Cc {
		cc = append(cc, a.Address())
	}
	m.CC = strings.Join(cc, ", ")
	if m.Subject == "" {
		m.Subject = "(no subject)"
	}
	if len(e.From) > 0 {
		m.Address = e.From[0].Address()
		m.From = Clean(e.From[0].PersonalName)
		if m.From == "" {
			m.From = Clean(m.Address)
		}
	}
	if len(e.ReplyTo) > 0 {
		m.ReplyTo = e.ReplyTo[0].Address()
	}
	for _, a := range e.To {
		if m.To != "" {
			m.To += ", "
		}
		m.To += Clean(a.Address())
	}
	for _, f := range raw.Flags {
		if f == imap.SeenFlag {
			m.Unread = false
		}
		if f == imap.FlaggedFlag {
			m.Starred = true
		}
		if f == imap.DraftFlag {
			m.IsDraft = true
		}
	}
	return m
}

func selectMailbox(c *client.Client, folder string, readonly bool) (*imap.MailboxStatus, error) {
	box := c.Mailbox()
	if box == nil || box.Name != folder || (!readonly && box.ReadOnly) {
		var err error
		box, err = c.Select(folder, readonly)
		if err != nil {
			return nil, err
		}
	}
	return box, nil
}

func selectMessage(c *client.Client, folder string, msg Message, readonly bool) error {
	box, err := selectMailbox(c, folder, readonly)
	if err != nil {
		return err
	}
	if box.UidValidity != msg.Validity {
		return ErrMailboxChanged
	}
	return nil
}

func uidSet(uid uint32) *imap.SeqSet {
	s := new(imap.SeqSet)
	s.AddNum(uid)
	return s
}

func (g *Gmail) Flag(folder string, msg Message, flag Flag, value bool) error {
	if flag != FlagSeen && flag != FlagStarred {
		return fmt.Errorf("unsupported flag")
	}
	return g.withClient(func(c *client.Client) error {
		if err := selectMessage(c, folder, msg, false); err != nil {
			return err
		}
		return storeFlag(c, msg.UID, flag, value)
	})
}

func (g *Gmail) Move(folder string, msg Message, destination string) error {
	if folder == destination {
		return fmt.Errorf("message is already in that mailbox")
	}
	return g.withClient(func(c *client.Client) error {
		if err := selectMessage(c, folder, msg, false); err != nil {
			return err
		}
		return safeMove(c, msg.UID, destination)
	})
}

func (g *Gmail) dial(addr, host string) (net.Conn, error) {
	if g.dialTLS != nil {
		return g.dialTLS(addr)
	}
	return tls.DialWithDialer(&net.Dialer{Timeout: 15 * time.Second}, "tcp", addr, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
}

// go-imap exposes rejected LOGIN replies as plain errors. Only recognized
// credential rejections should route a returning user back to the setup form.
func loginFailure(err error) error {
	retry := errors.New("could not connect to Gmail; try again")
	var networkErr net.Error
	if errors.As(err, &networkErr) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return retry
	}
	message := strings.ToLower(err.Error())
	for _, reason := range []string{"invalid credentials", "authentication failed", "authenticationfailed", "password", "web login required", "log in via your web browser", "account is disabled"} {
		if strings.Contains(message, reason) {
			return fmt.Errorf("%w. Check your app password at myaccount.google.com/apppasswords", ErrAuthentication)
		}
	}
	return retry
}
