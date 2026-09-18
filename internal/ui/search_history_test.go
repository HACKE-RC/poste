package ui

import (
	"poste/internal/account"
	"testing"
)

func TestSearchHistoryCompletionReplacesWholeQuery(t *testing.T) {
	m := fixture(t)
	m.rememberSearch("from:alex@example.com has:attachment")
	m.rememberSearch("subject:meeting")
	m.startSearch()
	if m.searchChoices[0].description != "Recent search" || m.searchChoices[0].value != "subject:meeting" {
		t.Fatal(m.searchChoices)
	}
	m.search.SetValue("alex")
	m.search.CursorEnd()
	m.refreshSearchCompletions()
	m.completeSearch()
	if m.search.Value() != "from:alex@example.com has:attachment" {
		t.Fatal(m.search.Value())
	}
	m, _ = key(m, "enter")
	if m.recentSearches[0] != m.query {
		t.Fatal("submitted search missing")
	}
	m.startSearch()
	m.search.SetValue("not submitted")
	m, _ = key(m, "esc")
	if len(m.recentSearches) != 2 {
		t.Fatal("cancelled search was recorded")
	}
}
func TestSearchHistoryLoadsAfterRestart(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	account.SaveRecentSearches("a@example.com", []string{"subject:previous"})
	m := fixture(t)
	m.demo = false
	m.email = "a@example.com"
	m.startSearch()
	if len(m.searchChoices) == 0 || m.searchChoices[0].value != "subject:previous" {
		t.Fatal("persisted history missing")
	}
	m.email = "b@example.com"
	m.startSearch()
	if len(m.recentSearches) != 0 {
		t.Fatal("history crossed accounts")
	}
}
