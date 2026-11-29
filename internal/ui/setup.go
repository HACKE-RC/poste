package ui

import (
	"context"
	"fmt"
	"net"
	"net/mail"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

const (
	setupFieldEmail        = 0
	setupFieldPassword     = 1
	setupFieldIMAPServer   = 2
	setupFieldSMTPServer   = 3
	setupFieldIMAPUser     = 4
	setupFieldSMTPUser     = 5
	setupFieldSMTPPassword = 6
)

func isSetupPasswordField(field int) bool {
	return field == setupFieldPassword || field == setupFieldSMTPPassword
}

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
	order := m.setupFieldOrder()
	pos := slices.Index(order, m.field)
	if pos < 0 {
		pos = 0
		m.focusSetupField(order[0])
	}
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
	case "ctrl+l":
		if m.setupProvider != account.CustomProvider {
			return nil
		}
		m.setupSplitAuth = !m.setupSplitAuth
		if m.setupSplitAuth {
			m.focusSetupField(setupFieldIMAPUser)
		} else if !slices.Contains(m.setupFieldOrder(), m.field) {
			m.focusSetupField(setupFieldSMTPServer)
		}
		return textinput.Blink
	case "tab", "down":
		m.focusSetupField(order[(pos+1)%len(order)])
		return textinput.Blink
	case "shift+tab", "up":
		m.focusSetupField(order[(pos+len(order)-1)%len(order)])
		return textinput.Blink
	case "enter":
		if pos < len(order)-1 {
			m.focusSetupField(order[pos+1])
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

// setupFieldOrder returns the active input indices in top-to-bottom visual order.
func (m Model) setupFieldOrder() []int {
	if m.setupProvider != account.CustomProvider {
		return []int{setupFieldEmail, setupFieldPassword}
	}
	if m.setupSplitAuth {
		return []int{
			setupFieldEmail,
			setupFieldIMAPServer,
			setupFieldIMAPUser,
			setupFieldPassword,
			setupFieldSMTPServer,
			setupFieldSMTPUser,
			setupFieldSMTPPassword,
		}
	}
	return []int{setupFieldEmail, setupFieldPassword, setupFieldIMAPServer, setupFieldSMTPServer}
}

// prepareSetup shows the form for provider, keeping what was typed.
func (m *Model) prepareSetup(provider string) {
	m.setupProvider = provider
	if provider != account.CustomProvider {
		m.setupSplitAuth = false
	}
	p := m.setupMailProvider()
	m.inputs[setupFieldEmail].Placeholder = p.Placeholder
	m.inputs[setupFieldPassword].Placeholder = p.Name + " " + p.Password
	if !slices.Contains(m.setupFieldOrder(), m.field) {
		m.focusSetupField(setupFieldEmail)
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
		m.inputs[setupFieldIMAPServer].SetValue(net.JoinHostPort(identity.IMAPHost, strconv.Itoa(identity.IMAPPort)))
		m.inputs[setupFieldSMTPServer].SetValue(net.JoinHostPort(identity.SMTPHost, strconv.Itoa(identity.SMTPPort)))
		m.inputs[setupFieldIMAPUser].SetValue(identity.IMAPUser)
		m.inputs[setupFieldSMTPUser].SetValue(identity.SMTPUser)
		hasSeparateSMTP := identity.IMAPUser != "" || identity.SMTPUser != ""
		if !hasSeparateSMTP {
			if smtpPass, err := account.SMTPPassword(identity.Email); err == nil && smtpPass != "" {
				hasSeparateSMTP = true
			}
		}
		m.setupSplitAuth = hasSeparateSMTP
	}
	m.inputs[setupFieldEmail].SetValue(identity.Email)
	m.focusSetupField(setupFieldPassword)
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
	identity := account.Identity{Provider: p.ID, Email: strings.TrimSpace(m.inputs[setupFieldEmail].Value())}
	a, err := mail.ParseAddress(identity.Email)
	if err != nil || a.Address != identity.Email {
		m.setStatus("Enter your full "+p.Name+" email address", true)
		m.focusSetupField(setupFieldEmail)
		return nil
	}
	password := m.inputs[setupFieldPassword].Value()
	if p.AppPasswordLength > 0 {
		password = account.NormalizePassword(password)
		if len(password) != p.AppPasswordLength {
			m.setStatus(fmt.Sprintf("Paste the %d-letter %s. Spaces are okay.", p.AppPasswordLength, p.Password), true)
			m.focusSetupField(setupFieldPassword)
			return nil
		}
	} else if strings.TrimSpace(password) == "" {
		m.setStatus("Paste your "+p.Password, true)
		m.focusSetupField(setupFieldPassword)
		return nil
	}
	var smtpPassword string
	if p.ID == account.CustomProvider {
		if identity.IMAPHost, identity.IMAPPort, err = account.ParseServer(m.inputs[setupFieldIMAPServer].Value(), 993); err != nil {
			m.setStatus("IMAP server: "+err.Error(), true)
			m.focusSetupField(setupFieldIMAPServer)
			return nil
		}
		if identity.SMTPHost, identity.SMTPPort, err = account.ParseServer(m.inputs[setupFieldSMTPServer].Value(), 465); err != nil {
			m.setStatus("SMTP server: "+err.Error(), true)
			m.focusSetupField(setupFieldSMTPServer)
			return nil
		}
		if m.setupSplitAuth {
			imapUser := strings.TrimSpace(m.inputs[setupFieldIMAPUser].Value())
			if imapUser != "" && imapUser != identity.Email {
				identity.IMAPUser = imapUser
			}
			smtpUser := strings.TrimSpace(m.inputs[setupFieldSMTPUser].Value())
			effectiveIMAPUser := identity.Email
			if identity.IMAPUser != "" {
				effectiveIMAPUser = identity.IMAPUser
			}
			if smtpUser != "" && smtpUser != effectiveIMAPUser {
				identity.SMTPUser = smtpUser
			}
			smtpPassword = m.inputs[setupFieldSMTPPassword].Value()
		}
	}
	server := identity.MailServer()
	verifySMTP := p.ID == account.CustomProvider
	m.busy = true
	m.setStatus("Connecting securely to "+server.Name+"…", false)
	remember := m.remember
	return func() tea.Msg {
		service := &mailbox.Gmail{
			Email:        identity.Email,
			Password:     password,
			IMAPUser:     identity.IMAPUser,
			SMTPUser:     identity.SMTPUser,
			SMTPPassword: smtpPassword,
			Server:       server,
		}
		folders, err := service.Folders()
		if err != nil {
			service.Close()
			return connected{email: identity.Email, err: err}
		}
		if verifySMTP {
			if err := service.VerifySMTP(); err != nil {
				service.Close()
				return connected{email: identity.Email, err: err}
			}
		}
		notice := ""
		if remember {
			if err := account.SaveMailCredentials(identity, password, smtpPassword); err != nil {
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
		privacy = "Your credentials go only to the servers you enter."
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
	innerWidth := max(1, w-4)
	var cursors zones
	lines := []string{
		wordmark() + styles.quiet.Render("  /  make room for your mail"),
		"",
	}
	addWrapped := func(style lipgloss.Style, text string) {
		for line := range strings.SplitSeq(m.wrap(text, innerWidth), "\n") {
			lines = append(lines, style.Render(line))
		}
	}
	field := func(label string, i int, address, gap bool) {
		var view string
		var cursor *tea.Cursor
		if isSetupPasswordField(i) {
			view, cursor = m.inputs[i].View(), m.inputs[i].Cursor()
		} else {
			view, cursor = m.inputView(m.inputs[i], address)
		}
		lines = append(lines, styles.quiet.Render(label))
		cursors.cursor(cursor, 0, len(lines))
		lines = append(lines, view)
		if gap {
			lines = append(lines, "")
		}
	}
	if p.ID == account.CustomProvider && m.setupSplitAuth {
		addWrapped(styles.normal, "Connect "+connectWhat+" with separate logins.")
		addWrapped(styles.quiet, "Blank logins reuse your email or IMAP password.")
		lines = append(lines, "")
		field("EMAIL ADDRESS  From", setupFieldEmail, true, true)
		field("IMAP SERVER  host:port", setupFieldIMAPServer, false, false)
		field("IMAP USERNAME  optional", setupFieldIMAPUser, true, false)
		field("IMAP PASSWORD", setupFieldPassword, false, true)
		field("SMTP SERVER  host:port", setupFieldSMTPServer, false, false)
		field("SMTP USERNAME  optional", setupFieldSMTPUser, true, false)
		field("SMTP PASSWORD  optional", setupFieldSMTPPassword, false, true)
		lines = append(lines,
			styles.accent.Render(check+" Remember in system keyring")+styles.quiet.Render("  ctrl+r"),
			styles.accent.Render("[✓] Separate IMAP / SMTP logins")+styles.quiet.Render("  ctrl+l"),
		)
	} else {
		addWrapped(styles.strong, "Your inbox. A little quieter.")
		lines = append(lines, "")
		addWrapped(styles.normal, "Connect "+connectWhat+" in one small step.")
		addWrapped(styles.quiet, "Use your email address and "+article(p.Password)+" "+p.Password+".")
		lines = append(lines, "")
		field("EMAIL ADDRESS", setupFieldEmail, true, true)
		field(strings.ToUpper(p.Password), setupFieldPassword, false, true)
		if p.ID == account.CustomProvider {
			field("IMAP SERVER  host:port", setupFieldIMAPServer, false, true)
			field("SMTP SERVER  host:port", setupFieldSMTPServer, false, true)
		}
		lines = append(lines, styles.accent.Render(check+" Remember in system keyring")+styles.quiet.Render("  ctrl+r"))
		if p.ID == account.CustomProvider {
			lines = append(lines, styles.accent.Render("[ ] Separate IMAP / SMTP logins")+styles.quiet.Render("  ctrl+l"))
		}
		lines = append(lines, "")
		for i, step := range p.Steps {
			if i == len(p.Steps)-1 {
				lines = append(lines, styles.quiet.Render(step))
			} else {
				lines = append(lines, styles.normal.Render(fmt.Sprintf("%d. %s", i+1, step)))
			}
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
