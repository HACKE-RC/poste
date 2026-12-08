package ui

import (
	"context"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/hacke-rc/poste/internal/account"
)

type microsoftCode struct {
	attempt uint64
	login   *account.MicrosoftLogin
	ctx     context.Context
	err     error
}
type microsoftConnected struct {
	attempt   uint64
	connected connected
}

func openMicrosoftSignIn() tea.Msg {
	return openExternalURL("https://microsoft.com/devicelogin")()
}
func (m *Model) startMicrosoft() tea.Cmd {
	if m.busy {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	m.cancelMicrosoft = cancel
	m.microsoftAttempt++
	attempt := m.microsoftAttempt
	m.busy = true
	m.setStatus("Starting Microsoft sign-in…", false)
	return func() tea.Msg {
		login, err := account.BeginMicrosoft(ctx)
		return microsoftCode{attempt: attempt, login: login, ctx: ctx, err: err}
	}
}

// stopMicrosoft invalidates in-flight results and cancels the device-code flow.
func (m *Model) stopMicrosoft() {
	if m.cancelMicrosoft == nil && m.microsoftLogin == nil {
		return
	}
	cancel := m.cancelMicrosoft
	m.cancelMicrosoft, m.microsoftLogin = nil, nil
	m.microsoftAttempt++
	m.busy = false
	if cancel != nil {
		cancel()
	}
}

func (m *Model) acceptMicrosoftCode(v microsoftCode) tea.Cmd {
	if v.attempt != m.microsoftAttempt || m.cancelMicrosoft == nil || m.mode != modeSetup || !m.microsoftSetup {
		return nil
	}
	if v.err != nil {
		m.stopMicrosoft()
		m.setStatus(v.err.Error(), true)
		return nil
	}
	m.microsoftLogin = v.login
	m.setStatus("Waiting for you to approve Poste…", false)
	remember, expected := m.remember, m.microsoftExpectedEmail
	return tea.Batch(openMicrosoftSignIn, func() tea.Msg {
		result, err := account.ConnectMicrosoft(v.ctx, v.login, remember, expected)
		connection := connected{identity: result.Identity, email: result.Identity.Key(), folders: result.Folders, notice: result.Notice, err: err}
		if result.Service != nil {
			connection.service = result.Service
		}
		return microsoftConnected{attempt: v.attempt, connected: connection}
	})
}

func (m *Model) acceptMicrosoftConnected(v microsoftConnected) tea.Cmd {
	if v.attempt != m.microsoftAttempt || m.cancelMicrosoft == nil || m.mode != modeSetup || !m.microsoftSetup {
		if v.connected.service != nil {
			closeMailboxService(v.connected.service)
		}
		return nil
	}
	m.stopMicrosoft()
	if v.connected.err != nil {
		if v.connected.service != nil {
			closeMailboxService(v.connected.service)
		}
		m.setStatus(v.connected.err.Error(), true)
		return nil
	}
	return m.afterConnection(v.connected)
}

// microsoftSetupScreen is the Microsoft sign-in, made in the browser with the
// code Microsoft gives.
func (m Model) microsoftSetupScreen() (string, zones) {
	p := themeStyles()
	w := m.setupCardWidth()
	short := m.height < 24
	var body []string
	var zs zones
	gap := func() {
		if !short {
			body = append(body, "")
		}
	}
	if m.setupReturnToMail && m.mailAddress() != "" {
		for _, line := range strings.Split(m.wrap("Reconnect "+m.privateText(m.mailAddress()), w), "\n") {
			body = append(body, p.normal.Render(line))
		}
		gap()
	}
	if m.microsoftLogin != nil {
		lead := p.quiet.Render("Enter this code at ")
		link := p.link.Render("microsoft.com/devicelogin")
		zs.add("setupLink", lipgloss.Width(lead), len(body), lipgloss.Width(link), 1, zButton)
		line, key := lead+link, p.quiet.Render("^O")
		body = append(body, line+strings.Repeat(" ", max(1, w-lipgloss.Width(line)-lipgloss.Width(key)))+key)
		gap()
		code := lipgloss.NewStyle().Foreground(p.sage).Background(p.selectedBG).Bold(true).Padding(0, 1)
		body = append(body, code.Render(m.microsoftLogin.Code.UserCode))
	} else {
		for _, line := range strings.Split(m.wrap("Sign in with your browser. No app password needed.", w), "\n") {
			body = append(body, p.normal.Render(line))
		}
		gap()
		body = append(body, m.rememberRow(w, len(body), &zs))
	}
	hints, action := "Enter sign in", "Sign in →"
	if m.busy {
		hints, action = "", ""
	}
	return m.setupFrame(setupCard{
		title: "Microsoft Outlook", switcher: !m.busy, short: short, body: body, zones: zs,
		back: m.setupBackLabel(), hints: hints, action: action,
	})
}
func (m Model) isMicrosoft() bool {
	return m.currentIdentity().Provider == account.MicrosoftProvider
}

// hasLabels reports whether the account files mail under labels, as only
// Gmail does; other providers keep each message in one folder.
func (m Model) hasLabels() bool {
	p := m.currentIdentity().Provider
	return p == "" || p == account.GmailProvider
}
