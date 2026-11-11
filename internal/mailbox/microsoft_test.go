package mailbox

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func graphFixture(t *testing.T, handler http.HandlerFunc) (*Microsoft, *httptest.Server) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	g, err := NewMicrosoft(server.Client(), "person@example.com", filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	g.base = server.URL + "/v1.0"
	return g, server
}
func graphRaw(id string) graphMessage {
	m := graphMessage{ID: id, Subject: "Subject", ConversationID: "conversation", InternetMessageID: "<" + id + "@example.com>", ParentFolderID: "inbox", ReceivedDateTime: time.Date(2026, 1, 1, 1, 0, 0, 0, time.UTC)}
	m.From.EmailAddress.Name = "Sender"
	m.From.EmailAddress.Address = "sender@example.com"
	return m
}
func TestMicrosoftPagingIdentitySurvivesRestartAndMoves(t *testing.T) {
	var base string
	g, s := graphFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Prefer") != `IdType="ImmutableId"` {
			t.Error("missing immutable IDs")
		}
		if r.URL.Query().Get("cursor") == "opaque" {
			json.NewEncoder(w).Encode(map[string]any{"value": []graphMessage{graphRaw("two")}, "@odata.count": 2})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"value": []graphMessage{graphRaw("one")}, "@odata.count": 2, "@odata.nextLink": base + "/me/messages?cursor=opaque"})
	})
	base = s.URL + "/v1.0"
	first, err := g.List("inbox", "", 20)
	if err != nil {
		t.Fatal(err)
	}
	if first.Total != 2 || first.NextBefore == 0 || first.Messages[0].RemoteID != "one" {
		t.Fatalf("bad page: %+v", first)
	}
	restarted, err := NewMicrosoft(s.Client(), g.Email, g.index)
	if err != nil {
		t.Fatal(err)
	}
	restarted.base = g.base
	next, err := restarted.ListPage(context.Background(), "inbox", "", first.NextBefore, first.Validity, 20)
	if err != nil {
		t.Fatal(err)
	}
	if next.Messages[0].RemoteID != "two" || next.NextBefore != 0 {
		t.Fatal("lost opaque continuation")
	}
	same, err := restarted.message(graphRaw("one"))
	if err != nil || same.UID != first.Messages[0].UID {
		t.Fatal("identity changed after restart")
	}
	if _, err = restarted.ListPage(context.Background(), "sent", "", first.NextBefore, first.Validity, 20); err != ErrMailboxChanged {
		t.Fatal("cursor crossed folders")
	}
	if _, err = restarted.ListPage(context.Background(), "inbox", "", first.NextBefore, first.Validity+1, 20); err != ErrMailboxChanged {
		t.Fatal("stale validity accepted")
	}
}
func TestMicrosoftReadUsesMIMEAndDoesNotMarkRead(t *testing.T) {
	g, _ := graphFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || !strings.HasSuffix(r.URL.Path, "/$value") {
			t.Errorf("read mutated mailbox: %s %s", r.Method, r.URL)
		}
		io.WriteString(w, "MIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=fixture\r\n\r\n--fixture\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nHello\r\n--fixture\r\nContent-Type: text/plain\r\nContent-Disposition: attachment; filename=note.txt\r\n\r\nAttachment\r\n--fixture--\r\n")
	})
	m, err := g.message(graphRaw("one"))
	if err != nil {
		t.Fatal(err)
	}
	letter, err := g.Read(context.Background(), "inbox", m)
	if err != nil {
		t.Fatal(err)
	}
	if !letter.Unread || letter.Body != "Hello" || len(letter.Attachments) != 1 || letter.Attachments[0].Name != "note.txt" {
		t.Fatalf("bad MIME result: %+v", letter)
	}
}
func TestMicrosoftMoveUndoAndFlags(t *testing.T) {
	state := graphRaw("stable")
	g, _ := graphFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "GET":
			json.NewEncoder(w).Encode(state)
		case "PATCH":
			var patch struct{ IsRead bool }
			json.NewDecoder(r.Body).Decode(&patch)
			state.IsRead = patch.IsRead
			json.NewEncoder(w).Encode(state)
		case "POST":
			var move struct{ DestinationID string }
			json.NewDecoder(r.Body).Decode(&move)
			state.ParentFolderID = move.DestinationID
			json.NewEncoder(w).Encode(state)
		default:
			t.Error("unexpected method")
		}
	})
	m, _ := g.message(state)
	flag, err := g.Apply(Mutation{Kind: MutationFlag, Message: m, Flag: FlagSeen, Value: true})
	if err != nil || !state.IsRead {
		t.Fatal("mark read", err)
	}
	if err = g.Undo(flag); err != nil || state.IsRead {
		t.Fatal("undo mark read", err)
	}
	moved, err := g.Apply(Mutation{Kind: MutationMove, Message: m, Destination: "trash"})
	if err != nil {
		t.Fatal(err)
	}
	if moved.Before.Folder != "inbox" || moved.After.Folder != "trash" || moved.Before.Message.UID != moved.After.Message.UID {
		t.Fatal("move lost identity")
	}
	if err = g.Undo(moved); err != nil || state.ParentFolderID != "inbox" {
		t.Fatal("move undo", err)
	}
	if err = g.Undo(moved); err != ErrUndoConflict {
		t.Fatal("undo ignored subsequent move", err)
	}
}
func TestMicrosoftSendPreservesBCCAndNeverRetries(t *testing.T) {
	var requests int
	g, _ := graphFixture(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		data, _ := io.ReadAll(r.Body)
		mime, err := base64.StdEncoding.DecodeString(string(data))
		if err != nil {
			t.Error(err)
		}
		if r.Method != "POST" || r.URL.Path != "/v1.0/me/sendMail" || r.Header.Get("Content-Type") != "text/plain" || !strings.Contains(string(mime), "hidden@example.com") {
			t.Error("invalid Graph MIME submission")
		}
		w.WriteHeader(503)
	})
	err := g.Send(Draft{To: "to@example.com", BCC: "hidden@example.com", Subject: "Subject", Body: "Hello"})
	if !errors.Is(err, ErrDeliveryUncertain) || requests != 1 {
		t.Fatal("uncertain send retried or unexplained", requests, err)
	}
}
func TestMicrosoftRejectsExternalContinuation(t *testing.T) {
	var leaked atomic.Int32
	external := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leaked.Add(1) }))
	defer external.Close()
	g, _ := graphFixture(t, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"value": []graphMessage{}, "@odata.nextLink": external.URL + "/steal"})
	})
	if _, err := g.List("inbox", "", 20); err == nil || leaked.Load() != 0 {
		t.Fatal("external nextLink accepted")
	}
}
func TestMicrosoftReadRetryHonorsCancellation(t *testing.T) {
	var requests atomic.Int32
	g, _ := graphFixture(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Retry-After", "5")
		w.WriteHeader(429)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := g.request(ctx, "GET", "/me/messages", "", nil); err == nil || requests.Load() != 1 {
		t.Fatal("throttle wait ignored cancellation")
	}
}
func TestMicrosoftSearchRejectsUnsupportedGmailOperators(t *testing.T) {
	for _, q := range []string{"label:foo", "in:trash", "is:unread from:sender@example.com"} {
		if _, _, err := graphQuery(q); err == nil {
			t.Fatal("silently changed query meaning", q)
		}
	}
	s, f, err := graphQuery("from:sender@example.com has:attachment")
	if err != nil || f != "" || !strings.Contains(s, "hasattachment:true") {
		t.Fatal(s, f, err)
	}
	_, f, err = graphQuery("is:unread")
	if err != nil || f != "isRead eq false" {
		t.Fatal(f, err)
	}
}

func TestMicrosoftAcceptedMoveWithoutReceiptIsStillSuccess(t *testing.T) {
	g, _ := graphFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			json.NewEncoder(w).Encode(graphRaw("one"))
			return
		}
		w.WriteHeader(201)
		io.WriteString(w, "{}")
	})
	m, _ := g.message(graphRaw("one"))
	receipt, err := g.Apply(Mutation{Kind: MutationMove, Message: m, Destination: "trash"})
	if err != nil || receipt.Undoable {
		t.Fatal("accepted move reported failed or invented undo", err)
	}
}
func TestMicrosoftFoldersUseArchiveAndKeepNestedFolders(t *testing.T) {
	g, _ := graphFixture(t, func(w http.ResponseWriter, r *http.Request) {
		tail := strings.TrimPrefix(r.URL.Path, "/v1.0/me/mailFolders")
		if tail == "" {
			json.NewEncoder(w).Encode(map[string]any{"value": []graphFolder{{ID: "inbox", DisplayName: "Localized Inbox"}, {ID: "archive", DisplayName: "Archive"}, {ID: "custom", DisplayName: "Projects", ChildFolderCount: 1}}})
			return
		}
		if strings.HasSuffix(tail, "/childFolders") {
			json.NewEncoder(w).Encode(map[string]any{"value": []graphFolder{{ID: "child", DisplayName: "Nested"}}})
			return
		}
		json.NewEncoder(w).Encode(graphFolder{ID: strings.TrimPrefix(tail, "/"), DisplayName: "Localized"})
	})
	folders, err := g.Folders()
	if err != nil {
		t.Fatal(err)
	}
	roles := map[string]FolderRole{}
	for _, f := range folders {
		roles[f.Path] = f.Role
	}
	if roles["archive"] != FolderAll || roles["child"] != FolderRegular || roles["graph:all"] != FolderAggregate || roles["graph:starred"] != FolderStarred {
		t.Fatal("incorrect folder roles", roles)
	}
	first, err := g.saveCursor("inbox", "/me/messages?cursor=one")
	if err != nil {
		t.Fatal(err)
	}
	again, err := g.saveCursor("inbox", "/me/messages?cursor=one")
	if err != nil || first != again {
		t.Fatal("refresh minted duplicate cursors")
	}
}
