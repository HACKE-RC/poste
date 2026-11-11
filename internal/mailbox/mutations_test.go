package mailbox

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
)

func TestGmailUndoResolvesNewUIDAndMovesBackToSource(t *testing.T) {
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
					case strings.HasPrefix(upper, "UID MOVE 99"):
						if strings.Contains(upper, "INBOX") {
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
	r, err := g.Apply(Mutation{Kind: MutationMove, Folder: "INBOX", Destination: "All", Message: Message{UID: 6, Validity: 1}})
	if err != nil || !r.Undoable || r.After.Message.UID != 99 {
		t.Fatalf("move receipt: %+v %v", r, err)
	}
	if err := g.Undo(r); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !restored {
		t.Fatal("undo did not move the destination UID back to its source mailbox")
	}
}
func TestDemoUndoDetectsConflictingFlagChange(t *testing.T) {
	d := NewDemo()
	p, _ := d.List("INBOX", "", 20)
	item := p.Messages[0]
	r, err := d.Apply(Mutation{Kind: MutationFlag, Folder: "INBOX", Message: item, Flag: FlagSeen, Value: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Flag("INBOX", item, FlagSeen, false); err != nil {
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
	r, err := d.Apply(Mutation{Kind: MutationLabel, Folder: "INBOX", Message: item, Label: "Travel", Value: true})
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
	if _, err = d.Apply(Mutation{Kind: MutationMove, Folder: "INBOX", Message: item, Destination: "Travel"}); err != nil {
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

func TestGmailMoveResolvesStaleCachedIdentity(t *testing.T) {
	for _, scenario := range []string{"new-uid", "already-at-destination", "gone"} {
		t.Run(scenario, func(t *testing.T) {
			listener, dial := testTLS(t)
			var mu sync.Mutex
			moved := false
			go func() {
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				defer conn.Close()
				fmt.Fprint(conn, "* OK [CAPABILITY IMAP4rev1 X-GM-EXT-1 MOVE] test\r\n")
				scan := bufio.NewScanner(conn)
				folder := ""
				for scan.Scan() {
					tag, command, _ := strings.Cut(scan.Text(), " ")
					upper := strings.ToUpper(command)
					mu.Lock()
					switch {
					case strings.HasPrefix(upper, "CAPABILITY"):
						fmt.Fprint(conn, "* CAPABILITY IMAP4rev1 X-GM-EXT-1 MOVE\r\n")
					case strings.HasPrefix(upper, "SELECT"):
						if strings.Contains(upper, "INBOX") {
							folder = "inbox"
						} else {
							folder = "trash"
						}
						fmt.Fprint(conn, "* FLAGS (\\Seen)\r\n* 1 EXISTS\r\n* OK [UIDVALIDITY 1] stable\r\n")
					case strings.HasPrefix(upper, "UID SEARCH"):
						if scenario == "new-uid" && ((folder == "inbox" && !moved) || (folder == "trash" && moved)) || scenario == "already-at-destination" && folder == "trash" {
							fmt.Fprint(conn, "* SEARCH 99\r\n")
						} else {
							fmt.Fprint(conn, "* SEARCH\r\n")
						}
					case strings.HasPrefix(upper, "UID FETCH 6 "):
						// Cached UID has gone away. An unrelated unsolicited response must
						// not be mistaken for the selected message.
						fmt.Fprint(conn, "* 2 FETCH (UID 50 FLAGS (\\Seen))\r\n")
					case strings.HasPrefix(upper, "UID FETCH 99 "):
						fmt.Fprint(conn, "* 1 FETCH (UID 99 FLAGS () X-GM-MSGID 123456 X-GM-LABELS (\\Inbox))\r\n")
					case strings.HasPrefix(upper, "UID MOVE 99 "):
						moved = true
					case strings.HasPrefix(upper, "UID MOVE "):
						t.Error("moved the stale or unrelated UID")
					}
					mu.Unlock()
					fmt.Fprintf(conn, "%s OK completed\r\n", tag)
				}
			}()
			g := &Gmail{Email: "demo", Password: "test", dialTLS: dial}
			defer g.Close()
			r, err := g.Apply(Mutation{Kind: MutationMove, Folder: "INBOX", Destination: "Trash", Message: Message{UID: 6, Validity: 1, GmailID: "123456"}})
			mu.Lock()
			defer mu.Unlock()
			if scenario == "gone" {
				if err != ErrMessageGone || moved {
					t.Fatalf("gone message: moved=%t err=%v", moved, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if scenario == "new-uid" && (!moved || !r.Undoable || r.Before.Message.UID != 99) {
				t.Fatal("did not resolve the new UID")
			}
			if scenario == "already-at-destination" && (moved || r.Undoable) {
				t.Fatal("replayed somebody else's completed move")
			}
		})
	}
}

func TestMessageFlagHelpersPreserveUnknownFallback(t *testing.T) {
	for _, flag := range []Flag{FlagSeen, FlagStarred, "", `\Unknown`} {
		t.Run(string(flag), func(t *testing.T) {
			for _, unread := range []bool{false, true} {
				for _, starred := range []bool{false, true} {
					before := Message{Unread: unread, Starred: starred, Subject: "unchanged"}
					want := starred
					if flag == FlagSeen {
						want = !unread
					}
					if got := MessageFlagValue(before, flag); got != want {
						t.Fatalf("read %q: got %t, want %t", flag, got, want)
					}
					for _, value := range []bool{false, true} {
						after, expected := before, before
						if flag == FlagSeen {
							expected.Unread = !value
						} else {
							expected.Starred = value
						}
						SetMessageFlag(&after, flag, value)
						if after != expected {
							t.Fatalf("write %q=%t: got %+v, want %+v", flag, value, after, expected)
						}
					}
				}
			}
		})
	}
}

func TestMailboxContractStringsRoundTrip(t *testing.T) {
	type contract struct {
		Kind  MutationKind
		Flag  Flag
		Role  FolderRole
		State ReplyState
	}
	for _, tc := range []struct {
		value contract
		wire  string
	}{
		{contract{MutationFlag, FlagSeen, FolderInbox, ReplyLinked}, `{"Kind":"flag","Flag":"\\Seen","Role":"inbox","State":"linked"}`},
		{contract{MutationMove, FlagStarred, FolderTrash, ReplyMissing}, `{"Kind":"move","Flag":"\\Flagged","Role":"trash","State":"missing"}`},
		{contract{MutationLabel, "", FolderLabel, ReplyNone}, `{"Kind":"label","Flag":"","Role":"label","State":"none"}`},
		{contract{"other", `\Unknown`, "custom", "other"}, `{"Kind":"other","Flag":"\\Unknown","Role":"custom","State":"other"}`},
	} {
		data, err := json.Marshal(tc.value)
		if err != nil || string(data) != tc.wire {
			t.Fatalf("marshal: %s, %v; want %s", data, err, tc.wire)
		}
		var decoded contract
		if err := json.Unmarshal([]byte(tc.wire), &decoded); err != nil || decoded != tc.value {
			t.Fatalf("unmarshal: %+v, %v; want %+v", decoded, err, tc.value)
		}
	}
}
