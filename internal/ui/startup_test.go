package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/background"
	"github.com/hacke-rc/poste/internal/mailbox"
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
	_, cursor := m.frameAndCursor()
	if cursor != nil {
		t.Fatal("startup exposed a login input cursor")
	}
	_, zs := m.screen()
	for _, z := range zs {
		if strings.HasPrefix(z.id, "setup") {
			t.Fatalf("startup exposed a sign-in control: %s", z.id)
		}
	}
	service := mailbox.NewDemo()
	folders, _ := service.Folders()
	n, cmd := m.Update(connected{service: service, email: m.email, folders: folders})
	m = n.(Model)
	if m.mode != modeMail || cmd == nil || strings.Contains(m.frame(), "App password") {
		t.Fatal("restore did not go directly to mailbox")
	}
}
func TestConnectionFailureDoesNotRequestPassword(t *testing.T) {
	m := savedStartup(t)
	n, _ := m.Update(connected{email: m.email, err: fmt.Errorf("network unavailable")})
	m = n.(Model)
	if m.mode != modeConnecting || strings.Contains(m.frame(), "App password") {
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
	if m.mode != modeSetup || m.browserOAuthSetup || m.field != 1 || m.inputs[0].Value() != "you@gmail.com" {
		t.Fatal("sign-in recovery not initialized")
	}
}
func TestFirstRunOpensProviderList(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := New(false)
	if m.mode != modeOnboarding || !strings.Contains(m.frame(), "Welcome to poste.") {
		t.Fatalf("first-run onboarding missing: mode=%q", m.mode)
	}
	// Skipping onboarding opens the provider list and remembers completion.
	m, _ = key(m, "esc")
	if m.mode != modeSetup || !m.setupChoosing || !strings.Contains(m.frame(), "Microsoft Outlook") {
		t.Fatalf("skipping first-run onboarding did not open the provider list: mode=%q", m.mode)
	}
	// A provider opens its form; Esc goes back to the list, and Esc there quits.
	m, _ = key(m, "j")
	m, _ = key(m, "enter")
	if m.setupChoosing || !m.microsoftSetup {
		t.Fatal("choosing Microsoft Outlook did not open its sign-in")
	}
	m, _ = key(m, "esc")
	if !m.setupChoosing || m.quitting || m.setupChoice != 1 {
		t.Fatalf("Esc from a form did not return to the provider list: choosing=%v quitting=%v row=%d", m.setupChoosing, m.quitting, m.setupChoice)
	}
	m, _ = key(m, "esc")
	if !m.quitting {
		t.Fatal("Esc on the provider list did not quit")
	}
	// Once onboarding has been completed or skipped, later launches open the list.
	again := New(false)
	if again.mode != modeSetup || !again.setupChoosing {
		t.Fatalf("second launch did not open the provider list: mode=%q", again.mode)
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

type startupDirectProbe struct {
	resumable
	seeded []mailbox.Folder
	pages  int
}

func (p *startupDirectProbe) SeedFolders(folders []mailbox.Folder) {
	p.seeded = slices.Clone(folders)
}

func (p *startupDirectProbe) ListPage(ctx context.Context, folder, query string, before, validity uint32, limit int) (mailbox.Page, error) {
	p.pages++
	return p.Service.ListPage(ctx, folder, query, before, validity, limit)
}

func TestBrokerStartupKeepsDirectProviderLazyAndPageFresh(t *testing.T) {
	m := cachedStartup(t)
	demo := mailbox.NewDemo()
	folders, _ := demo.Folders()
	provider := &startupDirectProbe{resumable: resumable{Service: demo, listed: folders}}
	snapshot := background.StartupPage{
		Folders: folders, Inbox: "INBOX",
		Page: mailbox.Page{Messages: []mailbox.Message{{UID: 8001, Subject: "Fresh broker message", Validity: 7}}, Total: 1, Validity: 7},
	}
	v := goOnlineWithStartup(context.Background(), m.email, provider, m.folders, func(ctx context.Context, email string) (background.StartupPage, error) {
		if email != m.email || ctx.Err() != nil {
			t.Fatal("wrong account or context sent to broker")
		}
		return snapshot, nil
	})
	if v.err != nil || v.service != provider || v.startup == nil || !v.remembered || provider.resumed != 0 || provider.lists != 0 || !slices.Equal(provider.seeded, folders) {
		t.Fatal("broker startup signed in directly or lost the direct provider/folders")
	}
	cmd := m.acceptConnection(v)
	page, ok := messageFrom[loaded](cmd)
	if !ok || provider.pages != 0 || provider.lists != 0 || page.page.Messages[0].UID != 8001 {
		t.Fatal("initial broker page was redundantly requested or discarded")
	}
	next, followup := m.Update(page)
	m = next.(Model)
	if !m.online || m.syncing || !m.hasSnapshot || len(m.messages) != 1 || m.messages[0].UID != 8001 || m.refreshedAt.IsZero() {
		t.Fatal("live broker result did not become the fresh visible page")
	}
	listed, ok := messageFrom[foldersListed](followup)
	if !ok || provider.lists != 1 || listed.err != nil {
		t.Fatal("broker folders were not refreshed after the live page")
	}
	next, _ = m.Update(listed)
	m = next.(Model)
	if m.foldersRemembered {
		t.Fatal("successful folder refresh left remembered folders pending")
	}
	if _, ok := messageFrom[loaded](m.load()); !ok || provider.pages != 1 {
		t.Fatal("manual refresh did not use the retained direct provider")
	}
}

func TestBrokerStartupFallbackPreservesDirectSignInSemantics(t *testing.T) {
	demo := mailbox.NewDemo()
	folders, _ := demo.Folders()
	for _, tc := range []struct {
		name      string
		snapshot  background.StartupPage
		brokerErr error
		directErr error
	}{
		{name: "absent", brokerErr: fmt.Errorf("no socket")},
		{name: "not registered", brokerErr: fmt.Errorf("not ready")},
		{name: "cached", snapshot: background.StartupPage{Folders: folders, Inbox: "INBOX", Page: mailbox.Page{Notice: "Cached page"}}},
		{name: "authentication", brokerErr: fmt.Errorf("no socket"), directErr: mailbox.ErrAuthentication},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := &startupDirectProbe{resumable: resumable{Service: demo, listed: folders, err: tc.directErr}}
			v := goOnlineWithStartup(context.Background(), "synthetic", provider, folders, func(context.Context, string) (background.StartupPage, error) {
				return tc.snapshot, tc.brokerErr
			})
			if v.startup != nil || provider.resumed != 1 || provider.lists != 0 || len(provider.seeded) != 0 || !v.remembered {
				t.Fatal("broker failure did not fall back to ordinary resume")
			}
			if v.signInRequired != (tc.directErr == mailbox.ErrAuthentication) || v.err != tc.directErr {
				t.Fatal("broker fallback changed authentication error behavior")
			}
		})
	}
	provider := &resumable{Service: demo, listed: folders}
	v := goOnlineWithStartup(context.Background(), "synthetic", provider, folders, func(context.Context, string) (background.StartupPage, error) {
		t.Fatal("resumer without lazy seeding should use direct startup")
		return background.StartupPage{}, nil
	})
	if provider.resumed != 1 || v.startup != nil {
		t.Fatal("resumer without seeding was not initialized")
	}
}

func TestBrokerStartupDoesNotReplaceAnotherListing(t *testing.T) {
	for _, selection := range []string{"folder", "newer folder", "query", "page"} {
		t.Run(selection, func(t *testing.T) {
			m := cachedStartup(t)
			demo := mailbox.NewDemo()
			folders, _ := demo.Folders()
			provider := &startupDirectProbe{resumable: resumable{Service: demo, listed: folders}}
			m.folders = folders
			switch selection {
			case "folder":
				m.folder = 1
			case "newer folder":
				m.folders = append(slices.Clone(folders), mailbox.Folder{Name: "New label", Path: "New label", Role: mailbox.FolderLabel})
				m.folder = len(m.folders) - 1
			case "query":
				m.query = "different search"
			case "page":
				m.pageIndex = 1
				m.anchors = []pageAnchor{{}, {before: 20, validity: 1}}
			}
			shown := m.folderPath()
			snapshot := background.StartupPage{Folders: folders, Inbox: "INBOX", Page: mailbox.Page{Messages: []mailbox.Message{{UID: 8001}}}}
			cmd := m.acceptConnection(connected{email: m.email, service: provider, folders: folders, remembered: true, startup: &snapshot})
			page, ok := messageFrom[loaded](cmd)
			if !ok || provider.pages != 1 || m.folderPath() != shown || (len(page.page.Messages) > 0 && page.page.Messages[0].UID == 8001) {
				t.Fatal("broker Inbox replaced a different folder/query/page")
			}
		})
	}
}

func TestBrokerStartupResultStaysScopedToItsAccount(t *testing.T) {
	m := cachedStartup(t)
	original := m.generation
	snapshot := background.StartupPage{Folders: m.folders, Inbox: "INBOX", Page: mailbox.Page{Messages: []mailbox.Message{{UID: 8001}}}}
	m.generation++
	app := App{Model: m}
	next, cmd := app.Update(scopedMessage{generation: original, value: connected{
		email: "another@example.invalid", service: mailbox.NewDemo(), folders: m.folders, startup: &snapshot,
	}})
	got := next.(App)
	if got.email != m.email || got.generation != m.generation || cmd != nil {
		t.Fatal("late startup connection replaced the active account")
	}
}

func TestBrokerStartupCanceledContextDoesNotSignIn(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	provider := &startupDirectProbe{resumable: resumable{Service: mailbox.NewDemo()}}
	v := goOnlineWithStartup(ctx, "synthetic", provider, nil, func(context.Context, string) (background.StartupPage, error) {
		t.Fatal("canceled startup contacted the broker")
		return background.StartupPage{}, nil
	})
	if v.err != context.Canceled || provider.resumed != 0 || provider.lists != 0 {
		t.Fatal("canceled startup signed in directly")
	}
}

func TestBrokerStartupLatePageDoesNotReplaceNewSelection(t *testing.T) {
	m := cachedStartup(t)
	demo := mailbox.NewDemo()
	folders, _ := demo.Folders()
	snapshot := background.StartupPage{Folders: folders, Inbox: "INBOX", Page: mailbox.Page{Messages: []mailbox.Message{{UID: 8001}}}}
	cmd := m.acceptConnection(connected{email: m.email, service: demo, folders: folders, startup: &snapshot})
	page, ok := messageFrom[loaded](cmd)
	if !ok {
		t.Fatal("broker did not return its initial page")
	}
	m.folder = 1
	m.resetPages()
	_ = m.load() // A new listing supersedes the broker page before it arrives.
	shown, messages := m.folderPath(), slices.Clone(m.messages)
	next, _ := m.Update(page)
	got := next.(Model)
	if got.folderPath() != shown || !slices.Equal(got.messages, messages) {
		t.Fatal("late broker page overwrote the new selection")
	}
}

// Unlike Gmail, this provider has no Resumer capability. Its folder refresh
// must still bypass both caching decorators and retry a failed live listing.
type startupFolderProbe struct {
	mailbox.Service
	folders []mailbox.Folder
	lists   int
	fail    bool
}

func (p *startupFolderProbe) Folders() ([]mailbox.Folder, error) {
	p.lists++
	if p.fail {
		p.fail = false
		return nil, fmt.Errorf("synthetic folder listing failure")
	}
	return p.folders, nil
}

func TestBrokerFoldersRefreshAfterPageWithoutResumer(t *testing.T) {
	m := cachedStartup(t)
	remembered := slices.Clone(m.folders)
	current := append(slices.Clone(remembered), mailbox.Folder{Name: "New folder", Path: "new-folder", Role: mailbox.FolderRegular})
	provider := &startupFolderProbe{Service: mailbox.NewDemo(), folders: current, fail: true}
	snapshot := background.StartupPage{
		Folders: remembered, Inbox: "INBOX",
		Page: mailbox.Page{Messages: []mailbox.Message{{UID: 8001, Subject: "Fresh broker message"}}, Total: 1},
	}
	v := goOnlineWithStartup(context.Background(), m.email, provider, remembered, func(context.Context, string) (background.StartupPage, error) {
		return snapshot, nil
	})
	page, ok := messageFrom[loaded](m.acceptConnection(v))
	if !ok || !v.remembered || provider.lists != 0 {
		t.Fatal("non-resuming provider listed folders before its broker page")
	}
	next, cmd := m.Update(page)
	m = next.(Model)
	listed, ok := messageFrom[foldersListed](cmd)
	if !ok || listed.err == nil || provider.lists != 1 {
		t.Fatal("folder refresh used a cached fallback instead of the raw provider")
	}
	next, _ = m.Update(listed)
	m = next.(Model)
	if !m.foldersRemembered || m.listingFolders || !slices.Equal(m.folders, remembered) {
		t.Fatal("failed folder refresh discarded remembered folders or stopped retries")
	}
	next, cmd = m.Update(loaded{token: m.loadToken, page: snapshot.Page})
	m = next.(Model)
	listed, ok = messageFrom[foldersListed](cmd)
	if !ok || listed.err != nil || provider.lists != 2 {
		t.Fatal("the next page did not retry live folder refresh")
	}
	next, _ = m.Update(listed)
	m = next.(Model)
	if m.foldersRemembered || !slices.Equal(m.folders, current) {
		t.Fatal("successful live refresh did not replace remembered folders")
	}
}

func TestExpiredLoginOpensFullscreenPromptEvenWithCachedMail(t *testing.T) {
	m := cachedStartup(t)
	identity := account.Identity{Email: m.email, Auth: account.GoogleAuth}
	m.identities = []account.Identity{identity}
	expiredErr := fmt.Errorf("%w: Google sign-in expired", mailbox.ErrAuthentication)

	next, _ := m.Update(connected{email: m.email, signInRequired: true, err: expiredErr})
	m = next.(Model)
	if m.mode != modeSetup || !m.browserOAuthSetup || !m.setupReturnToMail {
		t.Fatalf("expected fullscreen OAuth recovery prompt, got mode=%q browser=%v returnToMail=%v", m.mode, m.browserOAuthSetup, m.setupReturnToMail)
	}
	view := m.setupView()
	if !strings.Contains(view, "Reconnect "+m.email) || !strings.Contains(view, "Esc cached mail") || !strings.Contains(view, "Google sign-in") || !strings.Contains(view, "expired") {
		t.Fatalf("fullscreen recovery prompt missing reconnect/escape/reason:\n%s", view)
	}

	// Esc dismisses back to cached mail and suppresses repeat background popups.
	m, _ = key(m, "esc")
	if m.mode != modeMail || m.setupReturnToMail || !m.authPromptDismissed {
		t.Fatalf("Esc did not return to cached mail cleanly: mode=%q returnToMail=%v dismissed=%v", m.mode, m.setupReturnToMail, m.authPromptDismissed)
	}
	if !strings.Contains(m.status, "Cached mail") || !strings.Contains(m.status, "i sign in") {
		t.Fatalf("cached mail status missing after dismiss: %q", m.status)
	}
	next, _ = m.Update(connected{email: m.email, signInRequired: true, err: expiredErr})
	m = next.(Model)
	if m.mode != modeMail {
		t.Fatalf("background retry reopened dismissed auth prompt: mode=%q", m.mode)
	}

	// Pressing i explicitly reopens the fullscreen recovery prompt.
	m.signInAgain()
	if m.mode != modeSetup || !m.browserOAuthSetup || !m.setupReturnToMail || m.authPromptDismissed {
		t.Fatalf("explicit signInAgain did not reopen fullscreen prompt: mode=%q returnToMail=%v dismissed=%v", m.mode, m.setupReturnToMail, m.authPromptDismissed)
	}
}

func TestMidSessionAuthExpiryOpensFullscreenPromptAndProtectsCompose(t *testing.T) {
	m := cachedStartup(t)
	m.online = true
	expiredErr := fmt.Errorf("%w: token revoked", mailbox.ErrAuthentication)

	// Active composer must not be hijacked by a background auth failure.
	m.mode = modeCompose
	m.acceptVisiblePage(loaded{token: m.loadToken, err: expiredErr})
	if m.mode != modeCompose {
		t.Fatalf("auth expiry hijacked active composer: mode=%q", m.mode)
	}

	// In mail view, a live refresh auth failure opens the fullscreen prompt immediately.
	m.mode = modeMail
	m.online = true
	cmd := m.acceptVisiblePage(loaded{token: m.loadToken, err: expiredErr})
	if m.mode != modeSetup || !m.setupReturnToMail || m.online || cmd == nil {
		t.Fatalf("mid-session auth expiry did not open fullscreen prompt: mode=%q returnToMail=%v online=%v", m.mode, m.setupReturnToMail, m.online)
	}
}
