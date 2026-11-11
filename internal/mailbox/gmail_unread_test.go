package mailbox

import (
	"bufio"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// scriptedIMAP is a server that answers every connection from one script. The
// go-imap memory backend leaves STATUS UNSEEN and LIST-STATUS unimplemented.
// answer writes the untagged replies of a command and reports whether the
// command is one the script expects; the tagged OK or BAD is written here.
// Like Gmail, it greets without naming its capabilities and announces them in
// an untagged response while it signs the user in.
type scriptedIMAP struct {
	mu           sync.Mutex
	commands     []string
	capabilities int // CAPABILITY commands it was sent
}

func (s *scriptedIMAP) sent() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.commands...)
}

func (s *scriptedIMAP) askedForCapabilities() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.capabilities
}

func serveScriptedIMAP(t *testing.T, capabilities string, answer func(conn net.Conn, command string) bool) (*scriptedIMAP, *Gmail) {
	t.Helper()
	listener, dial := testTLS(t)
	script := &scriptedIMAP{}
	var connections sync.WaitGroup
	accepting := make(chan struct{})
	go func() {
		defer close(accepting)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			connections.Go(func() {
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
				fmt.Fprint(conn, "* OK Gimap ready for requests\r\n")
				scanner := bufio.NewScanner(conn)
				for scanner.Scan() {
					tag, command, _ := strings.Cut(scanner.Text(), " ")
					verb, _, _ := strings.Cut(command, " ")
					switch strings.ToUpper(verb) {
					case "CAPABILITY":
						script.mu.Lock()
						script.capabilities++
						script.mu.Unlock()
						fmt.Fprintf(conn, "* CAPABILITY %s\r\n%s OK capabilities\r\n", capabilities, tag)
						continue
					case "LOGIN":
						fmt.Fprintf(conn, "* CAPABILITY %s\r\n%s OK logged in\r\n", capabilities, tag)
						continue
					case "LOGOUT":
						fmt.Fprintf(conn, "* BYE\r\n%s OK bye\r\n", tag)
						return
					}
					script.mu.Lock()
					script.commands = append(script.commands, command)
					expected := answer(conn, command)
					script.mu.Unlock()
					if !expected {
						t.Errorf("unexpected command: %s", command)
						fmt.Fprintf(conn, "%s BAD unexpected\r\n", tag)
						continue
					}
					fmt.Fprintf(conn, "%s OK completed\r\n", tag)
				}
			})
		}
	}()
	g := &Gmail{Email: "fixture", Password: "fixture", dialTLS: dial}
	t.Cleanup(func() {
		g.Close()
		listener.Close()
		<-accepting
		connections.Wait()
	})
	return script, g
}

func TestGmailUnreadCountsDoNotSelectOrMarkRead(t *testing.T) {
	// The count models a real server's: it follows the state changed by STORE.
	unseen := 0
	_, g := serveScriptedIMAP(t, "IMAP4rev1", func(conn net.Conn, command string) bool {
		switch {
		case strings.HasPrefix(command, "LIST "):
			fmt.Fprint(conn, "* LIST (\\HasNoChildren) \"/\" \"INBOX\"\r\n")
		case strings.HasPrefix(command, "STATUS "):
			fmt.Fprintf(conn, "* STATUS INBOX (UNSEEN %d)\r\n", unseen)
		case strings.HasPrefix(command, "SELECT "):
			fmt.Fprint(conn, "* FLAGS (\\Seen)\r\n* 1 EXISTS\r\n* OK [UIDVALIDITY 1] stable\r\n")
		case command == "UID STORE 6 -FLAGS.SILENT (\\Seen)":
			unseen = 1
		case command == "UID STORE 6 +FLAGS.SILENT (\\Seen)":
			unseen = 0
		default:
			return false
		}
		return true
	})
	counts, err := g.UnreadCounts()
	count, known := counts["INBOX"]
	if err != nil || !known || count != 0 {
		t.Fatalf("initial zero: %v %v", counts, err)
	}
	message := Message{UID: 6, Validity: 1}
	if err = g.Flag("INBOX", message, FlagSeen, false); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		counts, err = g.UnreadCounts()
		if err != nil || counts["INBOX"] != 1 {
			t.Fatalf("count changed read state: %v %v", counts, err)
		}
	}
	if err = g.Flag("INBOX", message, FlagSeen, true); err != nil {
		t.Fatal(err)
	}
	counts, err = g.UnreadCounts()
	if err != nil || counts["INBOX"] != 0 {
		t.Fatalf("mark-read not reflected: %v %v", counts, err)
	}
}

func TestGmailUnreadSkipsNoselectAndNeverSelects(t *testing.T) {
	_, g := serveScriptedIMAP(t, "IMAP4rev1", func(conn net.Conn, command string) bool {
		switch {
		case strings.HasPrefix(command, "LIST "):
			fmt.Fprint(conn, "* LIST (\\Noselect \\HasChildren) \"/\" \"[Gmail]\"\r\n* LIST (\\HasNoChildren) \"/\" \"INBOX\"\r\n* LIST (\\All) \"/\" \"[Gmail]/All Mail\"\r\n")
		case strings.HasPrefix(command, "STATUS ") && strings.Contains(command, "All Mail"):
			fmt.Fprint(conn, "* STATUS \"[Gmail]/All Mail\" (UNSEEN 4)\r\n")
		case strings.HasPrefix(command, "STATUS ") && strings.Contains(command, "INBOX"):
			fmt.Fprint(conn, "* STATUS INBOX (UNSEEN 2)\r\n")
		default:
			// A nonselectable container, or a command that could change state.
			return false
		}
		return true
	})
	counts, err := g.UnreadCounts()
	if err != nil || counts["INBOX"] != 2 || counts["[Gmail]/All Mail"] != 4 {
		t.Fatalf("STATUS totals: %v %v", counts, err)
	}
	if _, exists := counts["[Gmail]"]; exists {
		t.Fatal("container count reported")
	}
}

// Gmail takes a third of a second per command, so a mailbox list of nine cost
// ten of them. LIST-STATUS answers in one.
func TestGmailUnreadCountsTakeOneCommandWithListStatus(t *testing.T) {
	script, g := serveScriptedIMAP(t, "IMAP4rev1 LIST-STATUS", func(conn net.Conn, command string) bool {
		if command != `LIST "" "*" RETURN (STATUS (UNSEEN))` {
			return false
		}
		// Gmail's reply to this command, as observed: the container is marked
		// \NonExistent rather than \Noselect, and special-use attributes are absent.
		fmt.Fprint(conn, "* LIST (\\HasChildren \\NonExistent) \"/\" \"[Gmail]\"\r\n"+
			"* LIST (\\HasNoChildren) \"/\" \"INBOX\"\r\n"+
			"* STATUS INBOX (UNSEEN 2)\r\n"+
			"* LIST (\\HasNoChildren) \"/\" \"[Gmail]/All Mail\"\r\n"+
			"* STATUS \"[Gmail]/All Mail\" (UNSEEN 4)\r\n"+
			"* LIST (\\HasNoChildren) \"/\" \"Entw&APw-rfe\"\r\n"+
			"* STATUS \"Entw&APw-rfe\" (UNSEEN 0)\r\n")
		return true
	})
	counts, err := g.UnreadCounts()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]uint32{"INBOX": 2, "[Gmail]/All Mail": 4, "Entwürfe": 0}
	if len(counts) != len(want) {
		t.Fatalf("counted %v", counts)
	}
	for mailbox, unread := range want {
		if got, known := counts[mailbox]; !known || got != unread {
			t.Fatalf("%s: %d unread, known=%v in %v", mailbox, got, known, counts)
		}
	}
	// One command in all. The server named its capabilities with the sign-in;
	// asking for them, after the greeting or before counting, would be more.
	if sent, asked := script.sent(), script.askedForCapabilities(); len(sent) != 1 || asked != 0 {
		t.Fatalf("counting took %d commands and %d capability requests: %q", len(sent), asked, sent)
	}
}

func TestGmailUnreadCountMissingFromListStatusIsNotZero(t *testing.T) {
	_, g := serveScriptedIMAP(t, "IMAP4rev1 LIST-STATUS", func(conn net.Conn, command string) bool {
		fmt.Fprint(conn, "* LIST (\\HasNoChildren) \"/\" \"INBOX\"\r\n"+
			"* STATUS INBOX (UNSEEN 2)\r\n"+
			"* LIST (\\HasNoChildren) \"/\" \"Receipts\"\r\n")
		return strings.HasPrefix(command, "LIST ")
	})
	if counts, err := g.UnreadCounts(); err == nil {
		t.Fatalf("mailbox without a count was reported: %v", counts)
	}
}
