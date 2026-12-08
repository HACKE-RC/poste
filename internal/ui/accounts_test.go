package ui

import (
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
	"strings"
	"testing"
)

func TestAccountSwitchPreservesViewAndRejectsOldResponses(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.cursor = 2
	m.query = "subject:design"
	m.viewport.SetYOffset(3)
	old := m.generation
	m.switchAccount("work@gmail.com")
	if m.email != "work@gmail.com" || m.generation == old {
		t.Fatal("account did not switch")
	}
	a := App{m}
	for _, msg := range []tea.Msg{loaded{page: mailbox.Page{Total: 999}}, readResult{letter: mailbox.Letter{Body: "wrong account"}}, connected{email: "first@gmail.com"}, actionResult{kind: mailbox.MutationMove}} {
		next, _ := a.Update(scopedMessage{old, msg})
		a = next.(App)
		if a.email != "work@gmail.com" || a.total == 999 || (a.letter != nil && a.letter.Body == "wrong account") {
			t.Fatal("stale response crossed account boundary")
		}
	}
	m = a.Model
	m.busy = false
	m.switchAccount("you@gmail.com")
	if m.cursor != 2 || m.query != "subject:design" || m.email != "you@gmail.com" {
		t.Fatalf("lost account view: %d %s %s", m.cursor, m.query, m.email)
	}
}
func TestCancelAddAccountRestoresInbox(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.cursor = 3
	m.addAccount()
	m.chooseMenu()
	m, _ = key(m, "esc")
	if m.mode != modeMail || m.cursor != 3 || !m.demo {
		t.Fatal("cancel lost previous account")
	}
}

func TestAddAccountChoosesProviderBeforeLeavingMailbox(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, provider := range []string{"gmail", account.MicrosoftProvider, account.FastmailProvider} {
		t.Run(provider, func(t *testing.T) {
			m := fixture(t)
			m.cursor = 3
			email := m.email
			m.openMenu(menuAccounts)
			items := m.menuItems()
			if len(items) != len(m.identities)+2 || items[len(items)-1].id != "add" {
				t.Fatal("account picker must have one add entry", items)
			}
			m.menu.cursor = len(items) - 1
			m, _ = key(m, "enter")
			if m.menu.kind != menuProviders || m.mode != modeMail || m.email != email {
				t.Fatal("provider choice changed the current mailbox")
			}
			items = m.menuItems()
			if len(items) != 7 || items[0].title != "Gmail" || items[1].title != "Microsoft Outlook" || items[6].id != account.CustomProvider {
				t.Fatal("provider choices missing", items)
			}
			for i, item := range items {
				if item.id == provider {
					m.menu.cursor = i
					break
				}
			}
			m, _ = key(m, "enter")
			if m.mode != modeSetup || m.email != "" || m.returnAccount != email || m.microsoftSetup != (provider == account.MicrosoftProvider) || m.browserOAuthSetup != supportsBrowserOAuth(provider) || m.browserOAuthExpectedEmail != "" {
				t.Fatal("provider opened the wrong sign-in flow")
			}
			m, _ = key(m, "esc")
			if m.mode != modeMail || m.email != email || m.cursor != 3 {
				t.Fatal("cancelling sign-in lost the mailbox")
			}
		})
	}
	m := fixture(t)
	m.openMenu(menuAccounts)
	m, _ = key(m, "+")
	if m.menu.kind != menuProviders {
		t.Fatal("add shortcut skipped provider choice")
	}
	m, _ = key(m, "esc")
	if m.menu.kind != menuAccounts || m.mode != modeMail {
		t.Fatal("provider picker did not return to accounts")
	}
}

func TestAccountPickerIdentifiesCurrentAccount(t *testing.T) {
	m := fixture(t)
	m.email = "work@gmail.com"
	m.identities = []account.Identity{{Email: "you@gmail.com", Name: "Personal"}, {Email: "work@gmail.com", Name: "Work"}}
	m.openMenu(menuAccounts)
	if m.menu.cursor != 1 {
		t.Fatalf("account picker cursor=%d, want current account", m.menu.cursor)
	}
	items := m.menuItems()
	if strings.Count(items[1].key, "●") != 1 || strings.Contains(items[0].key, "●") {
		t.Fatalf("current account markers are ambiguous: %#v", items)
	}
	view := ansi.Strip(m.menuView())
	if !strings.Contains(view, "● work@gmail.com") || strings.Contains(view, "CURRENT") {
		t.Fatalf("current account is not explicit:\n%s", view)
	}
}

func TestSettingsAndFilteredHelpFitSmallTerminal(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.openMenu(menuAppearance)
	m.changeSetting("density")
	m.changeSetting("width")
	if m.menu.kind != menuAppearance || !m.menu.editingNumber {
		t.Fatal("numeric setting did not open inline")
	}
	m.menu.numberInput.SetValue("31")
	m.saveNumberSetting()
	p, err := account.LoadPreferences()
	if err != nil || !p.Compact || p.ListWidth != 31 || p.SendDelay != 10 {
		t.Fatal("preferences did not persist independently")
	}
	for _, size := range [][2]int{{60, 18}, {100, 30}, {160, 50}} {
		m.width, m.height = size[0], size[1]
		for _, kind := range []menuKind{menuHelp, menuCommands, menuSettings, menuAccounts, menuProviders, menuAppearance, menuReading, menuSync, menuComposing} {
			m.openMenu(kind)
			frame := m.frame()
			rows := strings.Split(frame, "\n")
			if len(rows) != m.height {
				t.Fatal("modal exceeds height")
			}
			for _, row := range rows {
				if ansi.StringWidth(row) != m.width {
					t.Fatal("modal exceeds width")
				}
			}
		}
	}
	m.openMenu(menuHelp)
	m.menu.filter.SetValue("attachment")
	items := m.menuItems()
	if len(items) == 0 || len(items) == len(m.commandItems()) {
		t.Fatal("help filter does not narrow commands")
	}
}

func TestRemoveAccountPreservesSharedState(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	id := account.Identity{Email: "only@example.com"}
	if err := account.SaveAccounts(account.Registry{Accounts: []account.Identity{id}, Active: id.Key()}); err != nil {
		t.Fatal(err)
	}
	m := New(false)
	m.width, m.height = 144, 42
	m.email = id.Key()
	m.identities = []account.Identity{id}
	m.unreadRegistry()
	rt := m.dictationRuntime
	gfx := m.graphics
	unread := m.unread
	m.openMenu(menuRemoveAccount)
	m.menu.target = id.Key()
	m.busy = false

	m.removeAccount(menuItem{id: "remove"})
	if m.dictationRuntime != rt {
		t.Fatal("removeAccount replaced shared dictationRuntime")
	}
	if m.graphics != gfx {
		t.Fatal("removeAccount replaced shared graphics state")
	}
	if m.unread != unread {
		t.Fatal("removeAccount replaced shared unread registry")
	}
	if m.width != 144 || m.height != 42 {
		t.Fatalf("removeAccount lost window size: %dx%d", m.width, m.height)
	}
}
