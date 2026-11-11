package background

import (
	"testing"

	"poste/internal/mailbox"
)

func TestSyncInboxWarmsPagesAndBodiesOnce(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store, err := mailbox.OpenStore("demo@example.com")
	if err != nil {
		t.Fatal(err)
	}
	service := mailbox.NewCache(mailbox.WithStore(mailbox.NewDemo(), store))
	folders, err := service.Folders()
	if err != nil {
		t.Fatal(err)
	}
	inbox := ""
	for _, folder := range folders {
		if folder.Role == mailbox.FolderInbox {
			inbox = folder.Path
		}
	}
	first, err := syncInbox(service, store, inbox, defaultBodyBudget, nil)
	if err != nil || first.Messages == 0 || first.Downloaded == 0 || first.Failed != 0 {
		t.Fatalf("first sync=%#v err=%v", first, err)
	}
	page, _, err := store.Page(inbox, "", 0)
	if err != nil || len(page.Messages) == 0 {
		t.Fatal("recent page was not cached")
	}
	letter, err := store.Letter(inbox, page.Messages[0])
	if err != nil || !letter.HTMLKnown {
		t.Fatal("recent body was not cached")
	}
	second, err := syncInbox(service, store, inbox, defaultBodyBudget, nil)
	if err != nil || second.Downloaded != 0 || second.Cached != second.Messages {
		t.Fatalf("repeat sync=%#v err=%v", second, err)
	}
}
