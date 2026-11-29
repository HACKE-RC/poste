package ui

import (
	"github.com/hacke-rc/poste/internal/account"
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

func TestEnterRunsHighlightedRecentSearch(t *testing.T) {
	for _, tc := range []struct {
		name, applied, typed string
		arrow                bool
		want                 string
	}{
		{"typed prefix stays literal", "", "wee", false, "wee"},
		{"empty field stays literal", "", "", false, ""},
		{"substring stays literal", "", "report", false, "report"},
		{"arrow picks substring match", "", "report", true, "weekly report"},
		{"unedited applied query", "weekly", "", false, "weekly"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := fixture(t)
			m.rememberSearch("weekly report")
			m.query = tc.applied
			m.startSearch()
			if tc.typed != "" {
				m, _ = key(m, tc.typed)
			}
			if tc.arrow {
				m, _ = key(m, "down")
			}
			m, _ = key(m, "enter")
			if m.searching || m.query != tc.want {
				t.Fatalf("query = %q; want %q", m.query, tc.want)
			}
		})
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
