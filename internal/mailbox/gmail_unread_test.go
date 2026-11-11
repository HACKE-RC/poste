package mailbox

import (
	"bufio"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestGmailUnreadCountsDoNotSelectOrMarkRead(t *testing.T) {
	// The go-imap memory backend leaves STATUS UNSEEN unimplemented. This
	// fixture models a real server's count from the same state changed by STORE.
	listener, dial := testTLS(t)
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		fmt.Fprint(conn, "* OK [CAPABILITY IMAP4rev1] test\r\n")
		unseen := 0
		scanner := bufio.NewScanner(conn)
		for scanner.Scan() {
			tag, command, _ := strings.Cut(scanner.Text(), " ")
			switch {
			case command == "CAPABILITY":
				fmt.Fprint(conn, "* CAPABILITY IMAP4rev1\r\n")
			case strings.HasPrefix(command, "LOGIN "):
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
				t.Errorf("unexpected command: %s", command)
				fmt.Fprintf(conn, "%s BAD unexpected\r\n", tag)
				continue
			}
			fmt.Fprintf(conn, "%s OK completed\r\n", tag)
		}
	}()
	g := &Gmail{Email: "fixture", Password: "fixture", dialTLS: dial}
	t.Cleanup(func() { g.Close(); listener.Close(); <-done })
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
	listener, dial := testTLS(t)
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		fmt.Fprint(conn, "* OK [CAPABILITY IMAP4rev1] test\r\n")
		scanner := bufio.NewScanner(conn)
		for scanner.Scan() {
			parts := strings.Fields(scanner.Text())
			if len(parts) < 2 {
				continue
			}
			tag, command := parts[0], strings.ToUpper(parts[1])
			switch command {
			case "CAPABILITY":
				fmt.Fprintf(conn, "* CAPABILITY IMAP4rev1\r\n%s OK capabilities\r\n", tag)
			case "LOGIN":
				fmt.Fprintf(conn, "%s OK logged in\r\n", tag)
			case "LIST":
				fmt.Fprint(conn, "* LIST (\\Noselect \\HasChildren) \"/\" \"[Gmail]\"\r\n* LIST (\\HasNoChildren) \"/\" \"INBOX\"\r\n* LIST (\\All) \"/\" \"[Gmail]/All Mail\"\r\n")
				fmt.Fprintf(conn, "%s OK listed\r\n", tag)
			case "STATUS":
				if strings.Contains(scanner.Text(), "All Mail") {
					fmt.Fprint(conn, "* STATUS \"[Gmail]/All Mail\" (UNSEEN 4)\r\n")
				} else if strings.Contains(scanner.Text(), "INBOX") {
					fmt.Fprint(conn, "* STATUS INBOX (UNSEEN 2)\r\n")
				} else {
					t.Error("STATUS queried a nonselectable container")
					fmt.Fprintf(conn, "%s NO container\r\n", tag)
					continue
				}
				fmt.Fprintf(conn, "%s OK counted\r\n", tag)
			default:
				t.Errorf("counting used a potentially state-changing command: %s", command)
				fmt.Fprintf(conn, "%s BAD unexpected\r\n", tag)
			}
		}
	}()
	g := &Gmail{Email: "fixture", Password: "fixture", dialTLS: dial}
	t.Cleanup(func() { g.Close(); listener.Close(); <-done })
	counts, err := g.UnreadCounts()
	if err != nil || counts["INBOX"] != 2 || counts["[Gmail]/All Mail"] != 4 {
		t.Fatalf("STATUS totals: %v %v", counts, err)
	}
	if _, exists := counts["[Gmail]"]; exists {
		t.Fatal("container count reported")
	}
}
