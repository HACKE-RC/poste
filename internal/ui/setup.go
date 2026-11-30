package ui

import (
	"context"
	"fmt"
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
	setupFieldIMAPPort     = 7
	setupFieldSMTPPort     = 8
	// Virtual selector rows toggled with left/right/space (no textinput).
	setupFieldIMAPSecurity = 9
	setupFieldSMTPSecurity = 10
)

const customSetupLabelWidth = 13

func isSetupPasswordField(field int) bool {
	return field == setupFieldPassword || field == setupFieldSMTPPassword
}

func isSetupSecurityField(field int) bool {
	return field == setupFieldIMAPSecurity || field == setupFieldSMTPSecurity
}

func toggleSecurity(current string) string {
	if current == mailbox.SecuritySTARTTLS {
		return mailbox.SecurityTLS
	}
	return mailbox.SecuritySTARTTLS
}

func defaultSecurityForPort(port int) string {
	if port == 993 || port == 465 {
		return mailbox.SecurityTLS
	}
	return mailbox.SecuritySTARTTLS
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
	if isSetupSecurityField(m.field) {
		switch key {
		case "left", "right", "space", " ":
			if m.field == setupFieldIMAPSecurity {
				m.setupIMAPSecurity = toggleSecurity(m.setupIMAPSecurity)
				m.setupIMAPSecurityManual = true
			} else {
				m.setupSMTPSecurity = toggleSecurity(m.setupSMTPSecurity)
				m.setupSMTPSecurityManual = true
			}
		case "t", "T":
			if m.field == setupFieldIMAPSecurity {
				m.setupIMAPSecurity = mailbox.SecurityTLS
				m.setupIMAPSecurityManual = true
			} else {
				m.setupSMTPSecurity = mailbox.SecurityTLS
				m.setupSMTPSecurityManual = true
			}
		case "s", "S":
			if m.field == setupFieldIMAPSecurity {
				m.setupIMAPSecurity = mailbox.SecuritySTARTTLS
				m.setupIMAPSecurityManual = true
			} else {
				m.setupSMTPSecurity = mailbox.SecuritySTARTTLS
				m.setupSMTPSecurityManual = true
			}
		}
		return nil
	}
	if m.field < 0 || m.field >= len(m.inputs) {
		return nil
	}
	var cmd tea.Cmd
	m.inputs[m.field], cmd = m.inputs[m.field].Update(k)
	if m.field == setupFieldIMAPPort && !m.setupIMAPSecurityManual {
		if port, err := strconv.Atoi(strings.TrimSpace(m.inputs[setupFieldIMAPPort].Value())); err == nil && port >= 1 && port <= 65535 {
			m.setupIMAPSecurity = defaultSecurityForPort(port)
		}
	}
	if m.field == setupFieldSMTPPort && !m.setupSMTPSecurityManual {
		if port, err := strconv.Atoi(strings.TrimSpace(m.inputs[setupFieldSMTPPort].Value())); err == nil && port >= 1 && port <= 65535 {
			m.setupSMTPSecurity = defaultSecurityForPort(port)
		}
	}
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

// setupFieldOrder returns the active field indices in top-to-bottom visual order.
func (m Model) setupFieldOrder() []int {
	if m.setupProvider != account.CustomProvider {
		return []int{setupFieldEmail, setupFieldPassword}
	}
	return []int{
		setupFieldEmail,
		setupFieldIMAPServer,
		setupFieldIMAPPort,
		setupFieldIMAPSecurity,
		setupFieldIMAPUser,
		setupFieldPassword,
		setupFieldSMTPServer,
		setupFieldSMTPPort,
		setupFieldSMTPSecurity,
		setupFieldSMTPUser,
		setupFieldSMTPPassword,
	}
}

// prepareSetup shows the form for provider, keeping what was typed.
func (m *Model) prepareSetup(provider string) {
	m.setupProvider = provider
	p := m.setupMailProvider()
	m.inputs[setupFieldEmail].Placeholder = p.Placeholder
	if provider == account.CustomProvider {
		m.inputs[setupFieldPassword].Placeholder = "an app password if the provider has them"
		if strings.TrimSpace(m.inputs[setupFieldIMAPPort].Value()) == "" {
			m.inputs[setupFieldIMAPPort].SetValue("993")
		}
		if strings.TrimSpace(m.inputs[setupFieldSMTPPort].Value()) == "" {
			m.inputs[setupFieldSMTPPort].SetValue("465")
		}
		if m.setupIMAPSecurity == "" {
			m.setupIMAPSecurity = mailbox.SecurityTLS
		}
		if m.setupSMTPSecurity == "" {
			m.setupSMTPSecurity = mailbox.SecurityTLS
		}
	} else {
		m.inputs[setupFieldPassword].Placeholder = p.Name + " " + p.Password
	}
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
		m.inputs[setupFieldIMAPServer].SetValue(identity.IMAPHost)
		if identity.IMAPPort > 0 {
			m.inputs[setupFieldIMAPPort].SetValue(strconv.Itoa(identity.IMAPPort))
		}
		m.inputs[setupFieldSMTPServer].SetValue(identity.SMTPHost)
		if identity.SMTPPort > 0 {
			m.inputs[setupFieldSMTPPort].SetValue(strconv.Itoa(identity.SMTPPort))
		}
		m.inputs[setupFieldIMAPUser].SetValue(identity.IMAPUser)
		m.inputs[setupFieldSMTPUser].SetValue(identity.SMTPUser)
		if identity.IMAPSecurity != "" {
			m.setupIMAPSecurity = identity.IMAPSecurity
			m.setupIMAPSecurityManual = true
		} else {
			m.setupIMAPSecurity = defaultSecurityForPort(identity.IMAPPort)
			m.setupIMAPSecurityManual = false
		}
		if identity.SMTPSecurity != "" {
			m.setupSMTPSecurity = identity.SMTPSecurity
			m.setupSMTPSecurityManual = true
		} else {
			m.setupSMTPSecurity = defaultSecurityForPort(identity.SMTPPort)
			m.setupSMTPSecurityManual = false
		}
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
	if key == "esc" && m.onboarding.returnToFinish {
		m.busy = false
		m.onboarding.returnToFinish = false
		m.mode = modeOnboarding
		m.onboardingStepTo(onboardingFinish)
		return nil
	}
	return m.quit()
}

func (m *Model) focusSetupField(field int) {
	if m.field >= 0 && m.field < len(m.inputs) {
		m.inputs[m.field].Blur()
	}
	m.field = field
	if m.field >= 0 && m.field < len(m.inputs) {
		m.inputs[m.field].Focus()
	}
}

func (m *Model) clickSetupField(field int) tea.Cmd {
	if !slices.Contains(m.setupFieldOrder(), field) {
		return nil
	}
	m.focusSetupField(field)
	switch field {
	case setupFieldIMAPSecurity:
		m.setupIMAPSecurity = toggleSecurity(m.setupIMAPSecurity)
		m.setupIMAPSecurityManual = true
		return nil
	case setupFieldSMTPSecurity:
		m.setupSMTPSecurity = toggleSecurity(m.setupSMTPSecurity)
		m.setupSMTPSecurityManual = true
		return nil
	}
	return textinput.Blink
}

func parseCustomServer(hostInput, portInput string, defaultPort int) (string, int, error) {
	hostText := strings.TrimSpace(hostInput)
	portText := strings.TrimSpace(portInput)
	if hostText == "" {
		return "", 0, fmt.Errorf("enter a server")
	}
	// If the user typed host:port in the server box, honor it directly.
	host, parsedPort, err := account.ParseServer(hostText, defaultPort)
	if err != nil {
		return "", 0, err
	}
	if portText != "" && !strings.Contains(hostText, ":") {
		port, err := strconv.Atoi(portText)
		if err != nil || port < 1 || port > 65535 {
			return "", 0, fmt.Errorf("%q is not a valid port", portText)
		}
		return host, port, nil
	}
	return host, parsedPort, nil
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
		defaultIMAPPort := 993
		if m.setupIMAPSecurity == mailbox.SecuritySTARTTLS {
			defaultIMAPPort = 143
		}
		if identity.IMAPHost, identity.IMAPPort, err = parseCustomServer(
			m.inputs[setupFieldIMAPServer].Value(), m.inputs[setupFieldIMAPPort].Value(), defaultIMAPPort,
		); err != nil {
			m.setStatus("IMAP server: "+err.Error(), true)
			m.focusSetupField(setupFieldIMAPServer)
			return nil
		}
		defaultSMTPPort := 465
		if m.setupSMTPSecurity == mailbox.SecuritySTARTTLS {
			defaultSMTPPort = 587
		}
		if identity.SMTPHost, identity.SMTPPort, err = parseCustomServer(
			m.inputs[setupFieldSMTPServer].Value(), m.inputs[setupFieldSMTPPort].Value(), defaultSMTPPort,
		); err != nil {
			m.setStatus("SMTP server: "+err.Error(), true)
			m.focusSetupField(setupFieldSMTPServer)
			return nil
		}
		identity.IMAPSecurity = m.setupIMAPSecurity
		identity.SMTPSecurity = m.setupSMTPSecurity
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
	p := m.setupMailProvider()
	if p.ID == account.CustomProvider {
		return m.customSetupScreen()
	}
	styles := themeStyles()
	w := min(66, m.width-8)
	check := "[ ]"
	if m.remember {
		check = "[✓]"
	}
	privacy := "Your password goes directly to " + p.Name + "."
	if p.ID == account.ProtonProvider {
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
	addWrapped(styles.strong, "Your inbox. A little quieter.")
	lines = append(lines, "")
	addWrapped(styles.normal, "Connect "+p.Name+" in one small step.")
	addWrapped(styles.quiet, "Use your email address and "+article(p.Password)+" "+p.Password+".")
	lines = append(lines, "")

	field := func(label string, i int, address bool) {
		var view string
		var cursor *tea.Cursor
		if isSetupPasswordField(i) {
			view, cursor = m.inputs[i].View(), m.inputs[i].Cursor()
		} else {
			view, cursor = m.inputView(m.inputs[i], address)
		}
		lines = append(lines, styles.quiet.Render(label))
		cursors.cursor(cursor, 0, len(lines))
		lines = append(lines, view, "")
	}
	field("EMAIL ADDRESS", setupFieldEmail, true)
	field(strings.ToUpper(p.Password), setupFieldPassword, false)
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

// customSetupScreen renders the Other IMAP / SMTP card in Poste's native UI
// grammar: ruled INCOMING/OUTGOING sections, compact aligned fields with click
// targets, and Poste's ● / ○ segmented TLS/STARTTLS selector.
func (m Model) customSetupScreen() (string, zones) {
	styles := themeStyles()
	ruleStyle := lipgloss.NewStyle().Foreground(styles.line)
	w := min(70, m.width-8)
	innerWidth := max(24, w-4)
	valWidth := max(10, innerWidth-customSetupLabelWidth-1)
	check := "[ ]"
	if m.remember {
		check = "[✓]"
	}
	status := styles.quiet.Render("Your credentials go only to the servers you enter.")
	if m.status != "" {
		style := styles.quiet
		if m.failure {
			style = styles.warning
		}
		status = style.Render(m.wrap(m.status, innerWidth))
	}
	if indicator := m.dictationIndicator(); indicator != "" {
		status = styles.accent.Render(m.wrap(indicator, innerWidth))
	} else if m.busy {
		status = m.spin.View() + " " + status
	}

	var cursors zones
	lines := []string{
		wordmark() + styles.quiet.Render("  /  Other IMAP · SMTP"),
		"",
	}
	section := func(title string) {
		prefix := styles.quiet.Render(title + " ")
		rem := max(1, innerWidth-lipgloss.Width(prefix))
		lines = append(lines, prefix+ruleStyle.Render(strings.Repeat("─", rem)))
	}
	rowLabel := func(label string, focused bool) string {
		if focused {
			return styles.accent.Render(fmt.Sprintf("› %-11s", label))
		}
		return styles.quiet.Render(fmt.Sprintf("  %-11s", label))
	}
	inputRow := func(label string, idx int, address bool) {
		in := m.inputs[idx]
		in.Prompt = ""
		in.SetWidth(valWidth)
		var view string
		var cursor *tea.Cursor
		if isSetupPasswordField(idx) {
			view, cursor = in.View(), in.Cursor()
		} else {
			view, cursor = m.inputView(in, address)
		}
		cursors.add("setupField:"+strconv.Itoa(idx), 0, len(lines), innerWidth, 1, zButton)
		cursors.cursor(cursor, customSetupLabelWidth, len(lines))
		lines = append(lines, rowLabel(label, m.field == idx)+view)
	}
	securityRow := func(label string, idx int, value string) {
		if value == "" {
			value = mailbox.SecurityTLS
		}
		focused := m.field == idx
		tlsMark, starttlsMark := "○ tls", "○ starttls"
		tlsStyle, starttlsStyle := styles.quiet, styles.quiet
		if value == mailbox.SecuritySTARTTLS {
			starttlsMark = "● starttls"
			starttlsStyle = styles.normal
			if focused {
				starttlsStyle = styles.accent.Bold(true)
			}
		} else {
			tlsMark = "● tls"
			tlsStyle = styles.normal
			if focused {
				tlsStyle = styles.accent.Bold(true)
			}
		}
		val := tlsStyle.Render(tlsMark) + "   " + starttlsStyle.Render(starttlsMark)
		if focused {
			val += styles.quiet.Render("   ←/→")
		}
		cursors.add("setupField:"+strconv.Itoa(idx), 0, len(lines), innerWidth, 1, zButton)
		lines = append(lines, rowLabel(label, focused)+val)
	}

	inputRow("Email", setupFieldEmail, true)
	lines = append(lines, "")
	section("INCOMING · IMAP")
	inputRow("Server", setupFieldIMAPServer, false)
	inputRow("Port", setupFieldIMAPPort, false)
	securityRow("Security", setupFieldIMAPSecurity, m.setupIMAPSecurity)
	inputRow("Username", setupFieldIMAPUser, true)
	inputRow("Password", setupFieldPassword, false)
	lines = append(lines, "")
	section("OUTGOING · SMTP")
	inputRow("Server", setupFieldSMTPServer, false)
	inputRow("Port", setupFieldSMTPPort, false)
	securityRow("Security", setupFieldSMTPSecurity, m.setupSMTPSecurity)
	inputRow("Username", setupFieldSMTPUser, true)
	inputRow("Password", setupFieldSMTPPassword, false)
	lines = append(lines,
		"",
		ruleStyle.Render(strings.Repeat("─", innerWidth)),
	)
	rememberLeft := "  " + styles.accent.Render(check+" Remember in system keyring")
	rememberRight := styles.quiet.Render("ctrl+r")
	rememberGap := strings.Repeat(" ", max(2, innerWidth-lipgloss.Width(rememberLeft)-lipgloss.Width(rememberRight)))
	cursors.add("setupRemember", 0, len(lines), innerWidth, 1, zButton)
	lines = append(lines,
		rememberLeft+rememberGap+rememberRight,
		"",
		status,
		"",
		styles.accent.Render("enter connect")+styles.quiet.Render(" · ↑/↓ fields · ←/→ security · esc back"),
		styles.accent.Render("ctrl+p")+styles.quiet.Render("  Outlook, iCloud, Fastmail, Yahoo, Proton or IMAP"),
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
