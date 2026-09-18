package account

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestRecentSearchesPersistAndStayAccountScoped(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	var history []string
	for i := 0; i < 25; i++ {
		history = WithRecentSearch(history, fmt.Sprintf("subject:test%d", i))
	}
	history = WithRecentSearch(history, " subject:test10 ")
	history = WithRecentSearch(history, " ")
	if len(history) != 20 || history[0] != "subject:test10" {
		t.Fatal(history)
	}
	if err := SaveRecentSearches("a@example.com", history); err != nil {
		t.Fatal(err)
	}
	got := RecentSearches("a@example.com")
	if len(got) != 20 || got[0] != history[0] {
		t.Fatal(got)
	}
	if len(RecentSearches("b@example.com")) != 0 || len(RecentSearches("microsoft:a@example.com")) != 0 {
		t.Fatal("history leaked across accounts")
	}
	files, _ := filepath.Glob(filepath.Join(root, "poste", "recent-searches-*"))
	info, err := os.Stat(files[0])
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("history must be private", err)
	}
}
