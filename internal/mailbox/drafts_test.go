package mailbox

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"net"
	"net/http"
	"net/mail"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func TestDraftMIMERetainsUnfinishedComposeAndBCC(t *testing.T) {
	original := Draft{CC: "copy@example.com", BCC: "hidden@example.com", Subject: "Unfinished", Body: "  indentation\n\n", ReplyTo: "reply@example.com", InReplyTo: "<parent@example.com>", Attachments: []Attachment{{Name: "empty.txt", Data: []byte{}, ContentType: "text/plain"}}}
	raw, err := EncodeDraft("person@example.com", original, "draft123", "operation123")
	if err != nil {
		t.Fatal(err)
	}
	got, key, operation, warning, err := decodeDraft(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.Subject != original.Subject || got.Body != original.Body || got.To != original.To || got.CC != original.CC || got.BCC != original.BCC || got.ReplyTo != original.ReplyTo || got.InReplyTo != original.InReplyTo || len(got.Attachments) != 1 || key != "draft123" || operation != "operation123" || warning != "" {
		t.Fatalf("unfinished compose was changed: %#v", got)
	}
}

func TestDraftMIMESubjectPreservation(t *testing.T) {
	for _, subject := range []string{" Current subject \t", "=?utf-8?q?Literal?=", strings.Repeat("word  ", 30), strings.Repeat("Résumé 日本語 ", 12)} {
		t.Run(subject, func(t *testing.T) {
			original := Draft{Subject: subject, Body: "  Keep this  \n\n"}
			raw, err := EncodeDraft("person@example.com", original, "draft123", "operation123")
			if err != nil {
				t.Fatal(err)
			}
			got, _, _, _, err := decodeDraft(raw)
			if err != nil || got.Subject != original.Subject || got.Body != original.Body {
				t.Fatalf("subject/body changed: subject=%q body=%q err=%v", got.Subject, got.Body, err)
			}
			if !sameRemoteDraft(got, original) {
				t.Fatal("unchanged serialized draft conflicts")
			}
		})
	}
}

func TestDraftMIMEEmptyPlainFallsBackToHTMLOnResave(t *testing.T) {
	raw := []byte("Subject: Current subject\r\nTo: friend@example.com\r\nCc: copy@example.com\r\nBcc: hidden@example.com\r\nReply-To: reply@example.com\r\nIn-Reply-To: <parent@example.com>\r\nMIME-Version: 1.0\r\nContent-Type: multipart/alternative; boundary=b\r\n\r\n--b\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n\r\n--b\r\nContent-Type: text/html; charset=utf-8\r\n\r\n<p>Keep this useful HTML</p>\r\n--b--\r\n")
	draft, _, _, warning, err := decodeDraft(raw)
	if err != nil || !strings.Contains(draft.Body, "Keep this useful HTML") || warning == "" {
		t.Fatalf("HTML alternative lost: draft=%+v warning=%q err=%v", draft, warning, err)
	}
	saved, err := EncodeDraft("person@example.com", draft, "draft123", "operation123")
	if err != nil {
		t.Fatal(err)
	}
	reopened, _, _, _, err := decodeDraft(saved)
	if err != nil || !sameRemoteDraft(reopened, draft) || reopened.Subject != "Current subject" || reopened.To != "friend@example.com" || reopened.CC != "copy@example.com" || reopened.BCC != "hidden@example.com" || reopened.ReplyTo != "reply@example.com" || reopened.InReplyTo != "<parent@example.com>" {
		t.Fatalf("resave changed draft: %+v err=%v", reopened, err)
	}
	letter, err := Parse(bytes.NewReader(saved), Message{Subject: reopened.Subject})
	if err != nil || letter.Subject != "Current subject" || !strings.Contains(letter.Body, "Keep this useful HTML") {
		t.Fatalf("saved draft unreadable: %+v err=%v", letter, err)
	}
}

func TestDraftMIMEAlternativeSelectionPreservesPlainWhitespace(t *testing.T) {
	for _, tc := range []struct{ name, plain, html, want string }{
		{"blank plain alternative", " \t\r\n", "<p>Keep useful HTML</p>", "HTML"},
		{"meaningful plain alternative", "  Keep  plain\r\n\r\n", "<p>Other text</p>", "  Keep  plain\n\n"},
		{"blank plain and HTML", " \t\r\n", "", " \t\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte("Subject: Current subject\r\nMIME-Version: 1.0\r\nContent-Type: multipart/alternative; boundary=b\r\n\r\n--b\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" + tc.plain + "\r\n--b\r\nContent-Type: text/html; charset=utf-8\r\n\r\n" + tc.html + "\r\n--b--\r\n")
			got, _, _, warning, err := decodeDraft(raw)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "HTML" {
				if !strings.Contains(got.Body, "Keep useful HTML") || warning == "" {
					t.Fatalf("useful HTML lost: body=%q warning=%q", got.Body, warning)
				}
			} else if got.Body != tc.want || warning != "" {
				t.Fatalf("plain whitespace changed: body=%q warning=%q", got.Body, warning)
			}
		})
	}
}

func TestDraftMIMEAttachmentMediaParameters(t *testing.T) {
	original := Draft{Subject: "Current subject", Body: "Keep this", Attachments: []Attachment{{Name: "notes.txt", ContentType: `text/plain; format=flowed; charset="utf-8"`, ContentID: "notes@example.com", Data: []byte("  notes\n")}}}
	raw, err := EncodeDraft("person@example.com", original, "draft123", "operation123")
	if err != nil {
		t.Fatal(err)
	}
	got, _, _, _, err := decodeDraft(raw)
	if err != nil || !sameRemoteDraft(got, original) {
		t.Fatalf("unchanged attachment conflicts: %+v err=%v", got, err)
	}
	kind, params, err := mime.ParseMediaType(got.Attachments[0].ContentType)
	if err != nil || kind != "text/plain" || params["charset"] != "utf-8" || params["format"] != "flowed" {
		t.Fatalf("attachment media parameters lost: %q err=%v", got.Attachments[0].ContentType, err)
	}
}

func TestDraftMIMEImportedTextAttachmentResavesDecodedCharset(t *testing.T) {
	raw := []byte("Subject: Current subject\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nKeep this\r\n--b\r\nContent-Type: text/plain; charset=iso-8859-1; format=flowed\r\nContent-Disposition: attachment; filename=notes.txt\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\ncaf=E9\r\n--b--\r\n")
	draft, _, _, _, err := decodeDraft(raw)
	if err != nil || len(draft.Attachments) != 1 || string(draft.Attachments[0].Data) != "café" {
		t.Fatalf("text attachment import failed: %+v err=%v", draft, err)
	}
	saved, err := EncodeDraft("person@example.com", draft, "draft123", "operation123")
	if err != nil {
		t.Fatalf("decoded attachment cannot resave: %v", err)
	}
	reopened, _, _, _, err := decodeDraft(saved)
	if err != nil || !sameRemoteDraft(reopened, draft) || reopened.Subject != "Current subject" || reopened.Body != "Keep this" || string(reopened.Attachments[0].Data) != "café" {
		t.Fatalf("text attachment changed after resave: %+v err=%v", reopened, err)
	}
	_, params, err := mime.ParseMediaType(reopened.Attachments[0].ContentType)
	if err != nil || params["charset"] != "utf-8" || params["format"] != "flowed" {
		t.Fatalf("media parameters do not describe decoded content: %q err=%v", reopened.Attachments[0].ContentType, err)
	}
}

func TestSameRemoteDraftCanonicalSemanticsKeepRealEditsConflicting(t *testing.T) {
	original := Draft{To: "Friend <friend@example.com>", Subject: "Current subject", Body: "  Keep  this\n\n", Attachments: []Attachment{{Name: "notes.txt", ContentType: `text/plain; charset=utf-8; name="notes.txt"`, Data: []byte("notes")}}}
	canonical := original
	canonical.To = `"Friend" <friend@example.com>`
	canonical.Subject = " Current subject\t"
	canonical.Body = "  Keep  this\r\n\r\n"
	canonical.Attachments = []Attachment{{Name: "notes.txt", ContentType: `TEXT/PLAIN; NAME=notes.txt; CHARSET="UTF-8"`, Data: []byte("notes")}}
	if !sameRemoteDraft(canonical, original) {
		t.Fatal("benign header/media encoding differences conflict")
	}
	for _, change := range []struct {
		name string
		edit func(*Draft)
	}{
		{"body indentation", func(d *Draft) { d.Body = " Keep  this\n\n" }},
		{"body spacing", func(d *Draft) { d.Body = "  Keep this\n\n" }},
		{"body trailing newline", func(d *Draft) { d.Body = "  Keep  this\n" }},
		{"subject text", func(d *Draft) { d.Subject = "Old subject" }},
		{"subject internal spacing", func(d *Draft) { d.Subject = "Current  subject" }},
		{"media parameter value", func(d *Draft) { d.Attachments[0].ContentType = `text/plain; charset=utf-8; name="Notes.txt"` }},
		{"attachment bytes", func(d *Draft) { d.Attachments[0].Data = []byte("changed") }},
	} {
		t.Run(change.name, func(t *testing.T) {
			changed := original
			changed.Attachments = append([]Attachment(nil), original.Attachments...)
			change.edit(&changed)
			if sameRemoteDraft(changed, original) {
				t.Fatal("real content edit accepted as unchanged")
			}
		})
	}
}

// Outlook names a recipient saved without a display name by its address, and
// lists attachments as the base attachment type, whose $select reaches
// contentId only through a cast. A draft to a bare address with an inline
// image must save and read back unchanged, as it does against real Outlook.
func TestMicrosoftDraftReadsBackAsOutlookStoresIt(t *testing.T) {
	var mu sync.Mutex
	var stored map[string]any
	var attachment graphFileAttachment
	g, _ := graphFixture(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		path := r.URL.Path
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(path, "/mailFolders/drafts/messages") && stored == nil:
			json.NewEncoder(w).Encode(map[string]any{"value": []any{}})
		case r.Method == http.MethodPost && strings.HasSuffix(path, "/me/messages"):
			if err := json.NewDecoder(r.Body).Decode(&stored); err != nil {
				t.Error(err)
			}
			for _, field := range []string{"toRecipients", "ccRecipients", "bccRecipients", "replyTo"} {
				for _, recipient := range stored[field].([]any) {
					address := recipient.(map[string]any)["emailAddress"].(map[string]any)
					if address["name"] == "" {
						address["name"] = address["address"]
					}
				}
			}
			stored["id"], stored["isDraft"], stored["changeKey"], stored["@odata.etag"] = "draft-1", true, "revision1", `W/"revision1"`
			json.NewEncoder(w).Encode(stored)
		case r.Method == http.MethodPost && strings.HasSuffix(path, "/attachments"):
			if err := json.NewDecoder(r.Body).Decode(&attachment); err != nil {
				t.Error(err)
			}
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodGet && strings.HasSuffix(path, "/attachments"):
			fields := strings.Split(r.URL.Query().Get("$select"), ",")
			if slices.Contains(fields, "contentId") {
				w.WriteHeader(http.StatusBadRequest)
				io.WriteString(w, `{"error":{"code":"BadRequest","message":"Could not find a property named 'contentId' on type 'microsoft.graph.attachment'."}}`)
				return
			}
			item := map[string]any{"@odata.type": "#microsoft.graph.fileAttachment", "id": "attachment-1", "name": attachment.Name, "contentType": attachment.ContentType, "size": len(attachment.ContentBytes)}
			if slices.Contains(fields, "microsoft.graph.fileAttachment/contentId") {
				item["contentId"] = attachment.ContentID
			}
			json.NewEncoder(w).Encode(map[string]any{"value": []any{item}})
		case r.Method == http.MethodGet && strings.HasSuffix(path, "/attachments/attachment-1/$value"):
			w.Write(attachment.ContentBytes)
		case r.Method == http.MethodGet && stored != nil:
			json.NewEncoder(w).Encode(stored)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	image := []byte("\x89PNG\r\n\x1a\nimage")
	draft := Draft{To: "friend@example.com", Subject: "Picture", Body: "See below", Attachments: []Attachment{{Name: "dot.png", ContentType: "image/png", ContentID: "dot", Data: image}}}
	saved, err := g.SaveDraft(DraftWrite{Key: "draft123", Operation: "operation123", Draft: draft})
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if to, err := mail.ParseAddress(saved.Draft.To); err != nil || to.Name != "" || to.Address != "friend@example.com" {
		t.Fatalf("recipient read back as %q", saved.Draft.To)
	}
	if len(saved.Draft.Attachments) != 1 || saved.Draft.Attachments[0].ContentID != "dot" || !bytes.Equal(saved.Draft.Attachments[0].Data, image) {
		t.Fatalf("inline image read back as %+v", saved.Draft.Attachments)
	}
}

func TestMicrosoftDraftTextReadbackReplacesWithoutFalseConflict(t *testing.T) {
	var mu sync.Mutex
	messages := map[string]map[string]any{}
	creates := 0
	response := func(r *http.Request, stored map[string]any) map[string]any {
		out := make(map[string]any, len(stored))
		for name, value := range stored {
			out[name] = value
		}
		if !strings.Contains(r.Header.Get("Prefer"), `outlook.body-content-type="text"`) {
			body := stored["body"].(map[string]any)["content"].(string)
			out["body"] = map[string]string{"contentType": "html", "content": "<html><body>" + html.EscapeString(body) + "</body></html>"}
		}
		return out
	}
	g, _ := graphFixture(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if !strings.Contains(r.Header.Get("Prefer"), `IdType="ImmutableId"`) {
			t.Error("draft request lost immutable IDs")
		}
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/me/messages"):
			var stored map[string]any
			if err := json.NewDecoder(r.Body).Decode(&stored); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			creates++
			id := fmt.Sprintf("draft-%d", creates)
			stored["id"], stored["isDraft"] = id, true
			stored["changeKey"], stored["@odata.etag"] = "revision1", `W/"revision1"`
			messages[id] = stored
			json.NewEncoder(w).Encode(response(r, stored))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/attachments"):
			json.NewEncoder(w).Encode(map[string]any{"value": []any{}})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/messages"):
			items := []any{}
			filter := r.URL.Query().Get("$filter")
			for _, stored := range messages {
				matches := !strings.Contains(filter, "singleValueExtendedProperties")
				for _, property := range stored["singleValueExtendedProperties"].([]any) {
					p := property.(map[string]any)
					if p["id"] == graphOperationProperty && strings.Contains(filter, p["value"].(string)) {
						matches = true
					}
				}
				if matches {
					items = append(items, response(r, stored))
				}
			}
			json.NewEncoder(w).Encode(map[string]any{"value": items})
		default:
			id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			stored := messages[id]
			if stored == nil {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			if r.Method == http.MethodGet {
				json.NewEncoder(w).Encode(response(r, stored))
				return
			}
			if r.Method == http.MethodDelete && r.Header.Get("If-Match") == stored["@odata.etag"] {
				delete(messages, id)
				w.WriteHeader(http.StatusNoContent)
				return
			}
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusPreconditionFailed)
		}
	})
	write := DraftWrite{Key: "draft123", Operation: "operation123", Draft: Draft{Subject: "Old subject", Body: ""}}
	first, err := g.SaveDraft(write)
	if err != nil {
		t.Fatalf("initial empty draft: %v", err)
	}
	write.Ref, write.Operation = first.Ref, "operation456"
	write.Draft = Draft{To: "Friend <friend@example.com>", CC: "copy@example.com", BCC: "hidden@example.com", ReplyTo: "reply@example.com", InReplyTo: "<parent@example.com>", Subject: " Current subject ", Body: "  Keep  this\n\n"}
	saved, err := g.SaveDraft(write)
	if err != nil || !sameRemoteDraft(saved.Draft, write.Draft) || saved.Draft.Subject != write.Draft.Subject || saved.Draft.Body != write.Draft.Body {
		t.Fatalf("plain draft changed after Graph readback: %+v err=%v", saved, err)
	}
	listed, err := g.ListDrafts()
	if err != nil || len(listed) != 1 || listed[0].Ref.ID != saved.Ref.ID || !sameRemoteDraft(listed[0].Draft, write.Draft) {
		t.Fatalf("predecessor retained or list content converted: %+v err=%v", listed, err)
	}
	write.Retry = true
	reconciled, err := g.SaveDraft(write)
	if err != nil || reconciled.Ref.ID != saved.Ref.ID || !sameRemoteDraft(reconciled.Draft, write.Draft) {
		t.Fatalf("plain draft retry conflicts: %+v err=%v", reconciled, err)
	}
	var ordinary graphDraftMessage
	if err := g.json(http.MethodGet, "/me/messages/"+saved.Ref.ID, nil, &ordinary); err != nil || ordinary.Body.ContentType != "html" {
		t.Fatalf("draft preference leaked to ordinary reads: %+v err=%v", ordinary, err)
	}
	if sameRemoteDraft(ordinary.remote().Draft, write.Draft) {
		t.Fatal("fixture did not exercise lossy default HTML conversion")
	}
	mu.Lock()
	messages[saved.Ref.ID]["body"] = map[string]any{"contentType": "Text", "content": "Remote edit"}
	mu.Unlock()
	if _, err := g.SaveDraft(write); !errors.Is(err, ErrDraftConflict) {
		t.Fatalf("real remote body edit accepted as unchanged: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(messages) != 1 || creates != 2 {
		t.Fatalf("unexpected surviving drafts=%d creates=%d", len(messages), creates)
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
	w := DraftWrite{Key: "local123", Operation: "operation123", Draft: Draft{BCC: "blind@example.com", Subject: "Old subject", Body: ""}}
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
	w = DraftWrite{Key: w.Key, Operation: "operation456", Ref: first.Ref, Draft: Draft{BCC: "blind@example.com", Subject: " Current subject \t", Body: "  edited draft\n\n", Attachments: []Attachment{{Name: "notes.txt", ContentType: `text/plain; charset="utf-8"; format=flowed`, Data: []byte("notes")}}}}
	second, err := g.SaveDraft(w)
	if err != nil {
		t.Fatal(err)
	}
	opened, err := g.LoadDraft(second.Ref)
	if err != nil || opened.Draft.Subject != w.Draft.Subject || opened.Draft.Body != w.Draft.Body || !sameRemoteDraft(opened.Draft, w.Draft) {
		t.Fatalf("reopen: %+v %v", opened, err)
	}
	listed, err := g.ListDrafts()
	if err != nil || len(listed) != 1 || listed[0].Ref.ID != second.Ref.ID || listed[0].Draft.Subject != w.Draft.Subject {
		t.Fatalf("predecessor retained or subject changed in listing: %+v err=%v", listed, err)
	}
	w.Retry = true
	if retried, err := g.SaveDraft(w); err != nil || retried.Ref.ID != second.Ref.ID || !sameRemoteDraft(retried.Draft, w.Draft) {
		t.Fatalf("replacement reconciliation changed content: %+v err=%v", retried, err)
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

// Gmail's web client stores drafts in the Drafts mailbox without \Draft.
func TestGmailListsAndLoadsWebDraftWithoutDraftFlag(t *testing.T) {
	listener, dial := testTLS(t)
	raw := []byte("Subject: Written on the web\r\nTo: friend@example.com\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nWeb body\r\n")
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
					switch {
					case strings.HasPrefix(upper, "CAPABILITY"):
						fmt.Fprint(c, "* CAPABILITY IMAP4rev1 UIDPLUS X-GM-EXT-1\r\n")
					case strings.HasPrefix(upper, "LIST"):
						fmt.Fprint(c, "* LIST (\\Drafts) \"/\" \"[Gmail]/Drafts\"\r\n")
					case strings.HasPrefix(upper, "SELECT"):
						fmt.Fprint(c, "* FLAGS (\\Seen \\Draft \\Deleted)\r\n* 1 EXISTS\r\n* OK [UIDVALIDITY 1] stable\r\n")
					case strings.HasPrefix(upper, "UID SEARCH"):
						fmt.Fprint(c, "* SEARCH")
						// The message lacks \Draft and has no Poste operation header.
						if !strings.Contains(" "+upper+" ", " DRAFT ") && !strings.Contains(upper, "HEADER") {
							fmt.Fprint(c, " 9")
						}
						fmt.Fprint(c, "\r\n")
					case strings.HasPrefix(upper, "UID FETCH"):
						section, payload := "BODY[]<0>", raw
						if strings.Contains(upper, "HEADER") {
							section = "BODY[HEADER]"
							payload = raw[:bytes.Index(raw, []byte("\r\n\r\n"))+4]
						}
						fmt.Fprintf(c, "* 1 FETCH (UID 9 FLAGS (\\Seen) X-GM-MSGID 4242 RFC822.SIZE %d INTERNALDATE \"02-Jan-2026 00:00:00 +0000\" %s {%d}\r\n", len(raw), section, len(payload))
						c.Write(payload)
						fmt.Fprint(c, ")\r\n")
					}
					fmt.Fprintf(c, "%s OK completed\r\n", tag)
				}
			}(conn)
		}
	}()
	t.Cleanup(func() { listener.Close(); <-stop })
	g := &Gmail{Email: "person@example.com", Password: "test", dialTLS: dial}
	defer g.Close()
	listed, err := g.ListDrafts()
	if err != nil || len(listed) != 1 || listed[0].Ref.ID != "4242" {
		t.Fatalf("web draft missing from draft list: %+v err=%v", listed, err)
	}
	loaded, err := g.LoadDraft(listed[0].Ref)
	if err != nil || strings.TrimSpace(loaded.Draft.Body) != "Web body" || loaded.Draft.Subject != "Written on the web" {
		t.Fatalf("web draft could not be opened: %+v err=%v", loaded, err)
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

// Every command costs Gmail a third of a second; finding the Drafts mailbox
// again for each draft operation doubled the cost of the short ones.
func TestGmailDraftOperationsFindTheDraftsMailboxOnce(t *testing.T) {
	script, g := serveScriptedIMAP(t, "IMAP4rev1 UIDPLUS", func(conn net.Conn, command string) bool {
		switch {
		case strings.HasPrefix(command, "LIST "):
			fmt.Fprint(conn, "* LIST (\\HasNoChildren) \"/\" \"INBOX\"\r\n* LIST (\\Drafts) \"/\" \"[Gmail]/Drafts\"\r\n")
		case strings.HasPrefix(command, "SELECT "):
			fmt.Fprint(conn, "* FLAGS (\\Seen \\Draft \\Deleted)\r\n* 0 EXISTS\r\n* OK [UIDVALIDITY 1] stable\r\n")
		case strings.HasPrefix(command, "UID SEARCH"):
			fmt.Fprint(conn, "* SEARCH\r\n")
		default:
			return false
		}
		return true
	})
	for range 3 {
		if drafts, err := g.ListDrafts(); err != nil || len(drafts) != 0 {
			t.Fatalf("drafts: %v %v", drafts, err)
		}
	}
	lists := 0
	for _, command := range script.sent() {
		if strings.HasPrefix(command, "LIST ") {
			lists++
		}
	}
	if lists != 1 {
		t.Fatalf("three draft listings looked the Drafts mailbox up %d times", lists)
	}
}

// A saved account goes online from the folders it remembers: neither signing
// in nor its first draft operation may spend a command on listing them. Once
// they are listed, the listing is what counts.
func TestGmailResumesFromRememberedFolders(t *testing.T) {
	script, g := serveScriptedIMAP(t, "IMAP4rev1 UIDPLUS", func(conn net.Conn, command string) bool {
		switch {
		case strings.HasPrefix(command, "LIST "):
			fmt.Fprint(conn, "* LIST (\\HasNoChildren) \"/\" \"INBOX\"\r\n* LIST (\\Drafts) \"/\" \"[Gmail]/Brouillons\"\r\n")
		case strings.HasPrefix(command, "SELECT "):
			fmt.Fprint(conn, "* FLAGS (\\Seen \\Draft \\Deleted)\r\n* 0 EXISTS\r\n* OK [UIDVALIDITY 1] stable\r\n")
		case strings.HasPrefix(command, "UID SEARCH"):
			fmt.Fprint(conn, "* SEARCH\r\n")
		default:
			return false
		}
		return true
	})
	remembered := []Folder{{"Inbox", "INBOX", FolderInbox}, {"Drafts", "[Gmail]/Drafts", FolderDrafts}}
	if err := g.Resume(remembered); err != nil {
		t.Fatal(err)
	}
	if sent := script.sent(); len(sent) != 0 {
		t.Fatalf("resuming sent %q", sent)
	}
	if _, err := g.ListDrafts(); err != nil {
		t.Fatal(err)
	}
	if sent := script.sent(); len(sent) == 0 || sent[0] != `SELECT "[Gmail]/Drafts"` {
		t.Fatalf("first draft listing after resuming sent %q", sent)
	}
	folders, err := g.Folders()
	if err != nil || len(folders) != 2 {
		t.Fatalf("folders: %v %v", folders, err)
	}
	if _, err := g.ListDrafts(); err != nil {
		t.Fatal(err)
	}
	selected := ""
	for _, command := range script.sent() {
		if strings.HasPrefix(command, "SELECT ") {
			selected = command
		}
	}
	if selected != `SELECT "[Gmail]/Brouillons"` {
		t.Fatalf("after listing the folders, drafts were looked for with %q", selected)
	}
}
