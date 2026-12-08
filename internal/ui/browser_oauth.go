package ui

import (
	"context"
	"os/exec"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/hacke-rc/poste/internal/account"
)

// browserLogin owns a provider's loopback callback listener.
type browserLogin interface {
	Close()
}

func browserLoginURL(login browserLogin) string {
	switch login := login.(type) {
	case *account.GoogleLogin:
		return login.URL
	case *account.FastmailLogin:
		return login.URL
	default:
		panic("unsupported browser OAuth login")
	}
}

type browserOAuthReady struct {
	attempt       uint64
	login         browserLogin
	ctx           context.Context
	remember      bool
	expectedEmail string
	err           error
}

type browserOAuthConnected struct {
	attempt   uint64
	connected connected
}

// discardBrowserOAuthMessage releases resources when App drops a departed view's result.
func discardBrowserOAuthMessage(msg tea.Msg) bool {
	switch v := msg.(type) {
	case browserOAuthReady:
		if v.login != nil {
			v.login.Close()
		}
	case browserOAuthConnected:
		if v.connected.service != nil {
			closeMailboxService(v.connected.service)
		}
	default:
		return false
	}
	return true
}

func openBrowserSignIn(url string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = exec.CommandContext(ctx, "xdg-open", url).Run()
		return nil
	}
}

func (m *Model) startBrowserOAuth() tea.Cmd {
	if m.busy {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	m.cancelBrowserOAuth = cancel
	m.browserOAuthAttempt++
	attempt, remember, expected := m.browserOAuthAttempt, m.remember, m.browserOAuthExpectedEmail
	m.busy = true
	provider := m.setupProvider
	m.setStatus("Starting "+m.browserOAuthLabel()+" sign-in…", false)
	return func() tea.Msg {
		var login browserLogin
		var err error
		if provider == account.FastmailProvider {
			var native *account.FastmailLogin
			native, err = account.BeginFastmail(ctx)
			if native != nil {
				login = native
			}
		} else {
			var native *account.GoogleLogin
			native, err = account.BeginGoogle(ctx)
			if native != nil {
				login = native
			}
		}
		return browserOAuthReady{attempt: attempt, login: login, ctx: ctx, remember: remember, expectedEmail: expected, err: err}
	}
}

// stopBrowserOAuth invalidates in-flight results before releasing the callback listener.
func (m *Model) stopBrowserOAuth() {
	if m.cancelBrowserOAuth == nil && m.browserOAuthLogin == nil {
		return
	}
	cancel, login := m.cancelBrowserOAuth, m.browserOAuthLogin
	m.cancelBrowserOAuth, m.browserOAuthLogin = nil, nil
	m.browserOAuthAttempt++
	m.busy = false
	if cancel != nil {
		cancel()
	}
	if login != nil {
		login.Close()
	}
}

func (m *Model) acceptBrowserOAuthReady(v browserOAuthReady) tea.Cmd {
	if v.attempt != m.browserOAuthAttempt || m.cancelBrowserOAuth == nil || m.mode != modeSetup || !m.browserOAuthSetup {
		if v.login != nil {
			v.login.Close()
		}
		return nil
	}
	if v.err != nil {
		if v.login != nil {
			v.login.Close()
		}
		m.stopBrowserOAuth()
		m.busy = false
		m.setStatus(v.err.Error(), true)
		return nil
	}
	m.browserOAuthLogin = v.login
	m.setStatus("Waiting for "+m.browserOAuthLabel()+" approval…", false)
	return tea.Batch(openBrowserSignIn(browserLoginURL(v.login)), func() tea.Msg {
		var connection connected
		switch login := v.login.(type) {
		case *account.FastmailLogin:
			result, err := account.ConnectFastmail(v.ctx, login, v.remember, v.expectedEmail)
			connection = connected{identity: result.Identity, email: result.Identity.Key(), folders: result.Folders, notice: result.Notice, err: err}
			if result.Service != nil {
				connection.service = result.Service
			}
		case *account.GoogleLogin:
			result, err := account.ConnectGoogle(v.ctx, login, v.remember, v.expectedEmail)
			connection = connected{identity: result.Identity, email: result.Identity.Key(), folders: result.Folders, notice: result.Notice, err: err}
			if result.Service != nil {
				connection.service = result.Service
			}
		default:
			panic("unsupported browser OAuth login")
		}
		return browserOAuthConnected{attempt: v.attempt, connected: connection}
	})
}

func (m *Model) acceptBrowserOAuthConnected(v browserOAuthConnected) tea.Cmd {
	if v.attempt != m.browserOAuthAttempt || m.cancelBrowserOAuth == nil || m.mode != modeSetup || !m.browserOAuthSetup {
		if v.connected.service != nil {
			closeMailboxService(v.connected.service)
		}
		return nil
	}
	m.stopBrowserOAuth()
	m.busy = false
	if v.connected.err != nil {
		if v.connected.service != nil {
			closeMailboxService(v.connected.service)
		}
		m.setStatus(v.connected.err.Error(), true)
		return nil
	}
	return m.afterConnection(v.connected)
}

func (m *Model) switchBrowserOAuthSetup(browser bool) tea.Cmd {
	m.stopBrowserOAuth()
	m.busy = false
	m.browserOAuthSetup = browser
	m.setStatus("", false)
	if !browser {
		m.prepareSetup(m.setupProvider)
		if m.browserOAuthExpectedEmail != "" {
			m.inputs[setupFieldEmail].SetValue(m.browserOAuthExpectedEmail)
		}
		m.focusSetupField(setupFieldEmail)
		return nil
	}
	for i := range m.inputs {
		m.inputs[i].Blur()
	}
	return nil
}

func (m Model) browserOAuthLabel() string {
	if m.setupProvider == account.FastmailProvider {
		return "Fastmail"
	}
	return "Google"
}

// supportsBrowserOAuth reports providers whose normal new-account setup offers
// browser OAuth. Gmail is app-password-first in onboarding until Google
// verification is complete; existing Google OAuth accounts still reconnect
// through prepareSignInAgain and CLI sign-in remains available.
func supportsBrowserOAuth(provider string) bool {
	return provider == account.FastmailProvider
}

// browserOAuthAuthRow keeps the alternative next to the sign-in method it replaces.
func browserOAuthAuthRow(w, y int, zs *zones, browser bool) string {
	p := themeStyles()
	label, key, style := "Use an app password", "Alt+P", p.quiet
	if browser {
		label, key, style = "Use browser sign-in", "Alt+B", p.link
	}
	text := style.Render(label)
	zs.add("setupAuth", 0, y, w, 1, zButton)
	return text + strings.Repeat(" ", max(1, w-lipgloss.Width(text)-len(key))) + p.quiet.Render(key)
}

func (m Model) browserOAuthSetupScreen() (string, zones) {
	p := themeStyles()
	w, short := min(44, m.setupCardWidth()), m.height < 24
	var body []string
	var zs zones
	gap := func() {
		if !short {
			body = append(body, "")
		}
	}
	if m.browserOAuthExpectedEmail != "" {
		for _, line := range strings.Split(m.wrap("Reconnect "+m.privateText(m.browserOAuthExpectedEmail), w), "\n") {
			body = append(body, p.normal.Render(line))
		}
		gap()
	}
	if m.browserOAuthLogin != nil {
		text, key := p.link.Render("Reopen browser"), p.quiet.Render("^O")
		zs.add("setupLink", 0, len(body), w, 1, zButton)
		body = append(body, text+strings.Repeat(" ", max(1, w-lipgloss.Width(text)-lipgloss.Width(key)))+key)
	} else {
		body = append(body, p.quiet.Render("Authorize Poste in your browser."))
		gap()
		body = append(body, m.rememberRow(w, len(body), &zs))
	}
	body = append(body, browserOAuthAuthRow(w, len(body), &zs, false))
	action := "Open browser →"
	if m.busy {
		action = ""
	}
	return m.setupFrame(setupCard{
		title: m.setupMailProvider().Name, width: w, switcher: !m.busy, short: short, body: body, zones: zs,
		back: m.setupBackLabel(), action: action,
	})
}
