package ui

import (
	"context"
	"errors"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
)

func configureGoogleUI(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := account.ConfigureGoogle([]byte(`{"installed":{"client_id":"poste-ui-test.apps.googleusercontent.com","client_secret":"synthetic-test-secret"}}`)); err != nil {
		t.Fatal(err)
	}
}

func googleCallbackAddress(t *testing.T, login browserLogin) string {
	t.Helper()
	auth, err := url.Parse(browserLoginURL(login))
	if err != nil {
		t.Fatal("invalid Google authorization URL")
	}
	callback, err := url.Parse(auth.Query().Get("redirect_uri"))
	if err != nil || callback.Host == "" {
		t.Fatal("missing loopback callback")
	}
	return callback.Host
}

func assertGoogleListenerClosed(t *testing.T, address string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp4", address, 100*time.Millisecond)
	if err == nil {
		conn.Close()
		t.Fatal("cancelled Google callback listener is still open")
	}
}

func TestGoogleSetupDefaultsAndPasswordAlternative(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := blankModel(false, nil)
	m.width, m.height = 60, 18
	m.email = "previous@example.com"
	m.inputs[setupFieldEmail].SetValue(m.email)
	m.openSetupForm(account.GmailProvider)
	frame, cursor := m.frameAndCursor()
	view := ansi.Strip(frame)
	if m.browserOAuthSetup || m.microsoftSetup || cursor == nil || m.browserOAuthExpectedEmail != "" {
		t.Fatal("Gmail did not open app-password setup by default")
	}
	if !strings.Contains(view, "App password") || !strings.Contains(view, "myaccount.google.com/apppasswords") {
		t.Fatal("Gmail setup did not show the app-password form and link")
	}
	if strings.Contains(view, "Alt+B") || strings.Contains(view, "Use browser sign-in") {
		t.Fatal("new Gmail setup exposed Google browser sign-in")
	}
	m.setupKey(tea.KeyPressMsg{Code: 'b', Mod: tea.ModAlt})
	if m.browserOAuthSetup {
		t.Fatal("Alt+B switched new Gmail setup to browser sign-in")
	}

	// Existing Google OAuth accounts still reconnect through browser sign-in
	// and can switch to an app password.
	m.prepareSignInAgain(account.Identity{Email: "reconnect@example.com", Auth: account.GoogleAuth})
	frame, cursor = m.frameAndCursor()
	view = ansi.Strip(frame)
	if !m.browserOAuthSetup || m.microsoftSetup || cursor != nil || m.browserOAuthExpectedEmail != "reconnect@example.com" {
		t.Fatal("Google OAuth reconnect did not open browser sign-in")
	}
	if strings.Contains(view, "App password") {
		t.Fatal("browser sign-in exposed the password form")
	}
	if _, ok := m.activeDictationTarget(); ok {
		t.Fatal("browser setup accepted dictation into a hidden input")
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
	if m.browserOAuthSetup || !strings.Contains(m.setupView(), "App password") || strings.Contains(m.setupView(), "Alt+B") {
		t.Fatal("Alt+P did not switch Google reconnect to app-password sign-in")
	}
	m.prepareSignInAgain(account.Identity{Email: "reconnect@example.com", Auth: account.GoogleAuth})
	m, _, _ = clickZone(t, m, "setupAuth")
	if m.browserOAuthSetup {
		t.Fatal("app-password target did not switch Google reconnect to the password form")
	}
	for _, provider := range []string{account.ICloudProvider, account.YahooProvider, account.ProtonProvider, account.CustomProvider} {
		m.openSetupForm(provider)
		if m.browserOAuthSetup || m.microsoftSetup {
			t.Fatalf("browser sign-in leaked into %s", provider)
		}
	}
	m.openSetupForm(account.MicrosoftProvider)
	if !m.microsoftSetup || m.browserOAuthSetup {
		t.Fatal("Outlook no longer uses Microsoft sign-in")
	}
	m.openSetupForm(account.FastmailProvider)
	if !m.browserOAuthSetup || m.microsoftSetup {
		t.Fatal("Fastmail no longer uses browser sign-in")
	}
}

func TestGoogleCancellationClosesListenerAndRejectsReady(t *testing.T) {
	configureGoogleUI(t)
	for _, readyFirst := range []bool{false, true} {
		for _, key := range []tea.KeyPressMsg{{Code: tea.KeyEscape}, {Code: 'c', Mod: tea.ModCtrl}, {Code: 'p', Mod: tea.ModAlt}} {
			m := blankModel(false, nil)
			m.mode = modeSetup
			m.prepareSignInAgain(account.Identity{Email: "reconnect@example.com", Auth: account.GoogleAuth})
			m.remember = false
			cmd := m.setupKey(tea.KeyPressMsg{Code: tea.KeyEnter})
			if cmd == nil || !m.busy || m.cancelBrowserOAuth == nil {
				t.Fatal("Enter did not start Google sign-in")
			}
			ready, ok := cmd().(browserOAuthReady)
			if !ok || ready.err != nil || ready.login == nil {
				t.Fatal("could not prepare local Google sign-in")
			}
			t.Cleanup(ready.login.Close)
			if ready.remember || ready.expectedEmail != "reconnect@example.com" {
				t.Fatal("Google attempt lost remember or expected identity")
			}
			address := googleCallbackAddress(t, ready.login)
			if readyFirst {
				if m.acceptBrowserOAuthReady(ready) == nil || m.browserOAuthLogin != ready.login {
					t.Fatal("ready sign-in did not wait for browser approval")
				}
				if m.setupKey(tea.KeyPressMsg{Code: 'o', Mod: tea.ModCtrl}) == nil {
					t.Fatal("Ctrl+O did not offer to reopen the browser")
				}
				if !strings.Contains(m.setupView(), "Reopen browser") {
					t.Fatal("waiting screen has no browser recovery target")
				}
			}
			m.setupKey(key)
			if m.cancelBrowserOAuth != nil || m.browserOAuthLogin != nil || m.busy || ready.ctx.Err() == nil || m.browserOAuthAttempt == ready.attempt {
				t.Fatal("cancellation retained the pending Google sign-in")
			}
			if cmd := m.acceptBrowserOAuthReady(ready); cmd != nil || m.failure {
				t.Fatal("cancelled Google ready result changed the screen")
			}
			assertGoogleListenerClosed(t, address)
			attempt := m.browserOAuthAttempt
			m.stopBrowserOAuth()
			if m.browserOAuthAttempt != attempt {
				t.Fatal("stopping an inactive Google sign-in is not idempotent")
			}
		}
	}
}

type closedMailboxService struct {
	mailbox.Service
	closed bool
}

func (s *closedMailboxService) Close() {
	s.closed = true
	closeMailboxService(s.Service)
}

func TestGoogleCancelledSuccessNeverReplacesMailbox(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	original, originalEmail := m.service, m.email
	late := &closedMailboxService{Service: mailbox.NewDemo()}
	m.browserOAuthAttempt = 2
	if cmd := m.acceptBrowserOAuthConnected(browserOAuthConnected{attempt: 1, connected: connected{service: late, email: "late@example.com"}}); cmd != nil {
		t.Fatal("stale success scheduled work")
	}
	if !late.closed || m.service != original || m.email != originalEmail || m.mode != modeMail {
		t.Fatal("stale Google success replaced the current mailbox or leaked its service")
	}
	// A result with a matching attempt is still stale after its form has left.
	late = &closedMailboxService{Service: mailbox.NewDemo()}
	m.acceptBrowserOAuthConnected(browserOAuthConnected{attempt: 2, connected: connected{service: late}})
	if !late.closed || m.service != original {
		t.Fatal("departed Google form accepted a late success")
	}
}

func TestGoogleFailureKeepsBrowserFormAndAllowsRetry(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, readyError := range []bool{false, true} {
		m := blankModel(false, nil)
		m.mode = modeSetup
		m.prepareSignInAgain(account.Identity{Email: "reconnect@example.com", Auth: account.GoogleAuth})
		ctx, cancel := context.WithCancel(context.Background())
		m.cancelBrowserOAuth, m.browserOAuthAttempt, m.busy = cancel, 1, true
		failure := errors.New("Google sign-in declined")
		if readyError {
			m.acceptBrowserOAuthReady(browserOAuthReady{attempt: 1, err: failure})
		} else {
			m.acceptBrowserOAuthConnected(browserOAuthConnected{attempt: 1, connected: connected{err: failure}})
		}
		if !m.browserOAuthSetup || m.mode != modeSetup || m.busy || !m.failure || m.status != failure.Error() || m.cancelBrowserOAuth != nil || ctx.Err() == nil {
			t.Fatal("Google failure abandoned its browser form or retained the attempt")
		}
		if m.setupKey(tea.KeyPressMsg{Code: tea.KeyEnter}) == nil || !m.busy {
			t.Fatal("Google failure did not allow another attempt")
		}
		m.stopBrowserOAuth()
	}
}

func TestGoogleReconnectAnchorsExpectedMailboxOnly(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	identity := account.Identity{Email: "reconnect@example.com", Auth: account.GoogleAuth}
	m := blankModel(false, nil)
	m.email, m.identities = identity.Key(), []account.Identity{identity}
	m.signInAgain()
	if !m.browserOAuthSetup || m.browserOAuthExpectedEmail != identity.Email || !strings.Contains(m.setupView(), "Reconnect "+identity.Email) {
		t.Fatal("Google reconnect did not preserve the expected mailbox")
	}
	m.prefs.HideEmailAddresses = true
	if strings.Contains(m.setupView(), identity.Email) {
		t.Fatal("Google reconnect ignored address privacy")
	}
	m.openSetupForm(account.GmailProvider)
	if m.browserOAuthExpectedEmail != "" || strings.Contains(m.setupView(), "Reconnect") {
		t.Fatal("new Google account inherited the reconnect identity")
	}
	// Authentication failures during restore must use the saved Google method,
	// including session identities that were not persisted in the registry.
	m.mode, m.busy = modeConnecting, true
	m.acceptConnection(connected{email: identity.Key(), signInRequired: true, err: mailbox.ErrAuthentication})
	if !m.browserOAuthSetup || m.browserOAuthExpectedEmail != identity.Email || m.mode != modeSetup {
		t.Fatal("restoring Google credentials opened the password form")
	}
	m.prepareSignInAgain(account.Identity{Email: identity.Email})
	if m.browserOAuthSetup || m.browserOAuthExpectedEmail != "" || m.inputs[setupFieldEmail].Value() != identity.Email || !strings.Contains(m.setupView(), "App password") {
		t.Fatal("existing Gmail app-password identity lost its sign-in method")
	}
}

func TestGoogleConnectionPreservesSameMailboxState(t *testing.T) {
	m := cachedStartup(t)
	identity := account.Identity{Email: m.email, Auth: account.GoogleAuth, ClientID: "synthetic-client", RemoteID: "synthetic-user"}
	messages, draftSubject := len(m.messages), "Unsent local draft"
	m.compose[1].SetValue(draftSubject)
	m.mode = modeSetup
	m.prepareSignInAgain(identity)
	_, cancel := context.WithCancel(context.Background())
	m.cancelBrowserOAuth, m.browserOAuthAttempt, m.busy = cancel, 1, true
	service := mailbox.NewDemo()
	folders, _ := service.Folders()
	m.acceptBrowserOAuthConnected(browserOAuthConnected{attempt: 1, connected: connected{identity: identity, email: identity.Key(), service: service, folders: folders}})
	if m.mode != modeMail || m.email != identity.Key() || len(m.messages) != messages || m.compose[1].Value() != draftSubject {
		t.Fatal("upgrading the same Gmail mailbox discarded cached mail or local draft state")
	}
	if m.currentIdentity().Auth != account.GoogleAuth || m.cancelBrowserOAuth != nil || m.browserOAuthLogin != nil {
		t.Fatal("Google identity was not retained or its login was not released")
	}
}

func TestDiscardGoogleResourcesFromDepartedView(t *testing.T) {
	configureGoogleUI(t)
	login, err := account.BeginGoogle(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(login.Close)
	address := googleCallbackAddress(t, login)
	if !discardBrowserOAuthMessage(browserOAuthReady{login: login}) {
		t.Fatal("departed Google ready message was not recognized")
	}
	assertGoogleListenerClosed(t, address)
	service := &closedMailboxService{Service: mailbox.NewDemo()}
	if !discardBrowserOAuthMessage(browserOAuthConnected{connected: connected{service: service}}) || !service.closed {
		t.Fatal("departed Google success service was not released")
	}
	if discardBrowserOAuthMessage(connected{}) {
		t.Fatal("Google cleanup consumed an unrelated provider result")
	}
}

func TestGoogleSetupHitCacheTracksBrowserLayout(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := blankModel(false, nil)
	m.mode = modeSetup
	m.prepareSignInAgain(account.Identity{Email: "reconnect@example.com", Auth: account.GoogleAuth})
	m.browserOAuthExpectedEmail = ""
	initial := m.drawnKey()
	m.browserOAuthExpectedEmail = "reconnect@example.com"
	reconnect := m.drawnKey()
	if initial == reconnect {
		t.Fatal("reconnect identity did not invalidate setup hit positions")
	}
	m.prefs.HideEmailAddresses = true
	if m.drawnKey() == reconnect {
		t.Fatal("masked reconnect identity did not invalidate setup hit positions")
	}
	m.browserOAuthLogin = &account.GoogleLogin{URL: "https://accounts.google.com/o/oauth2/v2/auth"}
	waiting := m.drawnKey()
	m.browserOAuthLogin = nil
	if m.drawnKey() == waiting {
		t.Fatal("waiting browser state did not invalidate setup hit positions")
	}
	m.switchBrowserOAuthSetup(false)
	if m.drawnKey() == initial {
		t.Fatal("password alternative did not invalidate setup hit positions")
	}
}

func TestAppDiscardsDepartedGoogleSuccess(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	app := App{Model: fixture(t)}
	service := &closedMailboxService{Service: mailbox.NewDemo()}
	email := app.email
	next, _ := app.Update(scopedMessage{
		generation: app.generation + 1,
		value:      browserOAuthConnected{connected: connected{service: service, email: "late@example.com"}},
	})
	app = next.(App)
	if !service.closed || app.email != email {
		t.Fatal("departed view's Google success leaked or replaced the current mailbox")
	}
}
