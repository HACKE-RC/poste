package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
)

func TestInactiveAccountKeepsCompletedInbox(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.messages, m.letter = nil, nil
	m.hasSnapshot = false
	_ = m.load()
	old, token := m.generation, m.loadToken
	m.switchAccount("work@gmail.com")
	m.busy = false
	a := App{m}
	page := mailbox.Page{Total: 1, Validity: 7, Messages: []mailbox.Message{{UID: 42, Validity: 7, From: "Personal cached sender", Subject: "Personal cached mail"}}}
	next, cmd := a.Update(scopedMessage{old, loaded{token: token, page: page}})
	a = next.(App)
	if cmd != nil || a.email != "work@gmail.com" || a.total == 1 {
		t.Fatal("background load touched active account")
	}
	if a.accountViews["you@gmail.com"].total != 1 {
		t.Fatal("inactive account discarded its completed page")
	}
	a.switchAccount("you@gmail.com")
	if len(a.messages) != 1 || a.messages[0].Subject != "Personal cached mail" || !a.syncing {
		t.Fatal("switch did not show the retained page before refresh")
	}
	if !strings.Contains(a.accountSwitcher(22), "you@gmail.com") {
		t.Fatal("switcher address did not change")
	}
}

func TestAccountSwitchUsesItsOwnDiskCacheBeforeConnecting(t *testing.T) {
	m := cachedStartup(t)
	registry := account.Registry{Active: m.email, Accounts: []account.Identity{{Email: m.email}, {Email: "work@gmail.com"}}}
	if err := account.SaveAccounts(registry); err != nil {
		t.Fatal(err)
	}
	store, err := mailbox.OpenStore("work@gmail.com")
	if err != nil {
		t.Fatal(err)
	}
	message := mailbox.Message{UID: m.messages[0].UID, Validity: m.messages[0].Validity, From: "Work sender", Subject: "Work-only message"}
	store.SaveFolders(m.folders)
	store.SavePage("INBOX", "", 0, mailbox.Page{Messages: []mailbox.Message{message}, Total: 1, Validity: message.Validity})
	store.SaveLetter("INBOX", mailbox.Letter{Message: message, Body: "Work-only body", HTMLKnown: true})
	if err := store.Warning(); err != nil {
		t.Fatal(err)
	}
	for _, email := range []string{"work@gmail.com", "you@gmail.com", "work@gmail.com"} {
		cmd := m.switchAccount(email) // Commands deliberately not executed: no keyring/network needed to paint.
		if cmd == nil || m.email != email || m.mode != modeMail || m.letter == nil || len(m.messages) == 0 || !m.syncing {
			t.Fatalf("cache not visible immediately for %s", email)
		}
		if !strings.Contains(m.accountSwitcher(22), email) {
			t.Fatal("bottom-left address is stale")
		}
		if email == "work@gmail.com" && m.letter.Body != "Work-only body" {
			t.Fatal("account body cache crossed identities")
		}
		if email == "you@gmail.com" && m.letter.Body == "Work-only body" {
			t.Fatal("work body leaked into personal account")
		}
	}
}

func TestOldConnectionCannotChangeActiveAddress(t *testing.T) {
	m := fixture(t)
	before := m.email
	folders, _ := m.service.Folders()
	a := App{m}
	next, cmd := a.Update(scopedMessage{m.generation - 1, connected{email: "another@gmail.com", service: m.service, folders: folders}})
	m = next.(App).Model
	if cmd != nil || m.email != before || !strings.Contains(m.accountSwitcher(22), before) {
		t.Fatal("connection response changed the selected account")
	}
}

func TestSwitchThroughPickerUpdatesVisibleAccount(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.openMenu(menuAccounts)
	m.menu.cursor = 1
	a := App{m}
	next, _ := a.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	a = next.(App)
	if a.email != "work@gmail.com" || !strings.Contains(a.accountSwitcher(22), "work@gmail.com") {
		t.Fatal("picker did not update address synchronously")
	}
}

func TestInactiveReadIsReadyWhenSwitchingBack(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.displayedKey = m.pageKey()
	m.letter = nil
	m.reading = true
	m.previewToken++
	m.prefs.MarkRead = true
	old, token := m.generation, m.previewToken
	message := m.messages[m.cursor]
	m.switchAccount("work@gmail.com")
	m.busy = false
	a := App{m}
	next, cmd := a.Update(scopedMessage{old, readResult{token: token, letter: mailbox.Letter{Message: message, Body: "Completed in background", HTMLKnown: true}}})
	a = next.(App)
	if cmd != nil {
		t.Fatal("background read must not mark mail read or render images")
	}
	a.switchAccount("you@gmail.com")
	if a.letter == nil || a.letter.Body != "Completed in background" || a.reading {
		t.Fatal("completed read was discarded when switching accounts")
	}
}

func TestDraftResultAddressRoutingStaysSeparateFromHiddenGeneration(t *testing.T) {
	for _, tc := range []struct {
		name, email string
		scoped      bool
		target      string
	}{
		{name: "active address", email: "ACTIVE@EXAMPLE.TEST", target: "active"},
		{name: "hidden address", email: "SAVED@EXAMPLE.TEST", target: "saved"},
		{name: "unknown address", email: "missing@example.test"},
		{name: "hidden generation does not route global work", email: "saved@example.test", scoped: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saved := Model{email: "saved@example.test", generation: 11}
			app := App{Model{
				email: "active@example.test", generation: 12,
				accountViews: map[string]*Model{saved.email: &saved},
			}}
			result := draftSyncResult{email: tc.email, err: mailbox.ErrOffline}
			msg := scopeCommand(99, func() tea.Msg { return result })()
			if tc.scoped {
				msg = scopedMessage{saved.generation, result}
			}
			next, cmd := app.Update(msg)
			app = next.(App)
			if cmd != nil || app.failure != (tc.target == "active") || saved.failure != (tc.target == "saved") {
				t.Fatalf("draft failure crossed its routing boundary: active=%v saved=%v", app.failure, saved.failure)
			}
		})
	}
}
