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
	m.openMenu("accounts")
	found := false
	for _, item := range m.menuItems() {
		if item.id == "add-microsoft" {
			found = true
		}
	}
	if !found {
		t.Fatal("Microsoft add entry missing")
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
