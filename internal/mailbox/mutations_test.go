package mailbox

import (
	"bufio"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
)

func TestGmailUndoResolvesNewUIDAndRestoresLabels(t *testing.T) {
	listener, dial := testTLS(t)
	var mu sync.Mutex
	labels := `\Inbox "Project"`
	moved := false
	restored := false
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				fmt.Fprint(c, "* OK [CAPABILITY IMAP4rev1 X-GM-EXT-1 MOVE] test\r\n")
				scan := bufio.NewScanner(c)
				for scan.Scan() {
					line := scan.Text()
					tag, command, _ := strings.Cut(line, " ")
					upper := strings.ToUpper(command)
					mu.Lock()
					switch {
					case strings.HasPrefix(upper, "CAPABILITY"):
						fmt.Fprint(c, "* CAPABILITY IMAP4rev1 X-GM-EXT-1 MOVE\r\n")
					case strings.HasPrefix(upper, "SELECT"):
						fmt.Fprint(c, "* FLAGS (\\Seen \\Flagged)\r\n* 1 EXISTS\r\n* OK [UIDVALIDITY 1] stable\r\n")
					case strings.HasPrefix(upper, "UID SEARCH"):
						if moved {
							fmt.Fprint(c, "* SEARCH 99\r\n")
						} else {
							fmt.Fprint(c, "* SEARCH 6\r\n")
						}
					case strings.HasPrefix(upper, "UID FETCH"):
						uid := 6
						if moved {
							uid = 99
						}
						fmt.Fprintf(c, "* 1 FETCH (UID %d FLAGS () X-GM-MSGID 123456 X-GM-LABELS (%s))\r\n", uid, labels)
					case strings.HasPrefix(upper, "UID MOVE 6"):
						moved = true
						labels = `"Project"`
					case strings.HasPrefix(upper, "UID STORE 99 X-GM-LABELS.SILENT"):
						if strings.Contains(command, "Inbox") && strings.Contains(command, "Project") {
							restored = true
							labels = `\Inbox "Project"`
						}
					case strings.Contains(upper, "EXPUNGE"):
						mu.Unlock()
						fmt.Fprintf(c, "%s BAD unsafe\r\n", tag)
						continue
					}
					mu.Unlock()
					fmt.Fprintf(c, "%s OK completed\r\n", tag)
				}
			}(conn)
		}
	}()
	t.Cleanup(func() { listener.Close(); <-done })
	g := &Gmail{Email: "demo", Password: "test", dialTLS: dial}
	r, err := g.Apply(Mutation{Kind: "move", Folder: "INBOX", Destination: "All", Message: Message{UID: 6, Validity: 1}})
	if err != nil || !r.Undoable || r.After.Message.UID != 99 {
		t.Fatalf("move receipt: %+v %v", r, err)
	}
	if err := g.Undo(r); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !restored {
		t.Fatal("undo did not restore source labels using destination UID")
	}
}
func TestDemoUndoDetectsConflictingFlagChange(t *testing.T) {
	d := NewDemo()
	p, _ := d.List("INBOX", "", 20)
	item := p.Messages[0]
	r, err := d.Apply(Mutation{Kind: "flag", Folder: "INBOX", Message: item, Flag: `\Seen`, Value: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Flag("INBOX", item, `\Seen`, false); err != nil {
		t.Fatal(err)
	}
	if err := d.Undo(r); err != ErrUndoConflict {
		t.Fatal("undo overwrote a newer change")
	}
}

func TestLabelsApplyUndoRenameAndDeletePreserveMail(t *testing.T) {
	d := NewDemo()
	p, _ := d.List("All", "", 20)
	before := p.Total
	item := p.Messages[0]
	if err := d.ManageLabel("create", "Travel", ""); err != nil {
		t.Fatal(err)
	}
	r, err := d.Apply(Mutation{Kind: "label", Folder: "INBOX", Message: item, Label: "Travel", Value: true})
	if err != nil {
		t.Fatal(err)
	}
	p, _ = d.List("Travel", "", 20)
	if p.Total != 1 {
		t.Fatal("label did not include message")
	}
	if err = d.Undo(r); err != nil {
		t.Fatal(err)
	}
	p, _ = d.List("Travel", "", 20)
	if p.Total != 0 {
		t.Fatal("undo did not remove applied label")
	}
	if _, err = d.Apply(Mutation{Kind: "move", Folder: "INBOX", Message: item, Destination: "Travel"}); err != nil {
		t.Fatal(err)
	}
	if err = d.ManageLabel("rename", "Travel", "Trips"); err != nil {
		t.Fatal(err)
	}
	p, _ = d.List("Trips", "", 20)
	if p.Total != 1 {
		t.Fatal("rename lost label contents")
	}
	if err = d.ManageLabel("delete", "Trips", ""); err != nil {
		t.Fatal(err)
	}
	p, _ = d.List("All", "", 20)
	if p.Total != before {
		t.Fatal("deleting label deleted mail")
	}
	if err = d.ManageLabel("delete", "INBOX", ""); err == nil {
		t.Fatal("system mailbox deletion allowed")
	}
}
