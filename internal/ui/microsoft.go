package ui

import (
	"context"
	"os/exec"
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
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, "xdg-open", "https://microsoft.com/devicelogin").Run()
	return nil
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
func (m *Model) acceptMicrosoftCode(v microsoftCode) tea.Cmd {
	if v.attempt != m.microsoftAttempt {
		return nil
	}
	if v.err != nil {
		if m.cancelMicrosoft != nil {
			m.cancelMicrosoft()
			m.cancelMicrosoft = nil
		}
		m.busy = false
		m.setStatus(v.err.Error(), true)
		return nil
	}
	m.microsoftLogin = v.login
	m.setStatus("Enter this code in your browser, then approve Poste.", false)
	remember, expected := m.remember, m.mailAddress()
	return tea.Batch(openMicrosoftSignIn, func() tea.Msg {
		result, err := account.ConnectMicrosoft(v.ctx, v.login, remember, expected)
		return microsoftConnected{attempt: v.attempt, connected: connected{identity: result.Identity, email: result.Identity.Key(), service: result.Service, folders: result.Folders, notice: result.Notice, err: err}}
	})
}

func (m *Model) acceptMicrosoftConnected(v microsoftConnected) tea.Cmd {
	if v.attempt != m.microsoftAttempt {
		return nil
	}
	if m.cancelMicrosoft != nil {
		m.cancelMicrosoft()
		m.cancelMicrosoft = nil
	}
	m.microsoftLogin = nil
	return m.afterConnection(v.connected)
}

func (m Model) microsoftSetupView() string {
	s := themeStyles()
	w := max(24, min(66, m.width-8))
	content := wordmark() + "\n\n" + s.strong.Render("Sign in with Microsoft") + "\n" + s.quiet.Render("Outlook · Hotmail · Microsoft 365") + "\n\n"
	if m.microsoftLogin != nil {
		content += s.quiet.Render("microsoft.com/devicelogin") + "\n\n" + s.accent.Bold(true).Render(m.microsoftLogin.Code.UserCode) + "\n\n"
	} else {
		content += s.normal.Render("Sign in in your browser. No app password needed.") + "\n\n"
		check := "[ ]"
		if m.remember {
			check = "[✓]"
		}
		content += s.accent.Render(check+" Remember in system keyring") + s.quiet.Render("  ctrl+r") + "\n\n"
	}
	if m.busy {
		content += m.spin.View() + " "
	}
	style := s.quiet
	if m.failure {
		style = s.warning
	}
	content += style.Render(m.wrap(m.status, w-4)) + "\n\n"
	if m.busy {
		content += s.quiet.Render("ctrl+o open browser   esc cancel")
	} else {
		content += s.accent.Render("enter sign in") + s.quiet.Render("   ctrl+p other providers   esc back")
	}
	card := lipgloss.NewStyle().Padding(1, 2).Width(w + 2).Border(lipgloss.RoundedBorder()).BorderForeground(s.line).Render(content)
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, card)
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
