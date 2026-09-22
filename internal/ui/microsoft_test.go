package ui

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/account"
	"poste/internal/mailbox"
)

func TestMicrosoftSetupAndCancellation(t *testing.T) {
	m := blankModel(false)
	next, _ := m.setupKey(tea.KeyMsg{Type: tea.KeyCtrlP})
	m = next.(Model)
	if !m.microsoftSetup || !strings.Contains(m.setupView(), "Sign in with Microsoft") {
		t.Fatal("Microsoft setup missing")
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancelMicrosoft = cancel
	m.microsoftAttempt = 1
	m.busy = true
	next, _ = m.setupKey(tea.KeyMsg{Type: tea.KeyEsc})
	m = next.(Model)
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
	m.openMenu("accounts")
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
	m.folders = []mailbox.Folder{{Name: "Inbox", Path: "inbox", Role: "inbox"}, {Name: "Archive", Path: "archive", Role: "all"}, {Name: "All folders", Path: "graph:all", Role: "aggregate"}}
	m.folder = 0
	m.openMenu("move")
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
		store.SaveFolders([]mailbox.Folder{{Name: "Inbox", Path: "INBOX", Role: "inbox"}})
		store.SavePage("INBOX", "", 0, mailbox.Page{Messages: []mailbox.Message{{UID: 1, Validity: 1, Subject: identity.ProviderLabel()}}, Total: 1, Validity: 1})
	}
	m := newModel(false, "")
	if m.email != outlook.Key() || !m.isMicrosoft() || len(m.messages) != 1 || m.messages[0].Subject != "Outlook" {
		t.Fatal("Microsoft startup reused Gmail identity or cache")
	}
	if m.mailAddress() != email || strings.Contains(m.composeView(), outlook.Key()) {
		t.Fatal("internal account key leaked into composer")
	}
	m.openMenu("accounts")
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
}
