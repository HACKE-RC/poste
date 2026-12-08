package mailbox

import (
	"context"
	"crypto/tls"
	"io"
	"log"
	"net"
	"net/http/httptest"
	"net/textproto"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/backend"
	"github.com/emersion/go-imap/backend/memory"
	"github.com/emersion/go-imap/server"
)

// Proton Mail Bridge lists Archive (\Archive) and All Mail (\All) among its
// mailboxes, in a new order every time: gluon ranges over a map. All Mail
// refuses moves, so in any order e must archive into Archive, and the
// sidebar must not reshuffle.
func TestBridgeMailboxesArchiveIntoArchiveInAnyOrder(t *testing.T) {
	bridge := []*imap.MailboxInfo{
		{Attributes: []string{`\Noselect`}, Delimiter: "/", Name: "Folders"},
		{Attributes: []string{`\Noselect`}, Delimiter: "/", Name: "Labels"},
		{Delimiter: "/", Name: "Folders/Work"},
		{Delimiter: "/", Name: "Labels/Important"},
		{Attributes: []string{`\Noinferiors`}, Delimiter: "/", Name: "INBOX"},
		{Attributes: []string{`\Noinferiors`, `\Drafts`}, Delimiter: "/", Name: "Drafts"},
		{Attributes: []string{`\Noinferiors`, `\Sent`}, Delimiter: "/", Name: "Sent"},
		{Attributes: []string{`\Noinferiors`, `\Flagged`}, Delimiter: "/", Name: "Starred"},
		{Attributes: []string{`\Noinferiors`, `\Archive`}, Delimiter: "/", Name: "Archive"},
		{Attributes: []string{`\Noinferiors`, `\Junk`}, Delimiter: "/", Name: "Spam"},
		{Attributes: []string{`\Noinferiors`, `\Trash`}, Delimiter: "/", Name: "Trash"},
		{Attributes: []string{`\Noinferiors`, `\All`}, Delimiter: "/", Name: "All Mail"},
	}
	reversed := slices.Clone(bridge)
	slices.Reverse(reversed)
	var first []Folder
	for _, list := range [][]*imap.MailboxInfo{bridge, reversed} {
		folders := mailboxFolders(list, false)
		var archives, everything []string
		for _, f := range folders {
			switch f.Role {
			case FolderAll:
				archives = append(archives, f.Path)
			case FolderAggregate:
				everything = append(everything, f.Path)
			}
		}
		if !slices.Equal(archives, []string{"Archive"}) || !slices.Equal(everything, []string{"All Mail"}) {
			t.Fatalf("archive folders %v, all-mail folders %v", archives, everything)
		}
		if first == nil {
			first = folders
		} else if !slices.Equal(first, folders) {
			t.Fatalf("folder order follows LIST order:\n%v\n%v", first, folders)
		}
	}
}

// plainIMAP is an account on a local server without Gmail's extensions,
// reached the way Proton Mail Bridge is: plain text upgraded with STARTTLS
// to a certificate no authority signed.
func plainIMAP(t *testing.T, startTLS bool) *Gmail {
	t.Helper()
	httpServer := httptest.NewTLSServer(nil)
	cfg := httpServer.TLS.Clone()
	httpServer.Close()
	be := memory.New()
	user, err := be.Login(nil, "username", "password")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Archive", "Projects"} {
		if err = user.CreateMailbox(name); err != nil {
			t.Fatal(err)
		}
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := server.New(movingBackend{Backend: be, mu: new(sync.Mutex)})
	if startTLS {
		srv.TLSConfig = cfg
	} else {
		srv.AllowInsecureAuth = true // would accept the password in the clear
	}
	srv.ErrorLog = log.New(io.Discard, "", 0)
	go func() { _ = srv.Serve(listener) }()
	t.Cleanup(func() { _ = srv.Close() })
	g := &Gmail{Email: "username", Password: "password", dialTLS: func(string) (net.Conn, error) {
		return net.Dial("tcp", listener.Addr().String())
	}, Server: Server{Name: "Test", IMAPHost: "127.0.0.1", IMAPPort: 1143, SMTPHost: "127.0.0.1", SMTPPort: 1025, Insecure: true}}
	t.Cleanup(func() {
		g.Close()
		// Wait for any background lane sign-in (openSoon) to finish before
		// go-imap/server's srv.Close runs, avoiding a race inside go-imap/server.
		for _, s := range []*gmailSession{&g.listing, &g.reader, &g.background} {
			s.mu.Lock()
			g.dropLocked(s)
			s.mu.Unlock()
		}
	})
	return g
}

// movingBackend gives the memory backend the MOVE its server announces and
// serializes access across concurrent test connections (memory.Backend is not
// safe for concurrent connections).
type movingBackend struct {
	*memory.Backend
	mu *sync.Mutex
}
type movingUser struct {
	backend.User
	mu *sync.Mutex
}
type movingMailbox struct {
	backend.Mailbox
	mu *sync.Mutex
}

func (b movingBackend) Login(info *imap.ConnInfo, user, password string) (backend.User, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	u, err := b.Backend.Login(info, user, password)
	if err != nil {
		return nil, err
	}
	return movingUser{User: u, mu: b.mu}, nil
}

func (u movingUser) ListMailboxes(subscribed bool) ([]backend.Mailbox, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	boxes, err := u.User.ListMailboxes(subscribed)
	if err != nil {
		return nil, err
	}
	out := make([]backend.Mailbox, len(boxes))
	for i, box := range boxes {
		out[i] = movingMailbox{Mailbox: box, mu: u.mu}
	}
	return out, nil
}

func (u movingUser) GetMailbox(name string) (backend.Mailbox, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	m, err := u.User.GetMailbox(name)
	if err != nil {
		return nil, err
	}
	return movingMailbox{Mailbox: m, mu: u.mu}, nil
}

func (u movingUser) CreateMailbox(name string) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.User.CreateMailbox(name)
}

func (u movingUser) DeleteMailbox(name string) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.User.DeleteMailbox(name)
}

func (u movingUser) RenameMailbox(existingName, newName string) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.User.RenameMailbox(existingName, newName)
}

func (m movingMailbox) Status(items []imap.StatusItem) (*imap.MailboxStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Mailbox.Status(items)
}

func (m movingMailbox) ListMessages(uid bool, seqset *imap.SeqSet, items []imap.FetchItem, ch chan<- *imap.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Mailbox.ListMessages(uid, seqset, items, ch)
}

func (m movingMailbox) SearchMessages(uid bool, criteria *imap.SearchCriteria) ([]uint32, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Mailbox.SearchMessages(uid, criteria)
}

func (m movingMailbox) CreateMessage(flags []string, date time.Time, body imap.Literal) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Mailbox.CreateMessage(flags, date, body)
}

func (m movingMailbox) UpdateMessagesFlags(uid bool, seqset *imap.SeqSet, operation imap.FlagsOp, flags []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Mailbox.UpdateMessagesFlags(uid, seqset, operation, flags)
}

func (m movingMailbox) CopyMessages(uid bool, seqset *imap.SeqSet, dest string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Mailbox.CopyMessages(uid, seqset, dest)
}

func (m movingMailbox) Expunge() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Mailbox.Expunge()
}

func (m movingMailbox) MoveMessages(uid bool, set *imap.SeqSet, dest string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.Mailbox.CopyMessages(uid, set, dest); err != nil {
		return err
	}
	if err := m.Mailbox.UpdateMessagesFlags(uid, set, imap.AddFlags, []string{imap.DeletedFlag}); err != nil {
		return err
	}
	return m.Mailbox.Expunge()
}

func TestPlainIMAPAccountReadsMovesAndUndoes(t *testing.T) {
	g := plainIMAP(t, true)
	folders, err := g.Folders()
	if err != nil {
		t.Fatal(err)
	}
	roles := map[string]FolderRole{}
	for _, f := range folders {
		roles[f.Path] = f.Role
	}
	// Without Gmail's extensions a mailbox is a folder, not a label, and a
	// server without special-use attributes still has its Archive found.
	if roles["INBOX"] != FolderInbox || roles["Archive"] != FolderAll || roles["Projects"] != FolderRegular {
		t.Fatalf("folders %#v", folders)
	}
	page, err := g.List("INBOX", "", 50)
	if err != nil || len(page.Messages) != 1 {
		t.Fatalf("list %#v %v", page, err)
	}
	msg := page.Messages[0]
	if msg.GmailID != "" || msg.MessageID == "" {
		t.Fatalf("identity %#v", msg)
	}
	letter, err := g.Read(context.Background(), "INBOX", msg)
	if err != nil || !strings.Contains(letter.Body, "Hi there") {
		t.Fatalf("read %v", err)
	}
	for query, want := range map[string]int{
		"from:contact@example.org":           1,
		"from:nobody@example.org":            0,
		`subject:"little message" is:read`:   1,
		"is:unread":                          0,
		"Hi there":                           1,
		`subject:"little message" is:unread`: 0,
	} {
		found, err := g.List("INBOX", query, 50)
		if err != nil || len(found.Messages) != want {
			t.Fatalf("search %q found %d, want %d (%v)", query, len(found.Messages), want, err)
		}
	}
	r, err := g.Apply(Mutation{Kind: MutationMove, Folder: "INBOX", Destination: "Archive", Message: msg})
	if err != nil || !r.Undoable {
		t.Fatalf("move %#v %v", r, err)
	}
	if page, _ = g.List("INBOX", "", 50); len(page.Messages) != 0 {
		t.Fatal("message still in INBOX")
	}
	if err = g.Undo(r); err != nil {
		t.Fatal("undo:", err)
	}
	page, err = g.List("INBOX", "", 50)
	if err != nil || len(page.Messages) != 1 || page.Messages[0].MessageID != msg.MessageID {
		t.Fatalf("undo did not return the message %#v %v", page, err)
	}
	if _, err = g.Apply(Mutation{Kind: MutationLabel, Folder: "INBOX", Label: "Project", Value: true, Message: page.Messages[0]}); err == nil {
		t.Fatal("labels applied on a server without them")
	}
}

func TestPlainSearchCriteria(t *testing.T) {
	c := plainSearchCriteria(`from:ana subject:"two words" is:unread budget "exact phrase"`)
	if c.Header.Get("From") != "ana" || c.Header.Get("Subject") != "two words" {
		t.Fatalf("headers %#v", c.Header)
	}
	if len(c.WithoutFlags) != 1 || c.WithoutFlags[0] != imap.SeenFlag {
		t.Fatalf("flags %#v", c.WithoutFlags)
	}
	if strings.Join(c.Text, "|") != "budget|exact phrase" {
		t.Fatalf("text %#v", c.Text)
	}
}

func TestPlainPortWithoutStartTLSKeepsThePassword(t *testing.T) {
	_, err := plainIMAP(t, false).Folders()
	if err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("signed in without encryption: %v", err)
	}
}

// A submission port such as iCloud's 587 upgrades with STARTTLS before the
// password is sent, and the message is delivered over the upgraded session.
func TestSendUpgradesSubmissionPortWithStartTLS(t *testing.T) {
	httpServer := httptest.NewTLSServer(nil)
	cfg := httpServer.TLS.Clone()
	httpServer.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	got := make(chan string, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		text := textproto.NewConn(conn)
		secure, authed := false, ""
		_ = text.PrintfLine("220 test")
		for {
			line, err := text.ReadLine()
			if err != nil {
				return
			}
			verb := strings.ToUpper(strings.Fields(line + " x")[0])
			switch {
			case verb == "EHLO":
				_ = text.PrintfLine("250-test\r\n250-STARTTLS\r\n250 AUTH PLAIN")
			case verb == "STARTTLS":
				_ = text.PrintfLine("220 go ahead")
				tlsConn := tls.Server(conn, cfg)
				if tlsConn.Handshake() != nil {
					return
				}
				conn, text, secure = tlsConn, textproto.NewConn(tlsConn), true
			case verb == "AUTH":
				if !secure {
					_ = text.PrintfLine("530 encryption required")
					continue
				}
				authed = line
				_ = text.PrintfLine("235 ok")
			case verb == "DATA":
				_ = text.PrintfLine("354 go")
				body, _ := text.ReadDotLines()
				got <- authed + "\n" + strings.Join(body, "\n")
				_ = text.PrintfLine("250 queued")
			case verb == "QUIT":
				_ = text.PrintfLine("221 bye")
				return
			default:
				_ = text.PrintfLine("250 ok")
			}
		}
	}()
	g := &Gmail{Email: "me@icloud.com", Password: "app-pass", dialTLS: func(string) (net.Conn, error) {
		return net.Dial("tcp", listener.Addr().String())
	}, Server: Server{Name: "Test", IMAPHost: "127.0.0.1", IMAPPort: 143, SMTPHost: "127.0.0.1", SMTPPort: 587, Insecure: true}}
	if err := g.Send(Draft{To: "friend@example.org", Subject: "Over STARTTLS", Body: "hello"}); err != nil {
		t.Fatal(err)
	}
	session := <-got
	if !strings.HasPrefix(session, "AUTH PLAIN") || !strings.Contains(session, "Subject: Over STARTTLS") {
		t.Fatalf("session %q", session)
	}
}

type plainGreetingListener struct{ net.Listener }

func (l plainGreetingListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &plainGreetingConn{Conn: conn}, nil
}

type plainGreetingConn struct {
	net.Conn
	greeted bool
}

func (c *plainGreetingConn) Write(p []byte) (int, error) {
	if !c.greeted {
		c.greeted = true
		if _, err := c.Conn.Write([]byte("* OK ready\r\n")); err != nil {
			return 0, err
		}
		return len(p), nil
	}
	return c.Conn.Write(p)
}

func TestSTARTTLSWithPlainGreeting(t *testing.T) {
	httpServer := httptest.NewTLSServer(nil)
	cfg := httpServer.TLS.Clone()
	httpServer.Close()
	be := memory.New()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := server.New(movingBackend{Backend: be, mu: new(sync.Mutex)})
	srv.TLSConfig = cfg
	srv.ErrorLog = log.New(io.Discard, "", 0)
	go func() { _ = srv.Serve(plainGreetingListener{listener}) }()
	t.Cleanup(func() { _ = srv.Close() })
	g := &Gmail{
		Email:    "username",
		Password: "password",
		dialTLS: func(string) (net.Conn, error) {
			return net.Dial("tcp", listener.Addr().String())
		},
		Server: Server{Name: "Test", IMAPHost: "127.0.0.1", IMAPPort: 143, SMTPHost: "127.0.0.1", SMTPPort: 587, Insecure: true},
	}
	t.Cleanup(func() {
		g.Close()
		for _, s := range []*gmailSession{&g.listing, &g.reader, &g.background} {
			s.mu.Lock()
			g.dropLocked(s)
			s.mu.Unlock()
		}
	})
	folders, err := g.Folders()
	if err != nil {
		t.Fatalf("STARTTLS with plain * OK greeting failed: %v", err)
	}
	if len(folders) == 0 {
		t.Fatal("expected at least INBOX")
	}
}
