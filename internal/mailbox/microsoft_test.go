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

// graphFolderServer answers the well-known folder lookups and the folder walk.
// batch decides what a $batch request gets; nil serves every lookup in it.
func graphFolderServer(t *testing.T, batch func(w http.ResponseWriter) bool) (g *Microsoft, requests *atomic.Int32, lookups *atomic.Int32) {
	t.Helper()
	requests, lookups = new(atomic.Int32), new(atomic.Int32)
	folder := func(key string) (graphFolder, bool) {
		if key == "archive" {
			return graphFolder{}, false // this mailbox has no archive
		}
		return graphFolder{ID: "id-" + key, DisplayName: "Localized " + key}, true
	}
	g, _ = graphFixture(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		tail := strings.TrimPrefix(r.URL.Path, "/v1.0")
		switch {
		case r.Method == "POST" && tail == "/$batch":
			if batch != nil && batch(w) {
				return
			}
			var body struct {
				Requests []struct {
					ID, Method, URL string
					Headers         map[string]string
				}
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			var responses []map[string]any
			for _, request := range body.Requests {
				if request.Method != "GET" || request.Headers["Prefer"] != `IdType="ImmutableId"` {
					t.Errorf("batched lookup %s %s lacks immutable IDs: %v", request.Method, request.URL, request.Headers)
				}
				key := strings.TrimPrefix(strings.SplitN(request.URL, "?", 2)[0], "/me/mailFolders/")
				if f, exists := folder(key); exists {
					responses = append(responses, map[string]any{"id": request.ID, "status": 200, "body": f})
				} else {
					responses = append(responses, map[string]any{"id": request.ID, "status": 404, "body": map[string]any{"error": map[string]string{"code": "ErrorItemNotFound"}}})
				}
			}
			json.NewEncoder(w).Encode(map[string]any{"responses": responses})
		case r.Method == "GET" && tail == "/me/mailFolders":
			json.NewEncoder(w).Encode(map[string]any{"value": []graphFolder{{ID: "id-inbox", DisplayName: "Posteingang"}, {ID: "id-sentitems", DisplayName: "Gesendet"}, {ID: "id-projects", DisplayName: "Projects"}}})
		case r.Method == "GET" && strings.HasPrefix(tail, "/me/mailFolders/"):
			lookups.Add(1)
			if f, exists := folder(strings.TrimPrefix(tail, "/me/mailFolders/")); exists {
				json.NewEncoder(w).Encode(f)
			} else {
				w.WriteHeader(http.StatusNotFound)
				io.WriteString(w, `{"error":{"code":"ErrorItemNotFound"}}`)
			}
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	return g, requests, lookups
}

func requireGraphFolderRoles(t *testing.T, g *Microsoft) {
	t.Helper()
	folders, err := g.Folders()
	if err != nil {
		t.Fatal(err)
	}
	roles := map[string]FolderRole{}
	for _, f := range folders {
		roles[f.Path] = f.Role
	}
	if roles["id-inbox"] != FolderInbox || roles["id-sentitems"] != FolderSent || roles["id-projects"] != FolderRegular || len(folders) != 5 {
		t.Fatalf("folder roles: %v", roles)
	}
}

// Graph answers each request about a quarter of a second after it is sent; six
// folder lookups one after another were most of a two-second folder listing.
func TestMicrosoftFolderListingTakesTwoRequests(t *testing.T) {
	g, requests, lookups := graphFolderServer(t, nil)
	requireGraphFolderRoles(t, g)
	if requests.Load() != 2 || lookups.Load() != 0 {
		t.Fatalf("folder listing took %d requests, %d of them single lookups", requests.Load(), lookups.Load())
	}
}

func TestMicrosoftFolderListingSurvivesARefusedBatch(t *testing.T) {
	for name, refuse := range map[string]func(http.ResponseWriter) bool{
		"batch rejected": func(w http.ResponseWriter) bool {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":{"code":"BadRequest"}}`)
			return true
		},
		"one lookup throttled": func(w http.ResponseWriter) bool {
			json.NewEncoder(w).Encode(map[string]any{"responses": []map[string]any{
				{"id": "inbox", "status": 200, "body": graphFolder{ID: "id-inbox"}},
				{"id": "sentitems", "status": 429, "body": map[string]any{}},
			}})
			return true
		},
	} {
		t.Run(name, func(t *testing.T) {
			g, _, lookups := graphFolderServer(t, refuse)
			requireGraphFolderRoles(t, g)
			if lookups.Load() != int32(len(graphWellKnownFolders)) {
				t.Fatalf("fallback made %d single lookups", lookups.Load())
			}
		})
	}
}
