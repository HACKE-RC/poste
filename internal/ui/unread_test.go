package ui

import (
	"errors"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
)

func runUnreadCommand(t *testing.T, m *Model, command tea.Cmd) {
	t.Helper()
	if command == nil {
		return
	}
	switch result := command().(type) {
	case tea.BatchMsg:
		for _, child := range result {
			runUnreadCommand(t, m, child)
		}
	case unreadResult:
		runUnreadCommand(t, m, m.acceptUnread(result))
	default:
		t.Fatalf("unexpected unread command result %T", result)
	}
}

func TestUnreadBadgesKeepAccountInboxCountsSeparate(t *testing.T) {
	first, second := mailbox.NewDemo(), mailbox.NewDemo()
	folders, err := first.Folders()
	if err != nil {
		t.Fatal(err)
	}
	page, err := second.List("INBOX", "is:unread", 20)
	if err != nil {
		t.Fatal(err)
	}
	for _, message := range page.Messages {
		if err := second.Flag("INBOX", message, mailbox.FlagSeen, true); err != nil {
			t.Fatal(err)
		}
	}
	m := Model{demo: true, email: "first@example.com", online: true, service: first, folders: folders,
		identities:   []account.Identity{{Email: "first@example.com"}, {Email: "second@example.com"}},
		accountViews: map[string]*Model{"second@example.com": {demo: true, email: "second@example.com", online: true, service: second, folders: folders}},
	}
	if got := m.accountUnreadBadge(allAccountsKey); got != "?" {
		t.Fatalf("unloaded aggregate=%s", got)
	}
	runUnreadCommand(t, &m, m.refreshUnread())
	if got := m.accountUnreadBadge("second@example.com"); got != "0" {
		t.Fatalf("known zero=%s", got)
	}
	if got := m.accountUnreadBadge(allAccountsKey); got != "3" {
		t.Fatalf("labels double counted=%s", got)
	}
	if got := m.folderUnreadBadge("Starred"); got != "2" {
		t.Fatalf("folder unread=%s", got)
	}
	if err := first.Flag("INBOX", mailbox.Message{UID: 9, Validity: 1}, mailbox.FlagSeen, true); err != nil {
		t.Fatal(err)
	}
	refresh := m.invalidateUnread()
	if got := m.folderUnreadBadge("INBOX"); got != "?" {
		t.Fatalf("invalidated count=%s", got)
	}
	if got := m.accountUnreadBadge("second@example.com"); got != "0" {
		t.Fatalf("other account invalidated=%s", got)
	}
	runUnreadCommand(t, &m, refresh)
	if got := m.accountUnreadBadge(allAccountsKey); got != "2" {
		t.Fatalf("mark-read aggregate=%s", got)
	}
	if err := first.Move("INBOX", mailbox.Message{UID: 7, Validity: 1}, "Trash"); err != nil {
		t.Fatal(err)
	}
	runUnreadCommand(t, &m, m.invalidateUnread())
	if got := m.folderUnreadBadge("Trash"); got != "1" {
		t.Fatalf("move destination=%s", got)
	}
	if got := m.accountUnreadBadge(allAccountsKey); got != "1" {
		t.Fatalf("move aggregate=%s", got)
	}
}

func TestUnreadDropsResponseStartedBeforeMutation(t *testing.T) {
	demo := mailbox.NewDemo()
	folders, _ := demo.Folders()
	m := Model{demo: true, email: "first@example.com", online: true, service: demo, folders: folders}
	old := m.refreshUnread()().(unreadResult)
	if err := demo.Flag("INBOX", mailbox.Message{UID: 9, Validity: 1}, mailbox.FlagSeen, true); err != nil {
		t.Fatal(err)
	}
	refresh := m.invalidateUnread()
	replacement := m.acceptUnread(old)
	if got := m.folderUnreadBadge("INBOX"); got != "?" {
		t.Fatalf("old reply restored stale count=%s", got)
	}
	runUnreadCommand(t, &m, refresh)
	runUnreadCommand(t, &m, replacement)
	m.acceptUnread(old)
	if got := m.folderUnreadBadge("INBOX"); got != "2" {
		t.Fatalf("old reply replaced fresh count=%s", got)
	}
}

func TestUnreadCachedZeroAndUnknownRemainDistinct(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store, err := mailbox.OpenStore("first@example.com")
	if err != nil {
		t.Fatal(err)
	}
	folders := []mailbox.Folder{{Name: "Inbox", Path: "INBOX", Role: mailbox.FolderInbox}}
	store.SaveFolders(folders)
	store.SaveUnreadCounts(map[string]uint32{"INBOX": 0})
	// Keep a provider service available without making network or keyring calls.
	m := Model{email: "first@example.com", online: true, service: mailbox.WithStore(mailbox.Offline{}, store), store: store, folders: folders}
	command := m.refreshUnread()
	cached := command().(unreadResult)
	refresh := m.acceptUnread(cached)
	if got := m.folderUnreadBadge("INBOX"); got != "0~" {
		t.Fatalf("cached zero=%s", got)
	}
	runUnreadCommand(t, &m, refresh)
	if got := m.accountUnreadBadge("first@example.com"); got != "0~" {
		t.Fatalf("offline zero=%s", got)
	}
	if got := m.folderUnreadBadge("missing"); got != "?" {
		t.Fatalf("missing folder=%s", got)
	}
	m.identities = []account.Identity{{Email: "first@example.com"}, {Email: "unknown@example.com"}}
	if got := m.accountUnreadBadge(allAccountsKey); got != "?" {
		t.Fatalf("partial aggregate became complete=%s", got)
	}
}

func TestUnreadResultAccountKeyDoesNotFollowVisibleAccount(t *testing.T) {
	state := &unreadState{accounts: map[string]*accountUnread{
		"first@example.com":  {token: 1, inFlight: 1, loading: true},
		"second@example.com": {token: 1, inFlight: 1, loading: true},
	}}
	m := Model{email: "second@example.com", unread: state}
	folders := []mailbox.Folder{{Path: "INBOX", Role: mailbox.FolderInbox}}
	m.acceptUnread(unreadResult{key: "first@example.com", token: 1, folders: folders, counts: map[string]uint32{"INBOX": 4}, saved: time.Now()})
	if got := m.folderUnreadBadge("INBOX"); got != "?" {
		t.Fatalf("foreign result polluted active account=%s", got)
	}
	m.acceptUnread(unreadResult{key: "second@example.com", token: 1, folders: folders, counts: map[string]uint32{"INBOX": 0}, saved: time.Now()})
	if got := m.folderUnreadBadge("INBOX"); got != "0" {
		t.Fatalf("active result=%s", got)
	}
	state.accounts["second@example.com"].token++
	state.accounts["second@example.com"].inFlight = 2
	state.accounts["second@example.com"].loading = true
	m.acceptUnread(unreadResult{key: "second@example.com", token: 2, err: errors.New("offline")})
	if got := m.folderUnreadBadge("INBOX"); got != "0~" {
		t.Fatalf("failed refresh lost stale marker=%s", got)
	}
	state.accounts["second@example.com"].token++
	state.accounts["second@example.com"].inFlight = 3
	state.accounts["second@example.com"].loading = true
	m.acceptUnread(unreadResult{key: "second@example.com", token: 3, err: mailbox.ErrUnreadPending})
	if got := m.folderUnreadBadge("INBOX"); got != "?" {
		t.Fatalf("queued edits retained obsolete count=%s", got)
	}
}

func TestUnreadFolderRemovedByRefreshBecomesUnknown(t *testing.T) {
	m := Model{email: "first@example.com", unread: &unreadState{accounts: map[string]*accountUnread{
		"first@example.com": {token: 1, inFlight: 1, loading: true, counts: map[string]uint32{"INBOX": 1, "old-label": 9}},
	}}}
	m.acceptUnread(unreadResult{key: "first@example.com", token: 1, counts: map[string]uint32{"INBOX": 0}})
	if got := m.folderUnreadBadge("old-label"); got != "?" {
		t.Fatalf("removed folder count survived=%s", got)
	}
	if got := m.folderUnreadBadge("INBOX"); got != "0" {
		t.Fatalf("empty Inbox=%s", got)
	}
}
