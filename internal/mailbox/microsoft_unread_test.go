package mailbox

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestMicrosoftUnreadTraversesFoldersAndPagesWithoutAggregate(t *testing.T) {
	g, _ := graphFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("count request mutates mailbox: %s", r.Method)
		}
		if r.URL.Query().Get("$select") != "id,childFolderCount,unreadItemCount" && r.URL.Query().Get("cursor") == "" {
			t.Errorf("count request omitted unreadItemCount: %s", r.URL)
		}
		switch {
		case r.URL.Query().Get("cursor") == "next":
			json.NewEncoder(w).Encode(map[string]any{"value": []any{map[string]any{"id": "empty", "unreadItemCount": 0}, map[string]any{"id": "inbox", "unreadItemCount": 2}}})
		case r.URL.Path == "/v1.0/me/mailFolders/nested/childFolders":
			json.NewEncoder(w).Encode(map[string]any{"value": []any{map[string]any{"id": "child", "unreadItemCount": 5}}})
		case r.URL.Path == "/v1.0/me/mailFolders":
			json.NewEncoder(w).Encode(map[string]any{"value": []any{map[string]any{"id": "inbox", "unreadItemCount": 2}, map[string]any{"id": "nested", "unreadItemCount": 1, "childFolderCount": 1}, map[string]any{"id": "search", "unreadItemCount": 7}}, "@odata.nextLink": "/me/mailFolders?cursor=next"})
		default:
			t.Errorf("unexpected unread request %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	counts, err := g.UnreadCounts()
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]uint32{"inbox": 2, "nested": 1, "child": 5, "search": 7, "empty": 0} {
		if got, known := counts[path]; !known || got != want {
			t.Errorf("%s count=%d known=%v want=%d", path, got, known, want)
		}
	}
	if _, known := counts["graph:all"]; known {
		t.Fatal("search-folder overlap produced a false aggregate")
	}
}

func TestMicrosoftUnreadMissingCountDoesNotBecomeZero(t *testing.T) {
	g, _ := graphFixture(t, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"value": []any{map[string]any{"id": "inbox"}}})
	})
	counts, err := g.UnreadCounts()
	if err == nil || counts != nil {
		t.Fatalf("missing unread count became zero: %v %v", counts, err)
	}
}

func TestMicrosoftUnreadRejectsContinuationLoop(t *testing.T) {
	g, _ := graphFixture(t, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"value": []any{}, "@odata.nextLink": "/me/mailFolders?$top=100&$select=id,childFolderCount,unreadItemCount"})
	})
	if _, err := g.UnreadCounts(); err == nil {
		t.Fatal("repeated continuation did not fail")
	}
}
