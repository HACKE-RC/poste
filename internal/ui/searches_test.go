package ui

import (
	"testing"

	"github.com/hacke-rc/poste/internal/account"
)

func TestDemoModeSkipsSavedSearchDiskIO(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	if !m.demo {
		t.Fatal("fixture is expected to run in demo mode")
	}
	if err := account.SaveSearches(m.email, []account.SavedSearch{{Name: "Disk", Query: "is:starred"}}); err != nil {
		t.Fatal(err)
	}
	if items := m.searchItems(); len(items) != 0 {
		t.Fatalf("demo searchItems read disk searches: %+v", items)
	}
	if cmd := m.chooseSearch("0"); cmd != nil || m.query != "" {
		t.Fatalf("demo chooseSearch applied disk search: cmd=%v query=%q", cmd, m.query)
	}

	m.unreadFilter = true
	m.saveSearchPrompt()
	m.menu.filter.SetValue("Demo Search")
	m.saveSearch()
	if got := account.Searches(m.email); len(got) != 1 || got[0].Name != "Disk" {
		t.Fatalf("demo saveSearch modified disk searches: %+v", got)
	}
}
