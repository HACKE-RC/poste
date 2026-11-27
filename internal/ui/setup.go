package ui

import (
	"net/mail"
	"os/exec"
	"strings"

	"poste/internal/account"
	"poste/internal/mailbox"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// setupKey handles the sign-in form: Gmail's address and app password, or
// the Microsoft browser sign-in.
func (m *Model) setupKey(k tea.KeyPressMsg) tea.Cmd {
	key := k.String()
	if key == "esc" || key == "ctrl+c" {
		return m.leaveSetup(key)
	}
	if m.busy {
		if m.microsoftLogin != nil && key == "ctrl+o" {
			return openMicrosoftSignIn
		}
		return nil
	}
	if key == "ctrl+p" {
		m.microsoftSetup = !m.microsoftSetup
		m.setStatus("", false)
		return nil
	}
	if m.microsoftSetup {
		switch key {
		case "enter":
			return m.startMicrosoft()
		case "ctrl+r":
			m.remember = !m.remember
		}
		return nil
	}
	switch key {
	case "ctrl+o":
		return func() tea.Msg {
			_ = exec.Command("xdg-open", "https://myaccount.google.com/apppasswords").Run()
			return nil
		}
	case "ctrl+r":
		m.remember = !m.remember
		return nil
	case "tab", "shift+tab":
		m.focusSetupField(1 - m.field)
		return textinput.Blink
	case "enter":
		if m.field == 0 {
			m.focusSetupField(1)
			return textinput.Blink
		}
		return m.connectGmail()
	}
	var cmd tea.Cmd
	m.inputs[m.field], cmd = m.inputs[m.field].Update(k)
	return cmd
}

// leaveSetup handles Esc and Ctrl+C. Esc first cancels a Microsoft sign-in in
// progress, then returns to the account setup was opened from; with nowhere
// to return to, either key quits.
func (m *Model) leaveSetup(key string) tea.Cmd {
	if m.cancelMicrosoft != nil {
		m.cancelMicrosoft()
		m.cancelMicrosoft = nil
		m.microsoftAttempt++
		m.microsoftLogin = nil
		m.busy = false
		m.setStatus("Sign-in cancelled", false)
		if key == "esc" {
			return nil
		}
	}
	if key == "esc" && m.returnAccount != "" {
		m.busy = false
		return m.switchAccount(m.returnAccount)
	}
	return m.quit()
}

func (m *Model) focusSetupField(field int) {
	m.inputs[m.field].Blur()
	m.field = field
	m.inputs[m.field].Focus()
}

func (m *Model) connectGmail() tea.Cmd {
	email := strings.TrimSpace(m.inputs[0].Value())
	a, err := mail.ParseAddress(email)
	if err != nil || a.Address != email {
		m.setStatus("Enter your full Gmail or Google Workspace email address", true)
		return nil
	}
	password := account.NormalizePassword(m.inputs[1].Value())
	if len(password) != 16 {
		m.setStatus("Paste the 16-letter app password from Google. Spaces are okay.", true)
		return nil
	}
	m.busy = true
	m.setStatus("Connecting securely to Gmail…", false)
	remember := m.remember
	return func() tea.Msg {
		service := &mailbox.Gmail{Email: email, Password: password}
		folders, err := service.Folders()
		if err != nil {
			return connected{email: email, err: err}
		}
		notice := ""
		if remember {
			if err := account.Save(account.Config{Email: email}, password); err != nil {
				notice = err.Error()
			}
		}
		return connected{service: service, email: email, folders: folders, notice: notice}
	}
}

func (m Model) setupView() string {
	view, _ := m.setupScreen()
	return view
}

// setupScreen is the sign-in card and the terminal cursor of its focused field.
func (m Model) setupScreen() (string, zones) {
	if m.microsoftSetup {
		return m.microsoftSetupView(), nil
	}
	styles := themeStyles()
	w := min(66, m.width-8)
	check := "[ ]"
	if m.remember {
		check = "[✓]"
	}
	status := styles.quiet.Render("Your password goes directly to Google.")
	if m.status != "" {
		style := styles.quiet
		if m.failure {
			style = styles.warning
		}
		status = style.Render(m.wrap(m.status, w-4))
	}
	if indicator := m.dictationIndicator(); indicator != "" {
		status = styles.accent.Render(m.wrap(indicator, w-4))
	} else if m.busy {
		status = m.spin.View() + " " + status
	}
	address, addressCursor := m.inputView(m.inputs[0], true)
	var cursors zones
	cursors.cursor(addressCursor, 0, 8)
	cursors.cursor(m.inputs[1].Cursor(), 0, 11)
	content := strings.Join([]string{
		styles.accent.Bold(true).Render("poste") + styles.quiet.Render("  /  make room for your mail"),
		"",
		styles.strong.Render("Your inbox. A little quieter."),
		"",
		styles.normal.Render("Connect Gmail in one small step."),
		styles.quiet.Render("Use your email and a Google app password."),
		"",
		styles.quiet.Render("EMAIL ADDRESS"),
		address,
		"",
		styles.quiet.Render("APP PASSWORD"),
		m.inputs[1].View(),
		"",
		styles.accent.Render(check+" Remember in system keyring") + styles.quiet.Render("  ctrl+r"),
		"",
		styles.normal.Render("1. Open myaccount.google.com/apppasswords"),
		styles.normal.Render("2. Name it “poste”, then paste the generated code"),
		styles.quiet.Render("Requires 2-Step Verification. Managed accounts may restrict it."),
		"",
		status,
		"",
		styles.accent.Render("enter connect") + styles.quiet.Render("   tab next   ctrl+o open Google   esc quit"),
		"",
		styles.accent.Render("ctrl+p  Sign in with Microsoft"),
	}, "\n")
	card := lipgloss.NewStyle().Padding(1, 2).Width(w + 2).Border(lipgloss.RoundedBorder()).BorderForeground(styles.line).Render(content)
	var all zones
	all.place((m.width-lipgloss.Width(card))/2+3, (m.height-lipgloss.Height(card))/2+2, cursors)
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, card), all
}
