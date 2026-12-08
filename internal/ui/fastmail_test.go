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

func TestFastmailBrowserSetupAndPasswordAlternative(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := blankModel(false, nil)
	m.width, m.height = 80, 24
	m.inputs[setupFieldEmail].SetValue("previous@example.com")
	m.openSetupForm(account.FastmailProvider)
	frame, cursor := m.frameAndCursor()
	view := ansi.Strip(frame)
	if m.browserOAuthSetup || m.microsoftSetup || cursor == nil || m.browserOAuthExpectedEmail != "" {
		t.Fatal("Fastmail did not open app-password setup by default")
	}
	if !strings.Contains(view, "App password") || strings.Contains(view, "Alt+B") || strings.Contains(view, "Use browser sign-in") {
		t.Fatal("new Fastmail setup did not default cleanly to app-password sign-in")
	}
	m.setupKey(tea.KeyPressMsg{Code: 'b', Mod: tea.ModAlt})
	if m.browserOAuthSetup {
		t.Fatal("Alt+B switched new Fastmail setup to browser sign-in")
	}
	m.inputs[setupFieldEmail].SetValue("person@example.com")
	m.inputs[setupFieldPassword].Reset()
	if cmd := m.connectMail(); cmd != nil || !m.failure || m.setupProvider != account.FastmailProvider {
		t.Fatal("empty Fastmail password did not remain in its own form")
	}

	// Existing Fastmail OAuth accounts still reconnect through browser sign-in
	// and can switch to an app password.
	m.prepareSignInAgain(account.Identity{Provider: account.FastmailProvider, Email: "reconnect@example.com", Auth: account.FastmailAuth, ClientID: "synthetic-client", RemoteID: "synthetic-user"})
	frame, cursor = m.frameAndCursor()
	view = ansi.Strip(frame)
	if !m.browserOAuthSetup || m.microsoftSetup || cursor != nil || m.browserOAuthExpectedEmail != "reconnect@example.com" {
		t.Fatal("Fastmail OAuth reconnect did not open browser sign-in")
	}
	for _, unwanted := range []string{"Google", "Gmail", "App password"} {
		if strings.Contains(view, unwanted) {
			t.Fatalf("Fastmail browser card exposed %q", unwanted)
		}
	}
	if _, ok := m.activeDictationTarget(); ok {
		t.Fatal("browser card exposed a hidden dictation destination")
	}
	remember := m.remember
	m.setupKey(tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl})
	if m.remember == remember {
		t.Fatal("remember shortcut did not toggle")
	}
	m, _, _ = clickZone(t, m, "setupRemember")
	if m.remember != remember {
		t.Fatal("remember click did not toggle")
	}
	m.setupKey(tea.KeyPressMsg{Code: 'p', Mod: tea.ModAlt})
	if m.browserOAuthSetup || m.setupProvider != account.FastmailProvider || m.setupMailProvider().ID != account.FastmailProvider {
		t.Fatal("Fastmail password alternative changed provider")
	}
	if !strings.Contains(m.setupView(), "App password") || strings.Contains(m.setupView(), "Alt+B") {
		t.Fatal("Fastmail alternative did not expose a password form without browser toggle")
	}
	m.prepareSignInAgain(account.Identity{Provider: account.FastmailProvider, Email: "reconnect@example.com", Auth: account.FastmailAuth, ClientID: "synthetic-client", RemoteID: "synthetic-user"})
	m, _, _ = clickZone(t, m, "setupAuth")
	if m.browserOAuthSetup || m.setupProvider != account.FastmailProvider {
		t.Fatal("app-password click changed provider")
	}
}

func TestFastmailReconnectAndNewAccountIdentity(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	identity := account.Identity{Provider: account.FastmailProvider, Email: "reconnect@example.com", Auth: account.FastmailAuth, ClientID: "synthetic-client", RemoteID: "synthetic-user"}
	m := blankModel(false, nil)
	m.email, m.identities = identity.Key(), []account.Identity{identity}
	m.signInAgain()
	if !m.browserOAuthSetup || m.setupProvider != account.FastmailProvider || m.browserOAuthExpectedEmail != identity.Email || !strings.Contains(m.setupView(), "Reconnect "+identity.Email) {
		t.Fatal("Fastmail reconnect lost the expected identity")
	}
	m.prefs.HideEmailAddresses = true
	if strings.Contains(m.setupView(), identity.Email) {
		t.Fatal("Fastmail reconnect ignored address privacy")
	}
	m.switchBrowserOAuthSetup(false)
	if m.setupProvider != account.FastmailProvider || m.inputs[setupFieldEmail].Value() != identity.Email {
		t.Fatal("Fastmail reconnect password alternative lost provider or address")
	}
	m.switchBrowserOAuthSetup(true)
	if m.browserOAuthExpectedEmail != identity.Email {
		t.Fatal("browser return lost the reconnect anchor")
	}
	m.openSetupForm(account.FastmailProvider)
	if m.browserOAuthExpectedEmail != "" || strings.Contains(m.setupView(), "Reconnect") {
		t.Fatal("new Fastmail setup inherited the reconnect anchor")
	}
	m.mode, m.busy = modeConnecting, true
	m.acceptConnection(connected{email: identity.Key(), signInRequired: true, err: mailbox.ErrAuthentication})
	if m.mode != modeSetup || !m.browserOAuthSetup || m.browserOAuthExpectedEmail != identity.Email || m.setupProvider != account.FastmailProvider {
		t.Fatal("startup authentication failure lost session-only Fastmail OAuth identity")
	}
	m.prepareSignInAgain(account.Identity{Provider: account.FastmailProvider, Email: identity.Email})
	if m.browserOAuthSetup || m.browserOAuthExpectedEmail != "" || !strings.Contains(m.setupView(), "App password") {
		t.Fatal("existing Fastmail password identity changed authentication method")
	}
	m.startAccountSetup(account.FastmailProvider)
	if m.email != "" || m.inputs[setupFieldEmail].Value() != "" || m.browserOAuthExpectedEmail != "" || m.browserOAuthSetup {
		t.Fatal("adding another Fastmail account inherited the previous mailbox or opened browser sign-in")
	}
}

func TestFastmailCancellationRejectsLateResults(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	transitions := []struct {
		name  string
		leave func(*Model)
	}{
		{"escape", func(m *Model) { m.setupKey(tea.KeyPressMsg{Code: tea.KeyEscape}) }},
		{"quit key", func(m *Model) { m.setupKey(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}) }},
		{"password alternative", func(m *Model) { m.setupKey(tea.KeyPressMsg{Code: 'p', Mod: tea.ModAlt}) }},
		{"provider chooser", func(m *Model) { m.showProviderChooser() }},
		{"replace provider", func(m *Model) { m.openSetupForm(account.GmailProvider) }},
		{"onboarding", func(m *Model) { m.startOnboarding(false) }},
		{"sample inbox", func(m *Model) { m.startDemo("") }},
		{"new account", func(m *Model) { m.startAccountSetup(account.FastmailProvider) }},
		{"account switch", func(m *Model) { m.switchAccount("work@gmail.com") }},
		{"quit", func(m *Model) { m.quit() }},
	}
	for _, transition := range transitions {
		for _, readyFirst := range []bool{false, true} {
			t.Run(transition.name+map[bool]string{false: "/starting", true: "/waiting"}[readyFirst], func(t *testing.T) {
				m := fixture(t)
				m.mode = modeSetup
				m.prepareSignInAgain(account.Identity{Provider: account.FastmailProvider, Email: "person@example.com", Auth: account.FastmailAuth})
				ctx, cancel := context.WithCancel(context.Background())
				m.cancelBrowserOAuth, m.browserOAuthAttempt, m.busy = cancel, 41, true
				login := &account.FastmailLogin{URL: "https://api.fastmail.com/oauth/authorize"}
				ready := browserOAuthReady{attempt: 41, login: login, ctx: ctx, expectedEmail: "person@example.com"}
				if readyFirst {
					if m.acceptBrowserOAuthReady(ready) == nil || m.browserOAuthLogin != login {
						t.Fatal("Fastmail ready result did not enter the waiting state")
					}
					if m.setupKey(tea.KeyPressMsg{Code: 'o', Mod: tea.ModCtrl}) == nil || !strings.Contains(m.setupView(), "Reopen browser") || !strings.Contains(m.status, "Fastmail") {
						t.Fatal("Fastmail waiting state lost provider or browser recovery")
					}
				}
				transition.leave(&m)
				if ctx.Err() == nil || m.cancelBrowserOAuth != nil || m.browserOAuthLogin != nil {
					t.Fatal("leaving Fastmail retained the pending authorization")
				}
				if m.acceptBrowserOAuthReady(ready) != nil {
					t.Fatal("cancelled Fastmail ready result scheduled work")
				}
				service, email, mode := m.service, m.email, m.mode
				late := &closedMailboxService{Service: mailbox.NewDemo()}
				if m.acceptBrowserOAuthConnected(browserOAuthConnected{attempt: 41, connected: connected{service: late, email: "fastmail:late@example.com"}}) != nil || !late.closed || m.service != service || m.email != email || m.mode != mode {
					t.Fatal("cancelled Fastmail success leaked or changed the active mailbox")
				}
			})
		}
	}
}

func TestFastmailFailureStaysRetryable(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, readyError := range []bool{false, true} {
		m := blankModel(false, nil)
		m.mode = modeSetup
		m.prepareSignInAgain(account.Identity{Provider: account.FastmailProvider, Email: "person@example.com", Auth: account.FastmailAuth})
		ctx, cancel := context.WithCancel(context.Background())
		m.cancelBrowserOAuth, m.browserOAuthAttempt, m.busy = cancel, 1, true
		failure := errors.New("Fastmail sign-in declined")
		if readyError {
			m.acceptBrowserOAuthReady(browserOAuthReady{attempt: 1, err: failure})
		} else {
			m.acceptBrowserOAuthConnected(browserOAuthConnected{attempt: 1, connected: connected{err: failure}})
		}
		if !m.browserOAuthSetup || m.setupProvider != account.FastmailProvider || m.mode != modeSetup || m.busy || !m.failure || m.status != failure.Error() || ctx.Err() == nil {
			t.Fatal("Fastmail failure lost the browser form or retained its attempt")
		}
		// Inspect the command without executing discovery or opening a browser.
		if m.setupKey(tea.KeyPressMsg{Code: tea.KeyEnter}) == nil || !m.busy || m.status != "Starting Fastmail sign-in…" {
			t.Fatal("Fastmail failure did not allow retry")
		}
		m.stopBrowserOAuth()
	}
}

func TestFastmailReconnectPreservesMailboxAndStartupIdentity(t *testing.T) {
	m := cachedStartup(t)
	identity := account.Identity{Provider: account.FastmailProvider, Email: "person@example.com", Auth: account.FastmailAuth, ClientID: "synthetic-client", RemoteID: "synthetic-user"}
	m.email, m.identities = identity.Key(), []account.Identity{identity}
	messages, store, letter := len(m.messages), m.store, m.letter
	m.compose[1].SetValue("Unsent local draft")
	m.mode = modeSetup
	m.prepareSignInAgain(identity)
	_, cancel := context.WithCancel(context.Background())
	m.cancelBrowserOAuth, m.browserOAuthAttempt, m.busy = cancel, 1, true
	service := mailbox.NewDemo()
	folders, _ := service.Folders()
	m.acceptBrowserOAuthConnected(browserOAuthConnected{attempt: 1, connected: connected{identity: identity, email: identity.Key(), service: service, folders: folders}})
	if m.mode != modeMail || m.email != identity.Key() || len(m.messages) != messages || m.store != store || m.letter != letter || m.compose[1].Value() != "Unsent local draft" {
		t.Fatal("same Fastmail mailbox reconnect discarded cached mail or drafts")
	}
	if m.currentIdentity() != identity || m.cancelBrowserOAuth != nil || m.browserOAuthLogin != nil {
		t.Fatal("Fastmail connection lost its identity or retained authorization")
	}
	registry, err := account.Accounts()
	if err != nil {
		t.Fatal(err)
	}
	registry.Accounts = append(registry.Accounts, account.Identity{Provider: identity.Provider, Email: identity.Email})
	if err := account.SaveAccounts(registry); err != nil {
		t.Fatal(err)
	}
	// Startup/background results contain no identity. They must not downgrade
	// the session's OAuth metadata to an address-only password identity.
	m.acceptConnection(connected{email: identity.Key(), service: mailbox.NewDemo(), folders: folders})
	if m.currentIdentity() != identity || m.store != store || len(m.messages) != messages || m.compose[1].Value() != "Unsent local draft" {
		t.Fatal("startup result lost Fastmail identity or mailbox state")
	}
}

func TestFastmailShutdownAndDepartedAppCleanup(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := blankModel(false, nil)
	m.mode = modeSetup
	m.prepareSignInAgain(account.Identity{Provider: account.FastmailProvider, Email: "person@example.com", Auth: account.FastmailAuth})
	ctx, cancel := context.WithCancel(context.Background())
	m.cancelBrowserOAuth = cancel
	m.browserOAuthLogin = &account.FastmailLogin{URL: "https://api.fastmail.com/oauth/authorize"}
	app := App{Model: m}
	app.CloseDictation()
	if ctx.Err() == nil {
		t.Fatal("terminal shutdown did not cancel browser authorization")
	}
	late := &closedMailboxService{Service: mailbox.NewDemo()}
	next, _ := app.Update(scopedMessage{generation: app.generation + 1, value: browserOAuthConnected{connected: connected{service: late, email: "fastmail:late@example.com"}}})
	if !late.closed || next.(App).email != app.email {
		t.Fatal("departed Fastmail result leaked or replaced current identity")
	}
}
