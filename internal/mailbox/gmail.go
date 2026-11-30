package mailbox

import (
	"bytes"
	"context"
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
	"github.com/emersion/go-imap/commands"
	"github.com/emersion/go-imap/responses"
	"golang.org/x/oauth2"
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

// Gmail is an IMAP account. Server names where its mail lives; left empty it
// is Gmail, whose extensions (labels, conversations, X-GM-RAW search) are used
// whenever a server announces X-GM-EXT-1, and plain IMAP is used otherwise.
type Gmail struct {
	Email         string
	Password      string `json:"-"`
	IMAPUser      string // login for IMAP; defaults to Email
	SMTPUser      string // login for SMTP; defaults to IMAPUser (then Email)
	SMTPPassword  string `json:"-"` // password for SMTP; defaults to Password
	Server        Server
	TokenSource   oauth2.TokenSource // OAuth access tokens; nil uses the account's password
	OAuthProvider string             // "fastmail" uses OAUTHBEARER; empty/"google" uses Gmail XOAUTH2
	dialTLS       func(string) (net.Conn, error)
	abandonGrace  time.Duration // defaultAbandonGrace when zero

	// Three sessions. Gmail answers a command about a third of a second
	// after it is sent and go-imap v1 runs one command at a time per
	// connection, so work that must not wait for other work has its own:
	// listings and mail actions; message bodies; and housekeeping
	// (speculative pages, unread totals).
	//
	// Signing one in takes more than a second, and of two sign-ins to one
	// account that overlapped, one was often answered only after five to
	// ten seconds. So loginMu lets one sign in at a time, and a request for
	// the reader or the housekeeping session never has to wait for that
	// session's sign-in alone: see withLane.
	listing, reader, background gmailSession
	loginMu                     sync.Mutex
	closed                      atomic.Bool
	laneWakeOnce                sync.Once
	laneWake                    chan struct{}

	listings gmailListings

	folderMu sync.Mutex
	drafts   string // the Drafts mailbox as of the last folder listing
	sent     string // the Sent mailbox as of the last folder listing
}

func (g *Gmail) imapUsername() string {
	if g.IMAPUser != "" {
		return g.IMAPUser
	}
	return g.Email
}

func (g *Gmail) smtpUsername() string {
	if g.SMTPUser != "" {
		return g.SMTPUser
	}
	return g.imapUsername()
}

func (g *Gmail) smtpPassword() string {
	if g.SMTPPassword != "" {
		return g.SMTPPassword
	}
	return g.Password
}

// gmailSession is one authenticated connection, running one command at a time.
type gmailSession struct {
	mu      sync.Mutex
	client  *client.Client
	conn    net.Conn
	open    atomic.Bool // signed in; read without mu to choose a session
	opening atomic.Bool // openSoon is signing it in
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

// connectLocked returns s's client, signing in first when s has none that is
// still alive. The caller holds s.mu.
func (g *Gmail) connectLocked(s *gmailSession) (*client.Client, error) {
	if s.client != nil && s.client.State() != imap.LogoutState {
		select {
		case <-s.client.LoggedOut():
			// A failed reader can stop without changing the protocol state.
		default:
			return s.client, nil
		}
	}
	if s.client != nil {
		_ = s.client.Terminate()
		s.client, s.conn = nil, nil
	}
	if g.closed.Load() {
		// A request that outlasted Close must not leave a connection behind.
		return nil, errClosed
	}
	g.loginMu.Lock()
	defer g.loginMu.Unlock()
	c, conn, err := g.openIMAP()
	if err != nil {
		return nil, err
	}
	c.Timeout = 30 * time.Second
	c.ErrorLog = log.New(io.Discard, "", 0)
	if g.TokenSource != nil {
		err = g.signInOAuth(c, conn)
	} else if err = signIn(c, g.imapUsername(), g.Password); err != nil {
		err = loginFailure(g.server(), err)
	}
	if err != nil {
		c.Terminate()
		return nil, err
	}
	s.client, s.conn = c, conn
	return c, nil
}

// signIn is the client's Login, except that it keeps the capabilities a
// server announces while signing the user in. go-imap v1 forgets them unless
// they come as a response code, and asks for them with a command of its own
// the first time one matters. Gmail announces them in an untagged response,
// so every new session spent a third of a second on that command: the first
// page after launch waited for it.
func signIn(c *client.Client, user, password string) error {
	announced := false
	status, err := c.Execute(&commands.Login{Username: user, Password: password}, responses.HandlerFunc(func(resp imap.Resp) error {
		if name, _, ok := imap.ParseNamedResp(resp); ok && name == "CAPABILITY" {
			announced = true
		}
		// The client records what it is told; this only notes that it was.
		return responses.ErrUnhandled
	}))
	if err != nil {
		return err
	}
	if err = status.Err(); err != nil {
		return err
	}
	c.SetState(imap.AuthenticatedState, nil)
	if !announced {
		// What the server offered before the sign-in no longer holds.
		_, err = c.Capability()
	}
	return err
}

// greeted hands the client a greeting that names a capability list when the
// server's brought none. go-imap v1 asks for the list as soon as it has the
// greeting, only to learn whether it may send literals without waiting.
// Gmail's greeting brings none, so every sign-in began with a round trip for
// a list that the sign-in itself replaces (see signIn). The bare IMAP4rev1
// put in its place promises nothing a server lacks.
type greeted struct {
	net.Conn
	greeting []byte // what of the greeting line the client has yet to read
	done     bool
}

func (g *greeted) Read(p []byte) (int, error) {
	const maxGreeting = 64 << 10
	for !g.done {
		var chunk [512]byte
		n, err := g.Conn.Read(chunk[:])
		g.greeting = append(g.greeting, chunk[:n]...)
		if !bytes.Contains(g.greeting, []byte("\r\n")) && len(g.greeting) < maxGreeting && err == nil {
			continue
		}
		g.done = true
		const plain = "* OK "
		if bytes.HasPrefix(g.greeting, []byte(plain)) && !bytes.HasPrefix(g.greeting, []byte(plain+"[")) {
			g.greeting = append([]byte(plain+"[CAPABILITY IMAP4rev1] "), g.greeting[len(plain):]...)
		}
		if len(g.greeting) == 0 {
			g.greeting = nil
			return 0, err
		}
	}
	if len(g.greeting) > 0 {
		n := copy(p, g.greeting)
		g.greeting = g.greeting[n:]
		if len(g.greeting) == 0 {
			g.greeting = nil
		}
		return n, nil
	}
	return g.Conn.Read(p)
}

// withClient serializes IMAP commands on one authenticated connection. The
// go-imap v1 client is not safe for concurrent commands; keeping one session
// avoids a TLS handshake and LOGIN for every message while preserving that
// constraint. Any failed command drops the session so the next action gets a
// clean connection.
func (g *Gmail) withClient(run func(*client.Client) error) error {
	return g.withSession(context.Background(), &g.listing, run)
}

// Message bodies have their own read-only connection. Opening a message then
// never waits for a listing, a mail action or a draft save, and a listing in
// another mailbox does not make the next read select its mailbox again.
func (g *Gmail) withReader(ctx context.Context, run func(*client.Client) error) error {
	return g.withLane(ctx, &g.reader, run)
}

// Housekeeping has its own read-only connection too: speculative page warming
// and unread totals. A slow Gmail SEARCH/FETCH can then never sit ahead of
// what the reader asked for.
func (g *Gmail) withBackground(ctx context.Context, run func(*client.Client) error) error {
	return g.withLane(ctx, &g.background, run)
}

func (g *Gmail) laneWakeChan() chan struct{} {
	g.laneWakeOnce.Do(func() {
		g.laneWake = make(chan struct{}, 1)
	})
	return g.laneWake
}

func (g *Gmail) wakeLanes() {
	select {
	case g.laneWakeChan() <- struct{}{}:
	default:
	}
}

// withLane runs a request on lane, the reader or the housekeeping session.
// Until lane is signed in, the request starts that sign-in and runs on
// whichever is free first: lane, or the listing session. The first message and
// the first refresh after connecting therefore wait for no second sign-in
// while the listing session is idle, and for no more than one when it is not.
func (g *Gmail) withLane(ctx context.Context, lane *gmailSession, run func(*client.Client) error) error {
	wake := g.laneWakeChan()
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for started := false; !lane.open.Load() && ctx.Err() == nil; started = true {
		if g.listing.mu.TryLock() {
			if g.listing.client == nil {
				// Nothing is signed in yet; lane may as well be the first.
				g.listing.mu.Unlock()
				break
			}
			defer func() {
				g.listing.mu.Unlock()
				g.wakeLanes()
			}()
			g.openSoon(lane)
			return g.runSession(ctx, &g.listing, run)
		}
		if !lane.opening.Load() {
			if started {
				// Its sign-in failed. Signing in for this request reports why.
				break
			}
			g.openSoon(lane)
		}
		if timer == nil {
			timer = time.NewTimer(15 * time.Millisecond)
		} else {
			timer.Reset(15 * time.Millisecond)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wake:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		case <-timer.C:
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return g.withSession(ctx, lane, run)
}

// openSoon signs s in, in the background. If that fails, the request that
// next needs s signs it in and reports the failure.
func (g *Gmail) openSoon(s *gmailSession) {
	if s.open.Load() || !s.opening.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer g.wakeLanes()
		s.mu.Lock()
		defer s.mu.Unlock()
		defer s.opening.Store(false)
		if g.closed.Load() {
			// A request may have signed s in while this waited for it.
			g.dropLocked(s)
			return
		}
		_ = g.runSession(context.Background(), s, func(c *client.Client) error {
			if s != &g.reader {
				// A listing selects its mailbox itself, and learns from
				// doing so where the newest rows are.
				return nil
			}
			// The first message is most often opened from the Inbox.
			_, err := selectMailbox(c, "INBOX", true)
			return err
		})
		if g.closed.Load() {
			// Close did not wait for this sign-in; nothing may outlive it.
			g.dropLocked(s)
		}
	}()
}

// dropLocked ends s's connection. The caller holds s.mu.
func (g *Gmail) dropLocked(s *gmailSession) {
	if s.client != nil {
		_ = s.client.Terminate()
		s.client, s.conn = nil, nil
	}
	s.open.Store(false)
}

// withSession runs one command sequence on a session. A ctx that ends while
// the request still waits for the session keeps it from starting. go-imap v1
// cannot cancel a command already in flight, so one still running a grace
// period after ctx ended has its connection closed: the blocked command fails
// and the session is dropped, as after any other failure, for the next request
// to reconnect. A command that finishes within the grace period returns its
// result and keeps the session.
func (g *Gmail) withSession(ctx context.Context, s *gmailSession, run func(*client.Client) error) error {
	s.mu.Lock()
	defer func() {
		s.mu.Unlock()
		if s == &g.listing {
			g.wakeLanes()
		}
	}()
	return g.runSession(ctx, s, run)
}

// runSession is withSession for a caller that already holds s.mu.
func (g *Gmail) runSession(ctx context.Context, s *gmailSession, run func(*client.Client) error) error {
	defer func() { s.open.Store(s.client != nil) }()
	if err := ctx.Err(); err != nil {
		return err
	}
	c, err := g.connectLocked(s)
	if err != nil {
		return err
	}
	if ctx.Done() == nil {
		err = run(c)
	} else {
		conn, grace := s.conn, g.abandonGrace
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
		err = s.conn.SetDeadline(time.Time{})
	}
	if err != nil {
		_ = c.Terminate()
		if s.client == c {
			s.client, s.conn = nil, nil
		}
	}
	return err
}

var errClosed = errors.New("this mail account has been closed")

// Close ends the account's sessions for good: a request made afterwards
// fails instead of signing in again. It waits for a command in progress, but
// not for a session that is still signing in in the background, which can
// take as long as its timeouts: that sign-in closes its own connection.
func (g *Gmail) Close() {
	g.closed.Store(true)
	for _, s := range []*gmailSession{&g.listing, &g.reader, &g.background} {
		if !s.mu.TryLock() {
			if s.opening.Load() {
				continue
			}
			s.mu.Lock()
		}
		g.dropLocked(s)
		s.mu.Unlock()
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
		case `\all`, `\archive`:
			// Gmail's All Mail, and Archive on other servers, take what e archives.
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
	g.rememberFolders(folders)
	return folders, nil
}

func (g *Gmail) rememberFolders(folders []Folder) {
	var drafts, sent string
	for _, folder := range folders {
		switch folder.Role {
		case FolderDrafts:
			drafts = folder.Path
		case FolderSent:
			sent = folder.Path
		}
	}
	g.folderMu.Lock()
	g.drafts = drafts
	g.sent = sent
	g.folderMu.Unlock()
}

// SeedFolders restores saved folder roles without contacting the provider.
func (g *Gmail) SeedFolders(folders []Folder) {
	g.rememberFolders(folders)
}

// Resume signs in without listing the folders: that command takes Gmail a
// third of a second, and a saved account has mail to refresh first.
func (g *Gmail) Resume(folders []Folder) error {
	g.rememberFolders(folders)
	return g.withClient(func(*client.Client) error { return nil })
}

// listFolders returns the selectable mailboxes in display order.
func listFolders(c *client.Client) ([]Folder, error) {
	gmail, err := c.Support("X-GM-EXT-1")
	if err != nil {
		return nil, err
	}
	var infos []*imap.MailboxInfo
	ch := make(chan *imap.MailboxInfo, 32)
	done := make(chan error, 1)
	go func() { done <- c.List("", "*", ch) }()
	for info := range ch {
		infos = append(infos, info)
	}
	if err := <-done; err != nil {
		return nil, err
	}
	return mailboxFolders(infos, gmail), nil
}

// mailboxFolders gives the selectable mailboxes LIST named their roles,
// names and display order.
func mailboxFolders(infos []*imap.MailboxInfo, gmail bool) []Folder {
	var folders []Folder
	var allMail []int // mailboxes another server announced as \All
	for _, info := range infos {
		role, selectable := gmailRole(info)
		if !selectable {
			continue
		}
		if !gmail && role == FolderLabel {
			// Only Gmail's mailboxes are labels; elsewhere a message is in
			// exactly one folder.
			role = FolderRegular
		}
		name, system := gmailSystemNames[role]
		if !system {
			name = info.Name
		}
		if !gmail && role == FolderAll {
			name = "Archive"
			if hasAttribute(info, `\All`) {
				allMail = append(allMail, len(folders))
			}
		}
		folders = append(folders, Folder{Name: Clean(name), Path: info.Name, Role: role})
	}
	rank := map[FolderRole]int{FolderInbox: 0, FolderStarred: 1, FolderSent: 2, FolderDrafts: 3, FolderAll: 4, FolderAggregate: 5, FolderImportant: 6, FolderLabel: 6, FolderRegular: 6, FolderSpam: 7, FolderTrash: 8}
	if gmail {
		sort.SliceStable(folders, func(i, j int) bool { return rank[folders[i].Role] < rank[folders[j].Role] })
		return folders
	}
	// Proton Mail Bridge announces Archive (\Archive) and All Mail (\All).
	// All Mail holds every message and refuses moves, so only Archive takes
	// what e archives, and All Mail is where to search everything.
	archives := 0
	for _, f := range folders {
		if f.Role == FolderAll {
			archives++
		}
	}
	if archives > len(allMail) {
		for _, i := range allMail {
			folders[i].Role, folders[i].Name = FolderAggregate, gmailSystemNames[FolderAll]
		}
	}
	guessRoles(folders)
	// Bridge lists its mailboxes in a new order every time; sorting by name
	// keeps the sidebar still.
	sort.SliceStable(folders, func(i, j int) bool {
		a, b := folders[i], folders[j]
		if rank[a.Role] != rank[b.Role] {
			return rank[a.Role] < rank[b.Role]
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
	return folders
}

func hasAttribute(info *imap.MailboxInfo, attribute string) bool {
	for _, a := range info.Attributes {
		if strings.EqualFold(a, attribute) {
			return true
		}
	}
	return false
}

func (g *Gmail) List(folder, query string, limit int) (Page, error) {
	return g.ListPage(context.Background(), folder, query, 0, 0, limit)
}

func (g *Gmail) ListPage(ctx context.Context, folder, query string, before, validity uint32, limit int) (Page, error) {
	return g.listPage(func(run func(*client.Client) error) error {
		return g.withSession(ctx, &g.listing, run)
	}, folder, query, before, validity, limit)
}

func (g *Gmail) ListPageBackground(ctx context.Context, folder, query string, before, validity uint32, limit int) (Page, error) {
	return g.listPage(func(run func(*client.Client) error) error {
		return g.withBackground(ctx, run)
	}, folder, query, before, validity, limit)
}

func (g *Gmail) listPage(run func(func(*client.Client) error) error, folder, query string, before, validity uint32, limit int) (Page, error) {
	if limit < 1 {
		return Page{}, fmt.Errorf("page size must be positive")
	}
	var page Page
	err := run(func(c *client.Client) error {
		current := c.Mailbox()
		selected := current == nil || current.Name != folder
		box, err := selectMailbox(c, folder, true)
		if err != nil {
			return err
		}
		if before != 0 && box.UidValidity != validity {
			return ErrMailboxChanged
		}
		if strings.TrimSpace(query) == "" {
			page, err = g.listings.listPlain(c, box, selected, folder, before, limit)
			return err
		}
		page, err = g.listings.listSearch(c, box, folder, query, before, limit)
		return err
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
	m := Message{UID: raw.Uid, Validity: validity, Subject: Clean(e.Subject), Date: e.Date, MessageID: Clean(e.MessageId), Unread: true, Size: raw.Size}
	m.ThreadID = extensionID(raw.Items["X-GM-THRID"])
	m.GmailID = extensionID(raw.Items["X-GM-MSGID"])
	m.InReplyTo = Clean(e.InReplyTo)
	var cc []string
	for _, a := range e.Cc {
		cc = append(cc, Clean(a.Address()))
	}
	m.CC = strings.Join(cc, ", ")
	if m.Subject == "" {
		m.Subject = "(no subject)"
	}
	if len(e.From) > 0 {
		m.Address = Clean(e.From[0].Address())
		m.From = Clean(e.From[0].PersonalName)
		if m.From == "" {
			m.From = m.Address
		}
	}
	if len(e.ReplyTo) > 0 {
		m.ReplyTo = Clean(e.ReplyTo[0].Address())
	}
	if len(e.To) > 0 {
		to := make([]string, len(e.To))
		for i, a := range e.To {
			to[i] = Clean(a.Address())
		}
		m.To = strings.Join(to, ", ")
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
		defer g.listings.invalidateSearches()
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
		defer g.listings.invalidateSearches()
		if err := selectMessage(c, folder, msg, false); err != nil {
			return err
		}
		return safeMove(c, msg.UID, destination)
	})
}

// go-imap exposes rejected LOGIN replies as plain errors. Only recognized
// credential rejections should route a returning user back to the setup form.
func loginFailure(server Server, err error) error {
	retry := fmt.Errorf("could not connect to %s; try again", server.Name)
	var networkErr net.Error
	if errors.As(err, &networkErr) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return retry
	}
	message := strings.ToLower(err.Error())
	for _, reason := range []string{"invalid credentials", "authentication failed", "authenticationfailed", "password", "web login required", "log in via your web browser", "account is disabled"} {
		if strings.Contains(message, reason) {
			if server.PasswordHelp == "" {
				return fmt.Errorf("%w. Check the password for %s", ErrAuthentication, server.Name)
			}
			return fmt.Errorf("%w. Check %s", ErrAuthentication, server.PasswordHelp)
		}
	}
	return retry
}

// commonNames are the names servers without special-use attributes give
// their system folders, lower-cased.
var commonNames = map[string]FolderRole{
	"sent": FolderSent, "sent items": FolderSent, "sent mail": FolderSent, "sent messages": FolderSent,
	"drafts": FolderDrafts, "draft": FolderDrafts,
	"trash": FolderTrash, "deleted items": FolderTrash, "deleted messages": FolderTrash, "bin": FolderTrash,
	"junk": FolderSpam, "spam": FolderSpam, "junk e-mail": FolderSpam, "junk mail": FolderSpam, "bulk mail": FolderSpam,
	"archive": FolderAll, "archives": FolderAll,
}

// guessRoles gives the system roles no folder announced to the folder with
// the usual name, such as "Sent" or "INBOX.Sent", and only to one.
func guessRoles(folders []Folder) {
	have := map[FolderRole]bool{}
	for _, f := range folders {
		have[f.Role] = true
	}
	for i, f := range folders {
		if f.Role != FolderRegular {
			continue
		}
		name := strings.ToLower(f.Path)
		if cut := strings.LastIndexAny(name, "./"); cut >= 0 {
			name = name[cut+1:]
		}
		role, ok := commonNames[name]
		if !ok || have[role] {
			continue
		}
		have[role] = true
		folders[i].Role = role
		if role == FolderAll {
			folders[i].Name = "Archive"
		} else {
			folders[i].Name = gmailSystemNames[role]
		}
	}
}
