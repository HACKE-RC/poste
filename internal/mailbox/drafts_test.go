package mailbox

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func TestDraftMIMERetainsUnfinishedComposeAndBCC(t *testing.T) {
	original := Draft{BCC: "hidden@example.com", Subject: "Unfinished", Body: "  indentation\n\n", ReplyTo: "reply@example.com", Attachments: []Attachment{{Name: "empty.txt", Data: []byte{}, ContentType: "text/plain"}}}
	raw, err := EncodeDraft("person@example.com", original, "draft123", "operation123")
	if err != nil {
		t.Fatal(err)
	}
	got, key, operation, warning, err := decodeDraft(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.Body != original.Body || got.To != "" || got.BCC != original.BCC || got.ReplyTo != original.ReplyTo || len(got.Attachments) != 1 || key != "draft123" || operation != "operation123" || warning != "" {
		t.Fatalf("unfinished compose was changed: %#v", got)
	}
}

func TestMicrosoftDraftReconcilesLostCreateAndRefusesNewRevision(t *testing.T) {
	var mu sync.Mutex
	var stored map[string]any
	creates, deletes := 0, 0
	g, _ := graphFixture(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/me/messages"):
			creates++
			if err := json.NewDecoder(r.Body).Decode(&stored); err != nil {
				t.Error(err)
			}
			stored["id"] = "draft-id"
			stored["isDraft"] = true
			stored["changeKey"] = "revision1"
			stored["@odata.etag"] = `W/"revision1"`
			// Provider commits the create but response is lost.
			h := w.(http.Hijacker)
			conn, _, err := h.Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			conn.Close()
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/attachments"):
			json.NewEncoder(w).Encode(map[string]any{"value": []any{}})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/messages/draft-id"):
			json.NewEncoder(w).Encode(stored)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/messages"):
			items := []any{}
			if stored != nil {
				items = append(items, stored)
			}
			json.NewEncoder(w).Encode(map[string]any{"value": items})
		case r.Method == http.MethodDelete:
			deletes++
			if r.Header.Get("If-Match") != `W/"revision1"` {
				t.Errorf("missing conditional deletion: %q", r.Header.Get("If-Match"))
			}
			w.WriteHeader(http.StatusPreconditionFailed)
		default:
			t.Errorf("unexpected draft request: %s %s", r.Method, r.URL)
			w.WriteHeader(500)
		}
	})
	write := DraftWrite{Key: "local123", Operation: "operation123", Draft: Draft{To: "friend@example.com", Subject: "draft", Body: "Keep this"}}
	if _, err := g.SaveDraft(write); !errors.Is(err, ErrDraftUncertain) {
		t.Fatalf("lost create not uncertain: %v", err)
	}
	write.Retry = true
	saved, err := g.SaveDraft(write)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Ref.ID != "draft-id" || saved.Draft.Body != "Keep this" || creates != 1 {
		t.Fatalf("lost create duplicated: %+v creates=%d", saved, creates)
	}
	if err = g.DeleteDraft(saved.Ref); !errors.Is(err, ErrDraftConflict) {
		t.Fatalf("concurrent edit silently deleted: %v", err)
	}
	if deletes != 1 {
		t.Fatal("expected one guarded deletion")
	}
	mu.Lock()
	stored["changeKey"] = "revision2"
	stored["@odata.etag"] = `W/"revision2"`
	mu.Unlock()
	if err = g.DeleteDraft(saved.Ref); !errors.Is(err, ErrDraftConflict) {
		t.Fatalf("stale revision accepted: %v", err)
	}
	if deletes != 1 {
		t.Fatal("stale revision reached DELETE")
	}
}

func TestGmailDraftReconcileReplacementAndTargetedCleanup(t *testing.T) {
	listener, dial := testTLS(t)
	var mu sync.Mutex
	messages := map[uint32][]byte{}
	operations := map[uint32]string{}
	nextUID := uint32(7)
	appends := 0
	unsafeExpunge := false
	stop := make(chan struct{})
	go func() {
		defer close(stop)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				fmt.Fprint(c, "* OK [CAPABILITY IMAP4rev1 UIDPLUS X-GM-EXT-1] test\r\n")
				reader := bufio.NewReader(c)
				for {
					line, err := reader.ReadString('\n')
					if err != nil {
						return
					}
					tag, command, _ := strings.Cut(strings.TrimSpace(line), " ")
					upper := strings.ToUpper(command)
					mu.Lock()
					switch {
					case strings.HasPrefix(upper, "CAPABILITY"):
						fmt.Fprint(c, "* CAPABILITY IMAP4rev1 UIDPLUS X-GM-EXT-1\r\n")
					case strings.HasPrefix(upper, "LIST"):
						fmt.Fprint(c, "* LIST (\\Drafts) \"/\" \"Drafts\"\r\n")
					case strings.HasPrefix(upper, "SELECT"):
						fmt.Fprintf(c, "* FLAGS (\\Seen \\Draft \\Deleted)\r\n* %d EXISTS\r\n* OK [UIDVALIDITY 1] stable\r\n", len(messages))
					case strings.HasPrefix(upper, "UID SEARCH"):
						fmt.Fprint(c, "* SEARCH")
						for uid, op := range operations {
							if !strings.Contains(upper, "HEADER") || strings.Contains(command, op) {
								fmt.Fprintf(c, " %d", uid)
							}
						}
						fmt.Fprint(c, "\r\n")
					case strings.HasPrefix(upper, "APPEND"):
						start := strings.LastIndex(command, "{")
						size, _ := strconv.Atoi(strings.TrimSuffix(command[start+1:], "}"))
						fmt.Fprint(c, "+ continue\r\n")
						raw := make([]byte, size)
						if _, err = io.ReadFull(reader, raw); err != nil {
							mu.Unlock()
							return
						}
						reader.ReadString('\n')
						_, _, op, _, e := decodeDraft(raw)
						if e != nil {
							t.Error(e)
						}
						messages[nextUID] = raw
						operations[nextUID] = op
						nextUID++
						appends++
					case strings.HasPrefix(upper, "UID FETCH"):
						var uid uint32
						fmt.Sscanf(command, "UID FETCH %d", &uid)
						if raw, ok := messages[uid]; ok {
							section := "BODY[]<0>"
							payload := raw
							if strings.Contains(upper, "HEADER") {
								section = "BODY[HEADER]"
								at := bytes.Index(raw, []byte("\r\n\r\n"))
								payload = raw[:at+4]
							}
							fmt.Fprintf(c, "* 1 FETCH (UID %d FLAGS (\\Draft) X-GM-MSGID %d RFC822.SIZE %d INTERNALDATE \"02-Jan-2026 00:00:00 +0000\" %s {%d}\r\n", uid, 1000+uid, len(raw), section, len(payload))
							c.Write(payload)
							fmt.Fprint(c, ")\r\n")
						}
					case strings.HasPrefix(upper, "UID EXPUNGE"):
						var uid uint32
						fmt.Sscanf(command, "UID EXPUNGE %d", &uid)
						delete(messages, uid)
						delete(operations, uid)
					case strings.Contains(upper, "EXPUNGE"):
						unsafeExpunge = true
					}
					mu.Unlock()
					fmt.Fprintf(c, "%s OK completed\r\n", tag)
				}
			}(conn)
		}
	}()
	t.Cleanup(func() { listener.Close(); <-stop })
	g := &Gmail{Email: "person@example.com", Password: "test", dialTLS: dial}
	defer g.Close()
	w := DraftWrite{Key: "local123", Operation: "operation123", Draft: Draft{BCC: "blind@example.com", Body: "first draft"}}
	first, err := g.SaveDraft(w)
	if err != nil {
		t.Fatal(err)
	}
	w.Retry = true
	reconciled, err := g.SaveDraft(w)
	if err != nil {
		t.Fatal(err)
	}
	if reconciled.Ref.ID != first.Ref.ID || appends != 1 {
		t.Fatal("reconciliation duplicated APPEND")
	}
	w = DraftWrite{Key: w.Key, Operation: "operation456", Ref: first.Ref, Draft: Draft{Body: "edited draft"}}
	second, err := g.SaveDraft(w)
	if err != nil {
		t.Fatal(err)
	}
	opened, err := g.LoadDraft(second.Ref)
	if err != nil || opened.Draft.Body != "edited draft" {
		t.Fatalf("reopen: %+v %v", opened, err)
	}
	if err = g.DeleteDraft(second.Ref); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(messages) != 0 || appends != 2 || unsafeExpunge {
		t.Fatalf("unsafe or incomplete cleanup: remaining=%d appends=%d global=%v", len(messages), appends, unsafeExpunge)
	}
}

func TestMicrosoftRejectedDraftCreateIsNotUncertain(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			posts := 0
			g, _ := graphFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					json.NewEncoder(w).Encode(map[string]any{"value": []any{}})
					return
				}
				posts++
				w.WriteHeader(status)
				json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": "Denied"}})
			})
			_, err := g.SaveDraft(DraftWrite{Key: "draft123", Operation: "operation123", Draft: Draft{Body: "unfinished"}})
			if err == nil || errors.Is(err, ErrDraftUncertain) {
				t.Fatalf("definitive rejection was made uncertain: %v", err)
			}
			var api *graphAPIError
			if !errors.As(err, &api) || api.status != status || posts != 1 {
				t.Fatalf("rejection status or send count lost: %v posts=%d", err, posts)
			}
		})
	}
}
