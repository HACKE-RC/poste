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
	failing int   // folder listings that fail before one works
	err     error // what signing in answers
}

func (r *resumable) Resume([]mailbox.Folder) error {
	r.resumed++
	return r.err
}

func (r *resumable) Folders() ([]mailbox.Folder, error) {
	r.lists++
	if r.failing > 0 {
		r.failing--
		return nil, fmt.Errorf("connection reset")
	}
	return r.listed, nil
}

// ran is what a command and everything it batches answered, each run once.
type ran []tea.Msg

func run(cmd tea.Cmd) ran {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	batch, ok := msg.(tea.BatchMsg)
	if !ok {
		return ran{msg}
	}
	var all ran
	for _, nested := range batch {
		all = append(all, run(nested)...)
	}
	return all
}

func answer[T any](messages ran) (T, bool) {
	for _, msg := range messages {
		if found, ok := msg.(T); ok {
			return found, true
		}
	}
	var none T
	return none, false
}

// messageFrom runs cmd and what it batches and returns the T one of them answered.
func messageFrom[T any](cmd tea.Cmd) (T, bool) {
	return answer[T](run(cmd))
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

// Where the Drafts mailbox is comes with the folder listing. Drafts fetched
// beside it would look where the last session left them.
func TestProviderDraftsWaitForRememberedFoldersToBeListed(t *testing.T) {
	m := cachedStartup(t)
	m.prefs.SyncDrafts = true
	demo := mailbox.NewDemo()
	provider := &resumable{Service: demo, listed: slices.Clone(m.folders), failing: 1}
	next, _ := m.Update(connected{email: m.email, service: provider, folders: m.folders, remembered: true})
	m = next.(Model)
	page, _ := demo.ListPage(context.Background(), "INBOX", "", 0, 0, 20)
	next, cmd := m.Update(loaded{token: m.loadToken, page: page})
	m = next.(Model)
	after := run(cmd)
	listed, asked := answer[foldersListed](after)
	if _, early := answer[draftSyncResult](after); !asked || early {
		t.Fatalf("after the first page: folders asked for=%v, drafts fetched=%v", asked, early)
	}
	// That listing failed. The drafts go ahead with what is remembered, and
	// the folders are asked for again with the next page.
	next, cmd = m.Update(listed)
	m = next.(Model)
	if _, ok := messageFrom[draftSyncResult](cmd); !ok || listed.err == nil {
		t.Fatal("the drafts were not fetched once the folder listing had answered")
	}
	next, cmd = m.Update(loaded{token: m.loadToken, page: page})
	m = next.(Model)
	if again, ok := messageFrom[foldersListed](cmd); !ok || again.err != nil || provider.lists != 2 {
		t.Fatalf("a failed folder listing was asked for %d times in all", provider.lists)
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
	next, _ = m.Update(foldersListed{err: fmt.Errorf("connection reset")})
	m = next.(Model)
	if !slices.Equal(m.folders, before) {
		t.Fatal("a failed folder listing changed the folders")
	}
}

// The mailbox picker and the Move menu point into the folder list by
// position. When the listed folders differ from the remembered ones, each
// must still point at the mailbox it showed: Enter would otherwise open, or
// file mail into, whatever slid into that position.
func TestListedFoldersKeepWhatWasChosenByPosition(t *testing.T) {
	m := cachedStartup(t)
	demo := mailbox.NewDemo()
	remembered := slices.Clone(m.folders)
	receipts := mailbox.Folder{Name: "Receipts", Path: "Receipts", Role: mailbox.FolderLabel}
	now := append([]mailbox.Folder{remembered[0], receipts}, remembered[1:]...)
	next, _ := m.Update(connected{email: m.email, service: &resumable{Service: demo, listed: now}, folders: remembered, remembered: true})
	m = next.(Model)

	m.openFolderPicker()
	m.folderChoice = len(m.folders) - 1
	chosen := m.folders[m.folderChoice].Path
	next, _ = m.Update(foldersListed{folders: now})
	m = next.(Model)
	if m.folderChoice >= len(m.folders) || m.folders[m.folderChoice].Path != chosen {
		t.Fatalf("the picker pointed at %q; it now points at position %d of %d", chosen, m.folderChoice, len(m.folders))
	}
	m.folderPicker = false

	m.openMenu(menuMove)
	items := m.menuItems()
	m.menu.cursor = len(items) - 1
	destination := items[m.menu.cursor].id
	next, _ = m.Update(foldersListed{folders: remembered})
	m = next.(Model)
	if items = m.menuItems(); m.menu.cursor >= len(items) || items[m.menu.cursor].id != destination {
		t.Fatalf("the Move menu pointed at %q; its cursor is now at %d of %d", destination, m.menu.cursor, len(items))
	}

	// A choice that is gone falls back to the mailbox on screen.
	m.menu = overlay{}
	next, _ = m.Update(foldersListed{folders: now})
	m = next.(Model)
	m.openFolderPicker()
	m.folderChoice = 1 // Receipts, which the next listing no longer has
	next, _ = m.Update(foldersListed{folders: remembered})
	m = next.(Model)
	if m.folderChoice != m.folder {
		t.Fatalf("a mailbox that is gone left the picker at position %d", m.folderChoice)
	}
}

// An account that is not on screen when its folder listing answers takes the
// answer anyway; one whose view was put away and brought back asks again.
func TestFolderListingSurvivesAnAccountSwitch(t *testing.T) {
	m := cachedStartup(t)
	demo := mailbox.NewDemo()
	remembered := slices.Clone(m.folders)
	now := append(slices.Clone(remembered), mailbox.Folder{Name: "Receipts", Path: "Receipts", Role: mailbox.FolderLabel})
	provider := &resumable{Service: demo, listed: now}
	next, _ := m.Update(connected{email: m.email, service: provider, folders: remembered, remembered: true})
	m = next.(Model)
	page, _ := demo.ListPage(context.Background(), "INBOX", "", 0, 0, 20)
	next, cmd := m.Update(loaded{token: m.loadToken, page: page})
	m = next.(Model)
	listed, _ := messageFrom[foldersListed](cmd)

	hidden := m
	hidden.acceptHiddenMessage(listed)
	if !slices.Equal(hidden.folders, now) {
		t.Fatal("an account that was not on screen dropped its folder listing")
	}

	// The answer never reaches a view that was put away and brought back:
	// bringing it back forgets the request, and the next page makes it again.
	m.listingFolders = false
	next, cmd = m.Update(loaded{token: m.loadToken, page: page})
	m = next.(Model)
	if _, again := messageFrom[foldersListed](cmd); !again {
		t.Fatal("the folders were not asked for again")
	}
}
