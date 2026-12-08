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

	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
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
	m.stopMicrosoft()
	m.setupChoosing = false
	m.microsoftSetup = identity.Provider == account.MicrosoftProvider
	m.microsoftExpectedEmail = ""
	if m.microsoftSetup {
		m.microsoftExpectedEmail = identity.Email
	}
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
	if m.cancelMicrosoft != nil || m.microsoftLogin != nil {
		m.stopMicrosoft()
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
	m.stopMicrosoft()
	m.mode = modeSetup
	m.setupChoosing = true
	m.setupReturnToMail = false
	m.microsoftSetup = false
	m.microsoftExpectedEmail = ""
	m.browserOAuthSetup = false
	m.browserOAuthExpectedEmail = ""
	m.setStatus("", false)
}

// openSetupForm shows provider's sign-in form, keeping what was typed.
func (m *Model) openSetupForm(provider string) {
	m.stopBrowserOAuth()
	m.stopMicrosoft()
	m.mode = modeSetup
	m.setupChoosing = false
	m.setupReturnToMail = false
	m.microsoftSetup = provider == account.MicrosoftProvider
	m.microsoftExpectedEmail = ""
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
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = exec.CommandContext(ctx, urlOpenerCommand(runtime.GOOS), url).Run()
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
