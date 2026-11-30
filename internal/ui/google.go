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

type googleReady struct {
	attempt       uint64
	login         *account.GoogleLogin
	ctx           context.Context
	remember      bool
	expectedEmail string
	err           error
}

type googleConnected struct {
	attempt   uint64
	connected connected
}

// discardGoogleMessage releases resources when App drops a departed view's result.
func discardGoogleMessage(msg tea.Msg) bool {
	switch v := msg.(type) {
	case googleReady:
		if v.login != nil {
			v.login.Close()
		}
	case googleConnected:
		if v.connected.service != nil {
			closeMailboxService(v.connected.service)
		}
	default:
		return false
	}
	return true
}

func openGoogleSignIn(url string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = exec.CommandContext(ctx, "xdg-open", url).Run()
		return nil
	}
}

func (m *Model) startGoogle() tea.Cmd {
	if m.busy {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	m.cancelGoogle = cancel
	m.googleAttempt++
	attempt, remember, expected := m.googleAttempt, m.remember, m.googleExpectedEmail
	m.busy = true
	m.setStatus("Starting Google sign-in…", false)
	return func() tea.Msg {
		login, err := account.BeginGoogle(ctx)
		return googleReady{attempt: attempt, login: login, ctx: ctx, remember: remember, expectedEmail: expected, err: err}
	}
}

// stopGoogle invalidates in-flight results before releasing the callback listener.
func (m *Model) stopGoogle() {
	if m.cancelGoogle == nil && m.googleLogin == nil {
		return
	}
	cancel, login := m.cancelGoogle, m.googleLogin
	m.cancelGoogle, m.googleLogin = nil, nil
	m.googleAttempt++
	m.busy = false
	if cancel != nil {
		cancel()
	}
	if login != nil {
		login.Close()
	}
}

func (m *Model) acceptGoogleReady(v googleReady) tea.Cmd {
	if v.attempt != m.googleAttempt || m.cancelGoogle == nil || m.mode != modeSetup || !m.googleSetup {
		if v.login != nil {
			v.login.Close()
		}
		return nil
	}
	if v.err != nil {
		if v.login != nil {
			v.login.Close()
		}
		m.stopGoogle()
		m.busy = false
		m.setStatus(v.err.Error(), true)
		return nil
	}
	m.googleLogin = v.login
	m.setStatus("Waiting for Google approval…", false)
	return tea.Batch(openGoogleSignIn(v.login.URL), func() tea.Msg {
		result, err := account.ConnectGoogle(v.ctx, v.login, v.remember, v.expectedEmail)
		connection := connected{identity: result.Identity, email: result.Identity.Key(), folders: result.Folders, notice: result.Notice, err: err}
		if result.Service != nil {
			connection.service = result.Service
		}
		return googleConnected{attempt: v.attempt, connected: connection}
	})
}

func (m *Model) acceptGoogleConnected(v googleConnected) tea.Cmd {
	if v.attempt != m.googleAttempt || m.cancelGoogle == nil || m.mode != modeSetup || !m.googleSetup {
		if v.connected.service != nil {
			closeMailboxService(v.connected.service)
		}
		return nil
	}
	m.stopGoogle()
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

func (m *Model) switchGoogleSetup(browser bool) tea.Cmd {
	m.stopGoogle()
	m.busy = false
	m.googleSetup = browser
	m.setStatus("", false)
	if !browser {
		m.prepareSetup(account.GmailProvider)
		if m.googleExpectedEmail != "" {
			m.inputs[setupFieldEmail].SetValue(m.googleExpectedEmail)
		}
		m.focusSetupField(setupFieldEmail)
		return nil
	}
	for i := range m.inputs {
		m.inputs[i].Blur()
	}
	return nil
}

// googleAuthRow keeps the alternative next to the sign-in method it replaces.
func googleAuthRow(w, y int, zs *zones, browser bool) string {
	p := themeStyles()
	label, key := "Use an app password", "Alt+P"
	if browser {
		label, key = "Use browser sign-in", "Alt+B"
	}
	text := p.link.Render(label)
	zs.add("setupAuth", 0, y, w, 1, zButton)
	return text + strings.Repeat(" ", max(1, w-lipgloss.Width(text)-len(key))) + p.quiet.Render(key)
}

func (m Model) googleSetupScreen() (string, zones) {
	p := themeStyles()
	w, short := m.setupCardWidth(), m.height < 24
	var body []string
	var zs zones
	gap := func() {
		if !short {
			body = append(body, "")
		}
	}
	if m.googleExpectedEmail != "" {
		for _, line := range strings.Split(m.wrap("Reconnect "+m.privateText(m.googleExpectedEmail), w), "\n") {
			body = append(body, p.normal.Render(line))
		}
		gap()
	}
	if m.googleLogin != nil {
		text, key := p.link.Render("Reopen browser"), p.quiet.Render("^O")
		zs.add("setupLink", 0, len(body), w, 1, zButton)
		body = append(body, text+strings.Repeat(" ", max(1, w-lipgloss.Width(text)-lipgloss.Width(key)))+key)
	} else {
		body = append(body, p.normal.Render("Sign in with your browser."))
		gap()
		body = append(body, m.rememberRow(w, len(body), &zs))
	}
	gap()
	body = append(body, googleAuthRow(w, len(body), &zs, false))
	hints, action := "Enter sign in", "Sign in →"
	if m.busy {
		hints, action = "", ""
	}
	return m.setupFrame(setupCard{
		title: "Gmail", switcher: !m.busy, short: short, body: body, zones: zs,
		back: m.setupBackLabel(), hints: hints, action: action,
	})
}
