package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"poste/internal/account"
	"poste/internal/mailbox"
)

func TestSearchScopeIsProvisionalAndUsesNativeFolders(t *testing.T) {
	for _, tc := range []struct {
		name, email, broad string
		folders            []mailbox.Folder
	}{
		{"gmail", "one@example.com", "[Gmail]/All Mail", []mailbox.Folder{{Name: "Drafts", Path: "[Gmail]/Drafts", Role: mailbox.FolderDrafts}, {Name: "All mail", Path: "[Gmail]/All Mail", Role: mailbox.FolderAll}}},
		{"outlook", "microsoft:one@example.com", "graph:all", []mailbox.Folder{{Name: "Drafts", Path: "native-drafts-id", Role: mailbox.FolderDrafts}, {Name: "Archive", Path: "native-archive-id", Role: mailbox.FolderAll}, {Name: "All folders", Path: "graph:all", Role: mailbox.FolderAggregate}}},
		{"unified", allAccountsKey, "all", []mailbox.Folder{{Name: "Inbox", Path: "inbox", Role: mailbox.FolderInbox}, {Name: "All mail", Path: "all", Role: mailbox.FolderAll}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := fixture(t)
			m.email, m.folders, m.folder = tc.email, tc.folders, 0
			m.query = "old"
			uid, token, original := m.messages[0].UID, m.loadToken, m.folderPath()
			m.startSearch()
			m.search.SetValue(`from:"A Person" budget`)
			if cmd := m.searchKey(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl}); cmd != nil {
				t.Fatal("scope selection requested work")
			}
			if m.folderPath() != original || m.query != "old" || m.messages[0].UID != uid || m.loadToken != token || m.searchScopePath() != tc.broad {
				t.Fatal("provisional scope changed applied results or used wrong folder")
			}
			m.searchKey(tea.KeyPressMsg{Code: tea.KeyEscape})
			if m.folderPath() != original || m.query != "old" || m.messages[0].UID != uid || m.searchScopePath() != original {
				t.Fatal("cancel changed applied results")
			}
			m.startSearch()
			m.search.SetValue(`from:"A Person" budget`)
			m.search.CursorEnd()
			m.searchKey(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
			// Reordering folders during editing cannot retarget the search.
			m.folders[0], m.folders[len(m.folders)-1] = m.folders[len(m.folders)-1], m.folders[0]
			m.folder = len(m.folders) - 1
			if cmd := m.searchKey(tea.KeyPressMsg{Code: tea.KeyEnter}); cmd == nil {
				t.Fatal("submit did not request search")
			}
			if m.folderPath() != tc.broad || m.query != `from:"A Person" budget` || m.searching || m.mode != modeMail {
				t.Fatal("submit lost query/scope or opened a draft")
			}
			m.startSearch()
			m.searchKey(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
			if m.searchScopePath() != original {
				t.Fatal("current mailbox choice was lost after broad search")
			}
		})
	}
}

func TestSearchFiltersPreserveRawGrammar(t *testing.T) {
	for _, tc := range []struct {
		query, want string
		index       int
	}{
		{`from:"A \" Name" is:unread`, `from:"A \" Name"`, 1},
		{`नमस्ते from:"A Person"  custom:value`, `नमस्ते custom:value`, 0},
		{`(from:a OR from:b) AND subject:"two words"`, `(from:a OR from:b)`, 1},
		{`unknown:{a b} OR subject:"two words"`, `subject:"two words"`, 0},
		{`"not:a filter" -is:unread`, `"not:a filter"`, 0},
		{`subject:keep AND NOT from:a`, `subject:keep`, 1},
	} {
		t.Run(tc.query, func(t *testing.T) {
			m := fixture(t)
			m.query = "applied"
			m.startSearch()
			m.search.SetValue(tc.query)
			m.searchUI.filter = tc.index
			m.focusSearchFilter()
			token := m.loadToken
			m.searchKey(tea.KeyPressMsg{Code: tea.KeyDelete})
			if m.search.Value() != tc.want || m.query != "applied" || m.loadToken != token {
				t.Fatalf("filter removal = %q, want %q", m.search.Value(), tc.want)
			}
		})
	}
}

func TestSearchFilterEditingAndUnreadAreExplicit(t *testing.T) {
	m := fixture(t)
	m.query, m.unreadFilter = `from:a subject:"two words"`, true
	m.startSearch()
	if m.search.Value() != `from:a subject:"two words" is:unread` {
		t.Fatal("hidden unread filter was omitted")
	}
	m.searchUI.filter = 1
	m.focusSearchFilter()
	query, token := m.search.Value(), m.loadToken
	m.searchKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.searching || !m.search.Focused() || m.searchUI.filterFocus || m.search.Position() != len([]rune(`from:a subject:"two words"`)) || m.search.Value() != query || m.loadToken != token {
		t.Fatal("Enter on filter must edit its raw span, not submit")
	}
	m.searchUI.filter = 2
	m.focusSearchFilter()
	m.searchKey(tea.KeyPressMsg{Code: tea.KeyDelete})
	m.searchKey(tea.KeyPressMsg{Code: tea.KeyEscape}) // leave filter focus
	m.searchKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.unreadFilter || m.query != `from:a subject:"two words"` {
		t.Fatal("removed unread filter returned on submit")
	}
}

func TestSearchProviderFeedbackDoesNotChangeQueryOrRequest(t *testing.T) {
	for _, tc := range []struct {
		email, query, folder string
		blocked              bool
	}{
		{"microsoft:one@example.com", "report is:unread", "graph:all", true},
		{"microsoft:one@example.com", "report", "graph:starred", true},
		{"microsoft:one@example.com", "is:unread", "graph:starred", false},
		{"microsoft:one@example.com", "subject:report has:attachment", "graph:all", false},
		{"one@example.com", `unknown:{value "two words"}`, "all", false},
		{allAccountsKey, "report is:unread", "all", false},
	} {
		m := fixture(t)
		m.email = tc.email
		m.identities = []account.Identity{{Email: "one@example.com", Provider: account.MicrosoftProvider}}
		m.folders = []mailbox.Folder{{Name: "Scope", Path: tc.folder, Role: mailbox.FolderAll}}
		m.folder = 0
		m.startSearch()
		m.search.SetValue(tc.query)
		m.refreshSearchCompletions()
		_, blocked := m.searchProviderFeedback(tc.query, tc.folder)
		if blocked != tc.blocked {
			t.Fatalf("feedback blocked=%v for %q", blocked, tc.query)
		}
		token := m.loadToken
		cmd := m.searchKey(tea.KeyPressMsg{Code: tea.KeyEnter})
		if tc.blocked {
			if cmd != nil || !m.searching || m.search.Value() != tc.query || m.loadToken != token {
				t.Fatal("invalid Outlook search changed state or requested work")
			}
		} else if cmd == nil || m.query != tc.query || m.searching {
			t.Fatal("valid provider query was rejected or rewritten")
		}
	}
}

func TestSearchControlGeometryPrivacyAndMouse(t *testing.T) {
	for _, width := range []int{60, 109, 140} {
		m := fixture(t)
		m.width, m.height = width, 18
		m.email = "private-address@example.com"
		m.prefs.HideEmailAddresses = true
		m.query = `from:private-address@example.com`
		m.startSearch()
		for _, row := range strings.Split(ansi.Strip(m.messageList(m.listWidth(), m.contentHeight())), "\n") {
			if ansi.StringWidth(row) > m.listWidth() || strings.Contains(row, "private-address") {
				t.Fatal("search control overflow or unmasked identity")
			}
		}
		before := m.folderPath()
		m.searchControlsMouse(mouseMsg{X: m.listLeft() + 3, Y: mailTopPadding + 1, Button: tea.MouseLeft, Action: mousePress})
		if m.folderPath() != before || m.search.Value() != m.query {
			t.Fatal("scope click applied prematurely or changed query")
		}
		m.searchControlsMouse(mouseMsg{X: m.listLeft() + 3, Y: mailTopPadding + 2, Button: tea.MouseLeft, Action: mousePress})
		if !m.searchUI.filterFocus {
			t.Fatal("filter row hitbox missed")
		}
		next, _ := m.Update(mouseMsg{X: 3, Y: m.height - 4, Button: tea.MouseLeft, Action: mousePress})
		m = next.(Model)
		if m.menu.kind != menuAccounts {
			t.Fatal("pinned account control did not use existing account picker")
		}
	}
}

func TestSearchControlsPreserveActiveEditAndLoadingState(t *testing.T) {
	m := fixture(t)
	m.query = "old"
	m.startSearch()
	m.search.SetValue("new query")
	m.toggleSearchScope()
	path := m.searchScopePath()
	m.startSearch()
	if m.search.Value() != "new query" || m.searchScopePath() != path {
		t.Fatal("opening search overwrote active edit")
	}
	m.searchKey(tea.KeyPressMsg{Code: tea.KeyEscape})
	m.messages = nil
	m.syncing = true
	loading := m.searchControlNotice()
	m.syncing = false
	empty := m.searchControlNotice()
	if loading == empty || strings.Contains(strings.ToLower(loading), "no matches") {
		t.Fatal("pending search claimed an empty result")
	}
	m.failure = true
	if m.searchControlNotice() == empty {
		t.Fatal("failed search claimed an empty result")
	}
}

func TestSearchFilterMouseEditsAndRemovesOnlyItsTarget(t *testing.T) {
	m := fixture(t)
	m.query = "from:a is:unread"
	m.startSearch()
	click := func(x int) {
		m.searchControlsMouse(mouseMsg{X: m.listLeft() + x, Y: mailTopPadding + 2, Button: tea.MouseLeft, Action: mousePress})
	}
	click(m.listWidth() - 5)
	if m.searchUI.filter != 1 || !m.searchUI.filterFocus {
		t.Fatal("next-filter hitbox selected wrong filter")
	}
	click(10)
	if m.searchUI.filterFocus || !m.search.Focused() || m.search.Position() != len([]rune(m.query)) {
		t.Fatal("filter click did not focus its raw query span")
	}
	click(m.listWidth() - 3)
	if m.search.Value() != "from:a" || m.query != "from:a is:unread" || !m.searching {
		t.Fatal("remove-filter click applied or removed the wrong query")
	}
}
