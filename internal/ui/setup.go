package ui

import (
	"context"
	"fmt"
	"net"
	"net/mail"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// setupKey handles the sign-in form: an address and password for Gmail and
// the other IMAP providers, or the Microsoft browser sign-in.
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
		m.openMenu(menuProviders)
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
	fields := m.setupFields()
	switch key {
	case "ctrl+o":
		url := m.setupMailProvider().PasswordURL
		if url == "" {
			return nil
		}
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = exec.CommandContext(ctx, "xdg-open", url).Run()
			return nil
		}
	case "ctrl+r":
		m.remember = !m.remember
		return nil
	case "tab", "down":
		m.focusSetupField((m.field + 1) % fields)
		return textinput.Blink
	case "shift+tab", "up":
		m.focusSetupField((m.field + fields - 1) % fields)
		return textinput.Blink
	case "enter":
		if m.field < fields-1 {
			m.focusSetupField(m.field + 1)
			return textinput.Blink
		}
		return m.connectMail()
	}
	var cmd tea.Cmd
	m.inputs[m.field], cmd = m.inputs[m.field].Update(k)
	return cmd
}

// setupMailProvider is the password provider the form signs in to.
func (m Model) setupMailProvider() account.MailProvider {
	p, ok := account.MailProviderFor(m.setupProvider)
	if !ok {
		p, _ = account.MailProviderFor(account.GmailProvider)
	}
	return p
}

// setupFields counts the form's fields: address and password, then the
// IMAP and SMTP servers for a custom server.
func (m Model) setupFields() int {
	if m.setupProvider == account.CustomProvider {
		return 4
	}
	return 2
}

// prepareSetup shows the form for provider, keeping what was typed.
func (m *Model) prepareSetup(provider string) {
	m.setupProvider = provider
	p := m.setupMailProvider()
	m.inputs[0].Placeholder = p.Placeholder
	m.inputs[1].Placeholder = p.Name + " " + p.Password
	if m.field >= m.setupFields() {
		m.focusSetupField(0)
	}
}

// prepareSignInAgain fills the form for a saved account whose sign-in stopped
// working, so only its password is left to type.
func (m *Model) prepareSignInAgain(identity account.Identity) {
	m.microsoftSetup = m.microsoftSetup || identity.Provider == account.MicrosoftProvider
	if identity.Provider != account.MicrosoftProvider {
		m.prepareSetup(identity.Provider)
	}
	if identity.Provider == account.CustomProvider && identity.IMAPHost != "" {
		m.inputs[2].SetValue(net.JoinHostPort(identity.IMAPHost, strconv.Itoa(identity.IMAPPort)))
		m.inputs[3].SetValue(net.JoinHostPort(identity.SMTPHost, strconv.Itoa(identity.SMTPPort)))
	}
	m.inputs[0].SetValue(identity.Email)
	m.inputs[0].Blur()
	m.field = 1
	m.inputs[1].Focus()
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

func (m *Model) connectMail() tea.Cmd {
	p := m.setupMailProvider()
	identity := account.Identity{Provider: p.ID, Email: strings.TrimSpace(m.inputs[0].Value())}
	a, err := mail.ParseAddress(identity.Email)
	if err != nil || a.Address != identity.Email {
		m.setStatus("Enter your full "+p.Name+" email address", true)
		return nil
	}
	password := m.inputs[1].Value()
	if p.AppPasswordLength > 0 {
		password = account.NormalizePassword(password)
		if len(password) != p.AppPasswordLength {
			m.setStatus(fmt.Sprintf("Paste the %d-letter %s. Spaces are okay.", p.AppPasswordLength, p.Password), true)
			return nil
		}
	} else if strings.TrimSpace(password) == "" {
		m.setStatus("Paste your "+p.Password, true)
		return nil
	}
	if p.ID == account.CustomProvider {
		if identity.IMAPHost, identity.IMAPPort, err = account.ParseServer(m.inputs[2].Value(), 993); err != nil {
			m.setStatus("IMAP server: "+err.Error(), true)
			m.focusSetupField(2)
			return nil
		}
		if identity.SMTPHost, identity.SMTPPort, err = account.ParseServer(m.inputs[3].Value(), 465); err != nil {
			m.setStatus("SMTP server: "+err.Error(), true)
			m.focusSetupField(3)
			return nil
		}
	}
	server := identity.MailServer()
	m.busy = true
	m.setStatus("Connecting securely to "+server.Name+"…", false)
	remember := m.remember
	return func() tea.Msg {
		service := &mailbox.Gmail{Email: identity.Email, Password: password, Server: server}
		folders, err := service.Folders()
		if err != nil {
			service.Close()
			return connected{email: identity.Email, err: err}
		}
		notice := ""
		if remember {
			if err := account.SaveMail(identity, password); err != nil {
				notice = err.Error()
			}
		}
		if identity.Provider == account.GmailProvider {
			identity.Provider = ""
		}
		return connected{identity: identity, service: service, email: identity.Email, folders: folders, notice: notice}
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
	p := m.setupMailProvider()
	privacy := "Your password goes directly to " + p.Name + "."
	if p.ID == account.CustomProvider {
		privacy = "Your password goes only to the servers you enter."
	} else if p.ID == account.ProtonProvider {
		privacy = "Your password never leaves this computer."
	}
	status := styles.quiet.Render(privacy)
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
	connectWhat := p.Name
	if p.ID == account.CustomProvider {
		connectWhat = "your mail server"
	}
	var cursors zones
	lines := []string{
		wordmark() + styles.quiet.Render("  /  make room for your mail"),
		"",
		styles.strong.Render("Your inbox. A little quieter."),
		"",
		styles.normal.Render("Connect " + connectWhat + " in one small step."),
		styles.quiet.Render("Use your email address and " + article(p.Password) + " " + p.Password + "."),
		"",
	}
	field := func(label string, i int, address bool) {
		view, cursor := m.inputView(m.inputs[i], address)
		lines = append(lines, styles.quiet.Render(label))
		cursors.cursor(cursor, 0, len(lines))
		lines = append(lines, view, "")
	}
	field("EMAIL ADDRESS", 0, true)
	lines = append(lines, styles.quiet.Render(strings.ToUpper(p.Password)))
	cursors.cursor(m.inputs[1].Cursor(), 0, len(lines))
	lines = append(lines, m.inputs[1].View(), "")
	if p.ID == account.CustomProvider {
		field("IMAP SERVER  host:port", 2, false)
		field("SMTP SERVER  host:port", 3, false)
	}
	lines = append(lines, styles.accent.Render(check+" Remember in system keyring")+styles.quiet.Render("  ctrl+r"), "")
	for i, step := range p.Steps {
		if i == len(p.Steps)-1 {
			lines = append(lines, styles.quiet.Render(step))
		} else {
			lines = append(lines, styles.normal.Render(fmt.Sprintf("%d. %s", i+1, step)))
		}
	}
	keys := styles.quiet.Render("   tab next")
	if p.PasswordURL != "" {
		keys += styles.quiet.Render("   ctrl+o open " + p.Name)
	}
	lines = append(lines, "", status, "",
		styles.accent.Render("enter connect")+keys+styles.quiet.Render("   esc back"),
		"",
		styles.accent.Render("ctrl+p  Outlook, iCloud, Fastmail, Yahoo, Proton or IMAP"),
	)
	content := strings.Join(lines, "\n")
	card := lipgloss.NewStyle().Padding(1, 2).Width(w + 2).Border(lipgloss.RoundedBorder()).BorderForeground(styles.line).Render(content)
	var all zones
	all.place((m.width-lipgloss.Width(card))/2+3, (m.height-lipgloss.Height(card))/2+2, cursors)
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, card), all
}

// article is "an" before a vowel sound, as in "an app password".
func article(noun string) string {
	if noun != "" && strings.ContainsRune("aeiouAEIOU", rune(noun[0])) {
		return "an"
	}
	return "a"
}
