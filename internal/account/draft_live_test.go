package account

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hacke-rc/poste/internal/mailbox"
)

// TestLiveDraftInvariants checks real accounts for the failures fakes cannot
// reproduce: provider behavior such as Gmail's web client omitting \Draft.
// It is read-only and skipped unless POSTE_LIVE_DRAFT_ACCOUNTS lists account
// keys (comma-separated, e.g. "me@gmail.com,microsoft:me@outlook.com") or is
// "all" for every registered account. `make check-live-drafts` runs it; the
// pre-commit hook runs it whenever draft or provider code is staged.
func TestLiveDraftInvariants(t *testing.T) {
	keys := strings.TrimSpace(os.Getenv("POSTE_LIVE_DRAFT_ACCOUNTS"))
	if keys == "" {
		t.Skip("set POSTE_LIVE_DRAFT_ACCOUNTS to check real accounts (read-only)")
	}
	if keys == "all" {
		registry, err := Accounts()
		if err != nil {
			t.Fatalf("accounts: %v", err)
		}
		var all []string
		for _, identity := range registry.Accounts {
			all = append(all, identity.Key())
		}
		if len(all) == 0 {
			t.Skip("no registered accounts")
		}
		keys = strings.Join(all, ",")
	}
	for _, key := range strings.Split(keys, ",") {
		key = strings.TrimSpace(key)
		t.Run(key, func(t *testing.T) {
			service, err := OpenService(key)
			if err != nil {
				t.Fatalf("open account: %v", err)
			}
			if closer, ok := service.(interface{ Close() }); ok {
				defer closer.Close()
			}
			drafts, ok := service.(mailbox.DraftService)
			if !ok {
				t.Fatal("provider does not support synchronized drafts")
			}
			folders, err := service.Folders()
			if err != nil {
				t.Fatalf("folders: %v", err)
			}
			folder := ""
			for _, f := range folders {
				if f.Role == mailbox.FolderDrafts {
					folder = f.Path
				}
			}
			if folder == "" {
				t.Fatal("provider exposes no Drafts mailbox")
			}
			started := time.Now()
			remote, err := drafts.ListDrafts()
			if err != nil {
				t.Fatalf("list drafts: %v", err)
			}
			// Enter lists drafts synchronously; a slow listing is a broken editor.
			if elapsed := time.Since(started); elapsed > 20*time.Second {
				t.Errorf("listing %d drafts took %s; Enter would stall", len(remote), elapsed.Round(time.Second))
			}
			page, err := service.ListPage(context.Background(), folder, "", 0, 0, mailbox.PageSize)
			if err != nil {
				t.Fatalf("list Drafts mailbox: %v", err)
			}
			// Every visible Drafts row must be the provider draft Enter opens.
			for _, row := range page.Messages {
				found := false
				for _, item := range remote {
					if draftMatchesMessage(item.Ref, folder, row) || draftOperationMatches(row, item) {
						found = true
						break
					}
				}
				if !found {
					t.Errorf("Drafts row uid=%d gmail=%q graph=%.12q is missing from ListDrafts; Enter reports it out of date", row.UID, row.GmailID, row.RemoteID)
				}
			}
			records, err := DraftRecords(key)
			if err != nil {
				t.Fatalf("local drafts: %v", err)
			}
			for _, r := range records {
				if r.Pending != nil && r.Pending.Retry {
					landed := false
					for _, item := range remote {
						if item.Operation == r.Pending.Operation {
							landed = true
						}
					}
					if never, err := draftWriteNeverLanded(drafts, *r.Pending); err == nil && never && !landed {
						t.Errorf("draft %s has a journal the provider never received and was not retried (%s)", r.ID, r.SyncError)
					}
				}
				if r.DeleteRemote && time.Since(r.Updated) > time.Hour {
					t.Errorf("discarded draft %s still awaits remote cleanup after %s: %s", r.ID, time.Since(r.Updated).Round(time.Minute), r.SyncError)
				}
			}
			t.Logf("%d provider drafts, %d Drafts rows checked, %d local records", len(remote), len(page.Messages), len(records))
		})
	}
}
