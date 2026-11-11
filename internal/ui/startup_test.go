package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/mailbox"
)

func savedStartup(t *testing.T) Model {
	t.Helper()
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	if err := os.MkdirAll(filepath.Join(root, "poste"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "poste", "account.json"), []byte(`{"email":"you@gmail.com"}`), 0600); err != nil {
		t.Fatal(err)
	}
	return New(false)
}
func TestSavedAccountNeverFlashesLogin(t *testing.T) {
	m := savedStartup(t)
	if m.mode != modeConnecting || !m.busy || m.email != "you@gmail.com" {
		t.Fatal("saved account did not start restoring")
	}
	view := m.View()
	if strings.Contains(view, "APP PASSWORD") || strings.Contains(view, "EMAIL ADDRESS") || !strings.Contains(view, "Opening your inbox") {
		t.Fatal("startup rendered login form")
	}
	service := mailbox.NewDemo()
	folders, _ := service.Folders()
	n, cmd := m.Update(connected{service: service, email: m.email, folders: folders})
	m = n.(Model)
	if m.mode != modeMail || cmd == nil || strings.Contains(m.View(), "APP PASSWORD") {
		t.Fatal("restore did not go directly to mailbox")
	}
}
func TestConnectionFailureDoesNotRequestPassword(t *testing.T) {
	m := savedStartup(t)
	n, _ := m.Update(connected{email: m.email, err: fmt.Errorf("network unavailable")})
	m = n.(Model)
	if m.mode != modeConnecting || strings.Contains(m.View(), "APP PASSWORD") {
		t.Fatal("network error turned into login form")
	}
	m, cmd := key(m, "enter")
	if !m.busy || cmd == nil {
		t.Fatal("retry unavailable")
	}
}
func TestInvalidSavedCredentialsShowSignIn(t *testing.T) {
	m := savedStartup(t)
	n, _ := m.Update(connected{email: m.email, signInRequired: true, err: mailbox.ErrAuthentication})
	m = n.(Model)
	if m.mode != modeSetup || m.field != 1 || m.inputs[0].Value() != "you@gmail.com" {
		t.Fatal("sign-in recovery not initialized")
	}
}
func TestFirstRunStillShowsSetup(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := New(false)
	if m.mode != modeSetup || !strings.Contains(m.View(), "APP PASSWORD") {
		t.Fatal("first-run setup missing")
	}
}

// resumable is a provider that can go online from remembered folders.
type resumable struct {
	mailbox.Service
	listed  []mailbox.Folder // what the provider has now
	resumed int
	lists   int
	err     error
}

func (r *resumable) Resume([]mailbox.Folder) error {
	r.resumed++
	return r.err
}

func (r *resumable) Folders() ([]mailbox.Folder, error) {
	r.lists++
	return r.listed, nil
}

// messageFrom runs cmd and what it batches until one of them answers with a T.
func messageFrom[T any](cmd tea.Cmd) (T, bool) {
	var none T
	if cmd == nil {
		return none, false
	}
	switch msg := cmd().(type) {
	case T:
		return msg, true
	case tea.BatchMsg:
		for _, nested := range msg {
			if found, ok := messageFrom[T](nested); ok {
				return found, true
			}
		}
	}
	return none, false
}

// Listing the folders is a command of its own, a third of a second on Gmail.
// A saved account that remembers them signs in and nothing more.
func TestSavedAccountGoesOnlineFromRememberedFolders(t *testing.T) {
	demo := mailbox.NewDemo()
	now, _ := demo.Folders()
	remembered := now[:3]

	provider := &resumable{Service: demo, listed: now}
	v := goOnline("you@gmail.com", provider, remembered)
	if v.err != nil || !v.remembered || !slices.Equal(v.folders, remembered) || provider.resumed != 1 || provider.lists != 0 {
		t.Fatalf("went online with %d folders, remembered=%v, %d listings, %v", len(v.folders), v.remembered, provider.lists, v.err)
	}

	// Nothing remembered: the folders have to be listed.
	provider = &resumable{Service: demo, listed: now}
	v = goOnline("you@gmail.com", provider, nil)
	if v.err != nil || v.remembered || !slices.Equal(v.folders, now) || provider.resumed != 0 {
		t.Fatalf("first connection: %d folders, remembered=%v, %v", len(v.folders), v.remembered, v.err)
	}

	// A provider that cannot resume lists them whatever is remembered.
	v = goOnline("you@gmail.com", demo, remembered)
	if v.err != nil || v.remembered || !slices.Equal(v.folders, now) {
		t.Fatalf("provider without resume: %d folders, remembered=%v, %v", len(v.folders), v.remembered, v.err)
	}

	// A sign-in that needs attention still asks for it.
	provider = &resumable{Service: demo, listed: now, err: mailbox.ErrAuthentication}
	if v = goOnline("you@gmail.com", provider, remembered); v.err == nil || !v.signInRequired {
		t.Fatalf("rejected sign-in: %#v", v.err)
	}
}

func TestRememberedFoldersAreListedAfterTheFirstPage(t *testing.T) {
	m := cachedStartup(t)
	demo := mailbox.NewDemo()
	remembered := slices.Clone(m.folders)
	now := append(slices.Clone(remembered), mailbox.Folder{Name: "Receipts", Path: "Receipts", Role: mailbox.FolderLabel})
	provider := &resumable{Service: demo, listed: now}

	next, _ := m.Update(connected{email: m.email, service: provider, folders: remembered, remembered: true})
	m = next.(Model)
	if !m.online || provider.lists != 0 {
		t.Fatalf("online=%v after %d folder listings", m.online, provider.lists)
	}
	shown := m.folderPath()

	page, _ := demo.ListPage(context.Background(), "INBOX", "", 0, 0, 20)
	next, cmd := m.Update(loaded{token: m.loadToken, page: page})
	m = next.(Model)
	listed, ok := messageFrom[foldersListed](cmd)
	if !ok || provider.lists != 1 {
		t.Fatalf("the first page was followed by %d folder listings", provider.lists)
	}
	next, _ = m.Update(listed)
	m = next.(Model)
	if !slices.Equal(m.folders, now) || m.folderPath() != shown {
		t.Fatalf("folders %v, showing %q", m.folders, m.folderPath())
	}

	// Once is enough.
	next, cmd = m.Update(loaded{token: m.loadToken, page: page})
	m = next.(Model)
	if _, again := messageFrom[foldersListed](cmd); again || provider.lists != 1 {
		t.Fatalf("folders were listed %d times", provider.lists)
	}
}

// The provider's drafts are fetched once for every time the account goes
// online, behind the page on screen instead of ahead of it.
func TestProviderDraftsAreFetchedAfterTheFirstPage(t *testing.T) {
	m := cachedStartup(t)
	m.prefs.SyncDrafts = true
	demo := mailbox.NewDemo()
	folders, _ := demo.Folders()
	next, _ := m.Update(connected{email: m.email, service: demo, folders: folders})
	m = next.(Model)

	page, _ := demo.ListPage(context.Background(), "INBOX", "", 0, 0, 20)
	next, cmd := m.Update(loaded{token: m.loadToken, page: page})
	m = next.(Model)
	if synced, ok := messageFrom[draftSyncResult](cmd); !ok || !synced.refresh {
		t.Fatal("the first page after going online was not followed by the provider's drafts")
	}
	next, cmd = m.Update(loaded{token: m.loadToken, page: page})
	m = next.(Model)
	if _, again := messageFrom[draftSyncResult](cmd); again {
		t.Fatal("every page fetched the provider's drafts")
	}

	// Going online again fetches them again.
	next, _ = m.Update(connected{email: m.email, service: demo, folders: folders})
	m = next.(Model)
	next, cmd = m.Update(loaded{token: m.loadToken, page: page})
	m = next.(Model)
	if _, ok := messageFrom[draftSyncResult](cmd); !ok {
		t.Fatal("reconnecting did not fetch the provider's drafts")
	}
}

// A mailbox removed elsewhere since the last session cannot stay on screen.
func TestMailboxMissingFromListedFoldersGivesWayToInbox(t *testing.T) {
	m := cachedStartup(t)
	demo := mailbox.NewDemo()
	now := slices.Clone(m.folders)
	remembered := append(slices.Clone(now), mailbox.Folder{Name: "Old project", Path: "Old project", Role: mailbox.FolderLabel})
	provider := &resumable{Service: demo, listed: now}
	next, _ := m.Update(connected{email: m.email, service: provider, folders: remembered, remembered: true})
	m = next.(Model)
	m.folder = len(m.folders) - 1
	m.pageIndex, m.anchors = 1, []pageAnchor{{}, {before: 40, validity: 1}}

	next, cmd := m.Update(foldersListed{folders: now})
	m = next.(Model)
	if got := m.folders[m.folder]; got.Role != mailbox.FolderInbox || m.pageIndex != 0 || cmd == nil {
		t.Fatalf("showing %q at page %d, reload=%v", got.Path, m.pageIndex, cmd != nil)
	}

	// A listing that failed leaves the remembered folders alone.
	before := slices.Clone(m.folders)
	next, cmd = m.Update(foldersListed{err: fmt.Errorf("connection reset")})
	m = next.(Model)
	if !slices.Equal(m.folders, before) || cmd != nil {
		t.Fatal("a failed folder listing changed the folders")
	}
}
