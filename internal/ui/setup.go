package ui

import (
	"context"
	"fmt"
	"net/mail"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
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

const (
	customSetupLabelWidth = 13
	// setupPortWidth is a port field's width: five digits and the cursor,
	// with a cell of surface on each side.
	setupPortWidth = 8
)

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

// setupKey handles the provider list, browser sign-in and password forms.
func (m *Model) setupKey(k tea.KeyPressMsg) tea.Cmd {
	key := k.String()
	if key == "esc" || key == "ctrl+c" {
		return m.leaveSetup(key)
	}
	if m.setupChoosing {
		return m.providerChooserKey(key)
	}
	if key == "alt+p" && m.browserOAuthSetup {
		return m.switchBrowserOAuthSetup(false)
	}
	if key == "alt+b" && !m.busy && !m.microsoftSetup && supportsBrowserOAuth(m.setupProvider) {
		return m.switchBrowserOAuthSetup(true)
	}
	if m.busy {
		if key == "ctrl+o" {
			return m.openSetupLink()
		}
		return nil
	}
	if key == "ctrl+p" {
		m.openMenu(menuProviders)
		return nil
	}
	if m.browserOAuthSetup {
		switch key {
		case "enter":
			return m.startBrowserOAuth()
		case "ctrl+r":
			m.remember = !m.remember
		}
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
		return m.openSetupLink()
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
		m.inputs[setupFieldPassword].Placeholder = ""
	}
	if !slices.Contains(m.setupFieldOrder(), m.field) {
		m.focusSetupField(setupFieldEmail)
	}
	m.resizeSetup()
}

// resizeSetup fits the form's inputs to their fields, so a long value
// scrolls inside its field. A field keeps one cell of surface on each side,
// and an input draws one cell past its width for the cursor.
func (m *Model) resizeSetup() {
	field := m.setupCardWidth()
	if m.setupProvider == account.CustomProvider {
		field -= customSetupLabelWidth
	}
	for i := range m.inputs {
		m.inputs[i].SetWidth(max(1, field-3))
	}
	m.inputs[setupFieldIMAPPort].SetWidth(setupPortWidth - 3)
	m.inputs[setupFieldSMTPPort].SetWidth(setupPortWidth - 3)
}

// prepareSignInAgain restores a saved account's sign-in method and identity.
func (m *Model) prepareSignInAgain(identity account.Identity) {
	m.stopBrowserOAuth()
	m.setupChoosing = false
	m.microsoftSetup = identity.Provider == account.MicrosoftProvider
	m.browserOAuthSetup = identity.Auth == account.GoogleAuth || identity.Auth == account.FastmailAuth
	m.browserOAuthExpectedEmail = ""
	if m.browserOAuthSetup {
		m.browserOAuthExpectedEmail = identity.Email
	}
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

// leaveSetup cancels browser sign-in first, then returns to the previous
// account, onboarding step or provider list. Ctrl+C quits.
func (m *Model) leaveSetup(key string) tea.Cmd {
	if m.cancelBrowserOAuth != nil || m.browserOAuthLogin != nil {
		m.stopBrowserOAuth()
		m.busy = false
		m.setStatus("Sign-in cancelled", false)
		if key == "esc" {
			return nil
		}
	}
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
	if key == "esc" && m.setupReturnToMail {
		if !m.busy {
			m.setupReturnToMail = false
			m.authPromptDismissed = true
			m.mode = modeMail
			if m.authExpiredReason != "" {
				m.setStatus("Cached mail · "+m.authExpiredReason+" · R retry · i sign in", true)
			} else {
				m.setStatus("", false)
			}
		}
		return nil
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
	if key == "esc" && !m.setupChoosing {
		// A password sign-in in flight cannot be called back: its answer
		// decides where the form goes.
		if !m.busy {
			m.showProviderChooser()
		}
		return nil
	}
	return m.quit()
}

// showProviderChooser shows the provider list a sign-in starts from: the
// first screen whenever there is no account to show.
func (m *Model) showProviderChooser() {
	m.stopBrowserOAuth()
	m.mode = modeSetup
	m.setupChoosing = true
	m.setupReturnToMail = false
	m.microsoftSetup = false
	m.browserOAuthSetup = false
	m.browserOAuthExpectedEmail = ""
	m.setStatus("", false)
}

// openSetupForm shows provider's sign-in form, keeping what was typed.
func (m *Model) openSetupForm(provider string) {
	m.stopBrowserOAuth()
	m.mode = modeSetup
	m.setupChoosing = false
	m.setupReturnToMail = false
	m.microsoftSetup = provider == account.MicrosoftProvider
	m.browserOAuthSetup = supportsBrowserOAuth(provider)
	m.browserOAuthExpectedEmail = ""
	if !m.microsoftSetup {
		m.prepareSetup(provider)
	}
}

func (m *Model) providerChooserKey(key string) tea.Cmd {
	providers := onboardingProviders()
	count := len(providers)
	switch key {
	case "up", "k", "shift+tab":
		m.setupChoice = (m.setupChoice - 1 + count) % count
	case "down", "j", "tab":
		m.setupChoice = (m.setupChoice + 1) % count
	case "d", "D":
		return m.chooseSetupProvider(slices.IndexFunc(providers, func(p onboardingProviderChoice) bool { return p.id == "demo" }))
	case "enter", "space", " ", "right":
		return m.chooseSetupProvider(m.setupChoice)
	}
	return nil
}

// chooseSetupProvider opens the form for row i of the provider list, or the
// sample inbox.
func (m *Model) chooseSetupProvider(i int) tea.Cmd {
	providers := onboardingProviders()
	if i < 0 || i >= len(providers) {
		return nil
	}
	m.setupChoice = i
	if providers[i].id == "demo" {
		m.setupChoosing = false
		return m.finishOnboardingToDemo()
	}
	m.openSetupForm(providers[i].id)
	return textinput.Blink
}

func openExternalURL(url string) tea.Cmd {
	return func() tea.Msg {
		cmd := "xdg-open"
		if runtime.GOOS == "darwin" {
			cmd = "open"
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = exec.CommandContext(ctx, cmd, url).Run()
		return nil
	}
}

// openSetupLink opens the page the form links to: where the provider makes
// its passwords, or Microsoft's sign-in page once it has given a code.
func (m Model) openSetupLink() tea.Cmd {
	if m.browserOAuthSetup {
		if m.browserOAuthLogin == nil {
			return nil
		}
		return openBrowserSignIn(browserLoginURL(m.browserOAuthLogin))
	}
	if m.microsoftSetup {
		if m.microsoftLogin == nil {
			return nil
		}
		return openMicrosoftSignIn
	}
	url := m.setupMailProvider().PasswordURL
	if url == "" {
		return nil
	}
	return openExternalURL(url)
}

// setupMouse handles a press on the provider list or a sign-in form.
func (m *Model) setupMouse(v mouseMsg, t target) tea.Cmd {
	switch {
	case m.setupChoosing && v.Button == tea.MouseWheelDown:
		return m.providerChooserKey("down")
	case m.setupChoosing && v.Button == tea.MouseWheelUp:
		return m.providerChooserKey("up")
	case v.Button != tea.MouseLeft:
		return nil
	}
	switch t.kind {
	case "setupBack":
		return m.leaveSetup("esc")
	case "setupLink":
		return m.openSetupLink()
	case "setupAuth":
		if m.browserOAuthSetup || (!m.busy && supportsBrowserOAuth(m.setupProvider)) {
			return m.switchBrowserOAuthSetup(!m.browserOAuthSetup)
		}
		return nil
	case "setupProvider":
		return m.chooseSetupProvider(t.index)
	}
	if m.busy {
		return nil
	}
	switch t.kind {
	case "setupAction":
		switch {
		case m.setupChoosing:
			return m.chooseSetupProvider(m.setupChoice)
		case m.microsoftSetup:
			return m.startMicrosoft()
		case m.browserOAuthSetup:
			return m.startBrowserOAuth()
		}
		return m.connectMail()
	case "setupSwitch":
		m.openMenu(menuProviders)
	case "setupField":
		return m.clickSetupField(t.index)
	case "setupRemember":
		m.remember = !m.remember
	}
	return nil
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

// setupScreen is the provider list or a sign-in form, and the terminal
// cursor of the form's focused field.
func (m Model) setupScreen() (string, zones) {
	switch {
	case m.setupChoosing:
		return m.providerChooserScreen()
	case m.microsoftSetup:
		return m.microsoftSetupScreen()
	case m.browserOAuthSetup:
		return m.browserOAuthSetupScreen()
	case m.setupProvider == account.CustomProvider:
		return m.customSetupScreen()
	}
	return m.passwordSetupScreen()
}

// setupCard is what one setup screen shows. Every setup screen sits in the
// card onboarding uses, so moving from one to the next changes only what is
// inside: a header naming the screen, the body, and under a rule, as in a
// popup, the status and a footer with the way back on the left, key hints in
// the middle and the screen's action on the right.
type setupCard struct {
	title               string
	width               int  // optional content width cap for short sign-in prompts
	switcher            bool // the title opens the provider list, as Ctrl+P does
	short               bool // no blank rows around the body, no padding inside the border
	body                []string
	zones               zones // the body's, from its first row
	back, hints, action string
}

// setupCardWidth is the width inside a setup card, the same as onboarding's.
func (m Model) setupCardWidth() int { return min(76, max(50, m.width-8)) }

// setupFrame draws c in the middle of the screen, with its zones placed
// where they are drawn.
func (m Model) setupFrame(c setupCard) (string, zones) {
	p := themeStyles()
	w := m.setupCardWidth()
	if c.width > 0 {
		w = min(w, c.width)
	}
	rule := lipgloss.NewStyle().Foreground(p.line).Render(strings.Repeat("─", w))
	var cz zones
	header := wordmark() + p.quiet.Render("  /  ")
	if c.switcher {
		title := p.normal.Render(c.title) + p.accent.Render(" ▾")
		cz.add("setupSwitch", lipgloss.Width(header), 0, lipgloss.Width(title), 1, zButton)
		header += title
		key := p.quiet.Render("^P switch")
		header += strings.Repeat(" ", max(2, w-lipgloss.Width(header)-lipgloss.Width(key))) + key
	} else {
		header += p.quiet.Render(c.title)
	}
	rows := []string{header, rule}
	if !c.short {
		rows = append(rows, "")
	}
	cz.place(0, len(rows), c.zones)
	rows = append(rows, c.body...)
	if !c.short {
		rows = append(rows, "")
	}
	rows = append(rows, rule)
	rows = append(rows, m.setupStatus(w)...)
	left, right := "", ""
	if c.back != "" {
		left = p.quiet.Render(c.back)
		cz.add("setupBack", 0, len(rows), lipgloss.Width(left), 1, zButton)
	}
	if c.action != "" {
		right = p.accent.Bold(true).Render(c.action)
		cz.add("setupAction", w-lipgloss.Width(right), len(rows), lipgloss.Width(right), 1, zButton)
	}
	rows = append(rows, spreadRow(w, left, p.quiet.Render(c.hints), right))
	padV := 1
	if c.short {
		padV = 0
	}
	card := lipgloss.NewStyle().Width(w+6).Padding(padV, 2).Border(lipgloss.RoundedBorder()).BorderForeground(p.line).Render(strings.Join(rows, "\n"))
	var all zones
	// The content starts inside the border and the padding.
	all.place(max(0, (m.width-lipgloss.Width(card))/2)+3, max(0, (m.height-lipgloss.Height(card))/2)+1+padV, cz)
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, card), all
}

// providerChooserScreen is the provider list a sign-in starts from.
func (m Model) providerChooserScreen() (string, zones) {
	short := m.height < 24
	// The header, two rules, the footer and the border; blank rows and
	// padding too unless short.
	chrome := 6
	if !short {
		chrome += 4
	}
	var body []string
	var zs zones
	m.providerRows("setupProvider", m.setupChoice, max(3, m.height-chrome), m.setupCardWidth(), 0, 0, &body, &zs)
	return m.setupFrame(setupCard{
		title: "connect an account", short: short, body: body, zones: zs,
		back: "Esc quit", hints: "↑/↓ choose · Enter continue", action: "Continue →",
	})
}

// passwordSetupScreen is the form for the providers that take an address
// and a password.
func (m Model) passwordSetupScreen() (string, zones) {
	p := themeStyles()
	pr := m.setupMailProvider()
	w := m.setupCardWidth()
	short := m.height < 24
	var body []string
	var zs zones
	gap := func() {
		if !short {
			body = append(body, "")
		}
	}
	field := func(label string, i int, address bool) {
		style := p.quiet
		if m.field == i {
			style = p.accent
		}
		// A click on the label or the field focuses it.
		zs.add("setupField:"+strconv.Itoa(i), 0, len(body), w, 2, zButton)
		body = append(body, style.Render(label))
		view, cursor := m.setupFieldView(i, w, address)
		zs.cursor(cursor, 0, len(body))
		body = append(body, view)
	}
	field("Email", setupFieldEmail, true)
	gap()
	field(strings.ToUpper(pr.Password[:1])+pr.Password[1:], setupFieldPassword, false)
	if pr.Help != "" {
		style, key := p.quiet, ""
		if pr.PasswordURL != "" {
			style, key = p.link, p.quiet.Render("^O")
		}
		for i, line := range strings.Split(m.wrap(pr.Help, w-4), "\n") {
			text := style.Render(line)
			if key != "" {
				zs.add("setupLink", 0, len(body), lipgloss.Width(text), 1, zButton)
				if i == 0 {
					text += strings.Repeat(" ", max(1, w-lipgloss.Width(text)-lipgloss.Width(key))) + key
				}
			}
			body = append(body, text)
		}
	}
	if supportsBrowserOAuth(pr.ID) {
		body = append(body, browserOAuthAuthRow(w, len(body), &zs, true))
	}
	gap()
	body = append(body, m.rememberRow(w, len(body), &zs))
	hints, action := "Tab next · Enter connect", "Connect →"
	if m.busy {
		hints, action = "", ""
	}
	return m.setupFrame(setupCard{
		title: pr.Name, switcher: !m.busy, short: short, body: body, zones: zs,
		back: m.setupBackLabel(), hints: hints, action: action,
	})
}

// customSetupScreen is the Other IMAP / SMTP form: ruled INCOMING and
// OUTGOING sections of aligned fields, with Poste's ● / ○ selector for TLS or
// STARTTLS.
func (m Model) customSetupScreen() (string, zones) {
	p := themeStyles()
	w := m.setupCardWidth()
	short := m.height < 28
	var body []string
	var zs zones
	gap := func() {
		if !short {
			body = append(body, "")
		}
	}
	section := func(title string) {
		prefix := p.quiet.Render(title + " ")
		body = append(body, prefix+lipgloss.NewStyle().Foreground(p.line).Render(strings.Repeat("─", max(1, w-lipgloss.Width(prefix)))))
	}
	label := func(text string, focused bool) string {
		if focused {
			return p.accent.Render(fmt.Sprintf("› %-11s", text))
		}
		return p.quiet.Render(fmt.Sprintf("  %-11s", text))
	}
	input := func(text string, i int, address bool) {
		width := w - customSetupLabelWidth
		if i == setupFieldIMAPPort || i == setupFieldSMTPPort {
			width = setupPortWidth
		}
		view, cursor := m.setupFieldView(i, width, address)
		zs.add("setupField:"+strconv.Itoa(i), 0, len(body), w, 1, zButton)
		zs.cursor(cursor, customSetupLabelWidth, len(body))
		body = append(body, label(text, m.field == i)+view)
	}
	security := func(i int, value string) {
		focused := m.field == i
		tlsMark, starttlsMark := "○ tls", "○ starttls"
		tlsStyle, starttlsStyle := p.quiet, p.quiet
		chosen := p.normal
		if focused {
			chosen = p.accent.Bold(true)
		}
		if value == mailbox.SecuritySTARTTLS {
			starttlsMark, starttlsStyle = "● starttls", chosen
		} else {
			tlsMark, tlsStyle = "● tls", chosen
		}
		val := " " + tlsStyle.Render(tlsMark) + "   " + starttlsStyle.Render(starttlsMark)
		if focused {
			val += p.quiet.Render("   ←/→")
		}
		zs.add("setupField:"+strconv.Itoa(i), 0, len(body), w, 1, zButton)
		body = append(body, label("Security", focused)+val)
	}
	input("Email", setupFieldEmail, true)
	gap()
	section("INCOMING · IMAP")
	input("Server", setupFieldIMAPServer, false)
	input("Port", setupFieldIMAPPort, false)
	security(setupFieldIMAPSecurity, m.setupIMAPSecurity)
	input("Username", setupFieldIMAPUser, true)
	input("Password", setupFieldPassword, false)
	gap()
	section("OUTGOING · SMTP")
	input("Server", setupFieldSMTPServer, false)
	input("Port", setupFieldSMTPPort, false)
	security(setupFieldSMTPSecurity, m.setupSMTPSecurity)
	input("Username", setupFieldSMTPUser, true)
	input("Password", setupFieldSMTPPassword, false)
	gap()
	body = append(body, m.rememberRow(w, len(body), &zs))
	hints, action := "↑/↓ fields · ←/→ security", "Connect →"
	if m.busy {
		hints, action = "", ""
	}
	return m.setupFrame(setupCard{
		title: "Other IMAP · SMTP", switcher: !m.busy, short: short, body: body, zones: zs,
		back: m.setupBackLabel(), hints: hints, action: action,
	})
}

// setupFieldView draws input i as a field w cells wide: its text on the
// theme's bar surface, or on the selection surface while it has focus. The
// cursor is relative to the field.
func (m Model) setupFieldView(i, w int, address bool) (string, *tea.Cursor) {
	p := themeStyles()
	input := m.inputs[i]
	input.Prompt = ""
	var view string
	var cursor *tea.Cursor
	if isSetupPasswordField(i) {
		view, cursor = input.View(), input.Cursor()
	} else {
		view, cursor = m.inputView(input, address)
	}
	if cursor != nil {
		cursor.X++
	}
	surface := p.barBG
	if m.field == i {
		surface = p.selectedBG
	}
	return fillSurface(" "+ansi.Truncate(view, max(0, w-2), ""), surface, w), cursor
}

// rememberRow is the keyring checkbox, drawn at row y of a body, with its key
// on the right.
func (m Model) rememberRow(w, y int, zs *zones) string {
	p := themeStyles()
	box, style := "[ ]", p.quiet
	if m.remember {
		box, style = "[✓]", p.accent
	}
	left := style.Render(box) + p.normal.Render(" Remember this account")
	key := p.quiet.Render("^R")
	zs.add("setupRemember", 0, y, lipgloss.Width(left), 1, zButton)
	return left + strings.Repeat(" ", max(1, w-lipgloss.Width(left)-lipgloss.Width(key))) + key
}

// setupStatus is what a setup screen is doing or what went wrong, in up to
// three lines; none when there is nothing to say.
func (m Model) setupStatus(w int) []string {
	p := themeStyles()
	text, style, prefix := m.status, p.quiet, ""
	if m.failure {
		style = p.warning
	}
	if indicator := m.dictationIndicator(); indicator != "" {
		text, style = indicator, p.accent
	} else if m.busy {
		prefix = m.spin.View() + " "
	}
	if text == "" && prefix == "" {
		return nil
	}
	width := max(1, w-lipgloss.Width(prefix))
	lines := strings.Split(m.wrap(text, width), "\n")
	if len(lines) > 3 {
		lines = append(lines[:2], clip(strings.Join(lines[2:], " "), width))
	}
	for i, line := range lines {
		lines[i] = style.Render(line)
	}
	lines[0] = prefix + lines[0]
	return lines
}

// setupBackLabel names what Esc does on a form: nothing while a password
// sign-in it cannot call back is under way.
func (m Model) setupBackLabel() string {
	switch {
	case m.cancelMicrosoft != nil || m.cancelBrowserOAuth != nil:
		return "Esc cancel"
	case m.busy && m.returnAccount == "" && !m.onboarding.returnToFinish:
		return ""
	case m.setupReturnToMail:
		return "Esc cached mail"
	}
	return "Esc back"
}
