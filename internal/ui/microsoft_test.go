package ui

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
)

func TestMicrosoftSetupAndCancellation(t *testing.T) {
	m := blankModel(false, nil)
	m.setupKey(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	if m.menu.kind != menuProviders {
		t.Fatal("ctrl+p did not offer the providers")
	}
	m.menu.cursor = 1
	m.chooseMenu()
	if !m.microsoftSetup || !strings.Contains(m.setupView(), "Sign in with your browser") {
		t.Fatal("Microsoft setup missing")
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancelMicrosoft = cancel
	m.microsoftAttempt = 1
	m.busy = true
	m.setupKey(tea.KeyPressMsg{Code: tea.KeyEscape})
	if ctx.Err() == nil || m.busy || m.microsoftAttempt != 2 {
		t.Fatal("cancellation did not stop sign-in")
	}
	if cmd := m.acceptMicrosoftCode(microsoftCode{attempt: 1, err: errors.New("late error")}); cmd != nil || m.failure {
		t.Fatal("stale sign-in changed current screen")
	}
}
func TestMicrosoftAccountMenuAndSearch(t *testing.T) {
	m := fixture(t)
	m.email = "person@example.com"
	m.identities = []account.Identity{{Email: m.email, Provider: account.MicrosoftProvider}}
	m.email = m.identities[0].Key()
	m.openMenu(menuAccounts)
	found := false
	for _, item := range m.menuItems() {
		if item.id == "add" {
			found = true
		}
	}
	if !found {
		t.Fatal("add account entry missing")
	}
	m.searching = true
	m.search.SetValue("")
	m.refreshSearchCompletions()
	for _, choice := range m.searchChoices {
		if choice.value == "label:" || choice.value == "category:" {
			t.Fatal("Gmail-only completion shown for Outlook")
		}
	}
	m.folders = []mailbox.Folder{{Name: "Inbox", Path: "inbox", Role: mailbox.FolderInbox}, {Name: "Archive", Path: "archive", Role: mailbox.FolderAll}, {Name: "All folders", Path: "graph:all", Role: mailbox.FolderAggregate}}
	m.folder = 0
	m.openMenu(menuMove)
	items := m.menuItems()
	if len(items) != 1 || items[0].id != "archive" {
		t.Fatalf("move must offer Archive and exclude virtual folders: %+v", items)
	}
}

func TestSameAddressProvidersKeepSeparateCachedViews(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	email := "person@example.com"
	gmail := account.Identity{Email: email}
	outlook := account.Identity{Email: email, Provider: account.MicrosoftProvider}
	if err := account.SaveAccounts(account.Registry{Accounts: []account.Identity{gmail, outlook}, Active: outlook.Key()}); err != nil {
		t.Fatal(err)
	}
	for _, identity := range []account.Identity{gmail, outlook} {
		store, err := mailbox.OpenStore(identity.Key())
		if err != nil {
			t.Fatal(err)
		}
		store.SaveFolders([]mailbox.Folder{{Name: "Inbox", Path: "INBOX", Role: mailbox.FolderInbox}})
		store.SavePage("INBOX", "", 0, mailbox.Page{Messages: []mailbox.Message{{UID: 1, Validity: 1, Subject: identity.ProviderLabel()}}, Total: 1, Validity: 1})
	}
	m := New(false)
	if m.email != outlook.Key() || !m.isMicrosoft() || len(m.messages) != 1 || m.messages[0].Subject != "Outlook" {
		t.Fatal("Microsoft startup reused Gmail identity or cache")
	}
	if m.mailAddress() != email || strings.Contains(m.composeView(), outlook.Key()) {
		t.Fatal("internal account key leaked into composer")
	}
	m.openMenu(menuAccounts)
	items := m.menuItems()
	if items[0].id == items[1].id || !strings.Contains(items[0].key, "Gmail") || !strings.Contains(items[1].key, "Outlook") || !strings.Contains(items[1].key, "●") {
		t.Fatalf("same-address accounts are ambiguous: %+v", items)
	}
	m.switchAccount(gmail.Key())
	if m.email != gmail.Key() || m.isMicrosoft() || len(m.messages) != 1 || m.messages[0].Subject != "Gmail" {
		t.Fatal("switching to Gmail kept Microsoft's view")
	}
	m.switchAccount(outlook.Key())
	if m.email != outlook.Key() || !m.isMicrosoft() || len(m.messages) != 1 || m.messages[0].Subject != "Outlook" {
		t.Fatal("switching back lost Microsoft's view")
	}
	if !strings.Contains(m.accountAddressLabel(), "Outlook") || strings.Contains(m.accountAddressLabel(), "microsoft:") {
		t.Fatal("address bar does not disambiguate the provider")
	}
	// The sidebar has no room for the whole label, and the provider is all
	// that tells these two apart, so the address gives way first.
	for _, view := range []struct{ key, provider string }{{outlook.Key(), "Outlook"}, {gmail.Key(), "Gmail"}} {
		m.switchAccount(view.key)
		if got := ansi.Strip(m.accountSwitcher(22)); !strings.Contains(got, " · "+view.provider+" ▾") || ansi.StringWidth(got) > 22 {
			t.Fatalf("the narrow account switcher hid the provider: %q", got)
		}
	}
}

func TestMicrosoftStopDiscardAndExpectedEmail(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := blankModel(false, nil)
	m.mode = modeSetup

	// prepareSignInAgain sets microsoftExpectedEmail for Microsoft accounts.
	m.prepareSignInAgain(account.Identity{Email: "user@outlook.com", Provider: account.MicrosoftProvider})
	if !m.microsoftSetup || m.microsoftExpectedEmail != "user@outlook.com" {
		t.Fatalf("expected microsoftExpectedEmail=user@outlook.com, got %q (microsoftSetup=%v)", m.microsoftExpectedEmail, m.microsoftSetup)
	}

	// openSetupForm cancels in-flight Microsoft flow and clears microsoftExpectedEmail.
	ctx, cancel := context.WithCancel(context.Background())
	m.cancelMicrosoft = cancel
	m.microsoftAttempt = 3
	m.microsoftLogin = &account.MicrosoftLogin{}
	m.busy = true
	m.openSetupForm(account.MicrosoftProvider)
	if ctx.Err() == nil || m.cancelMicrosoft != nil || m.microsoftLogin != nil || m.busy || m.microsoftAttempt != 4 || m.microsoftExpectedEmail != "" {
		t.Fatalf("openSetupForm did not stop Microsoft flow or clear expected email: err=%v attempt=%d expected=%q", ctx.Err(), m.microsoftAttempt, m.microsoftExpectedEmail)
	}

	// showProviderChooser also stops Microsoft flow and clears microsoftExpectedEmail.
	m.prepareSignInAgain(account.Identity{Email: "user@outlook.com", Provider: account.MicrosoftProvider})
	ctx2, cancel2 := context.WithCancel(context.Background())
	m.cancelMicrosoft = cancel2
	m.busy = true
	m.showProviderChooser()
	if ctx2.Err() == nil || m.microsoftExpectedEmail != "" || m.busy {
		t.Fatal("showProviderChooser did not stop Microsoft flow or clear expected email")
	}

	// acceptMicrosoftCode and acceptMicrosoftConnected reject when cancelMicrosoft == nil or wrong mode, closing stale service.
	m.openSetupForm(account.MicrosoftProvider)
	m.microsoftAttempt = 5
	m.cancelMicrosoft = nil
	if cmd := m.acceptMicrosoftCode(microsoftCode{attempt: 5, err: errors.New("late")}); cmd != nil || m.failure {
		t.Fatal("acceptMicrosoftCode accepted message with nil cancelMicrosoft")
	}
	staleSvc := &closedMailboxService{Service: mailbox.NewDemo()}
	if cmd := m.acceptMicrosoftConnected(microsoftConnected{attempt: 5, connected: connected{service: staleSvc}}); cmd != nil || !staleSvc.closed {
		t.Fatal("acceptMicrosoftConnected did not close stale service")
	}

	// discardScopedMessage closes services on departed microsoftConnected and connected messages.
	msSvc := &closedMailboxService{Service: mailbox.NewDemo()}
	if !discardScopedMessage(microsoftConnected{connected: connected{service: msSvc}}) || !msSvc.closed {
		t.Fatal("discardScopedMessage did not close microsoftConnected service")
	}
	connSvc := &closedMailboxService{Service: mailbox.NewDemo()}
	if !discardScopedMessage(connected{service: connSvc}) || !connSvc.closed {
		t.Fatal("discardScopedMessage did not close connected service")
	}
}
