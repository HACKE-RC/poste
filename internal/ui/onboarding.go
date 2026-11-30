package ui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/account"
)

const onboardingSteps = 5

const (
	onboardingWelcome = iota
	onboardingLook
	onboardingHands
	onboardingTryKeys
	onboardingFinish
)

var onboardingSendDelays = []int{0, 5, 10, 30}

type onboardingMessage struct {
	from     string
	subject  string
	unread   bool
	starred  bool
	archived bool
}

type onboardingState struct {
	step          int
	row           int
	welcomeChoice int
	providerRow   int
	fromMail      bool
	savedPrefs    account.Preferences
	savedTheme    string
	sandbox       []onboardingMessage
	sandboxCursor int
	triedMove     bool
	triedStar     bool
	triedArchive  bool
}

type onboardingProviderChoice struct {
	id     string
	title  string
	detail string
}

func onboardingProviders() []onboardingProviderChoice {
	return []onboardingProviderChoice{
		{id: account.GmailProvider, title: "Gmail", detail: "Google Mail with an app password"},
		{id: account.MicrosoftProvider, title: "Microsoft Outlook", detail: "Outlook, Hotmail or Microsoft 365"},
		{id: account.ICloudProvider, title: "iCloud Mail", detail: "Apple Mail with an app-specific password"},
		{id: account.FastmailProvider, title: "Fastmail", detail: "Fastmail with an IMAP/SMTP app password"},
		{id: account.YahooProvider, title: "Yahoo Mail", detail: "Yahoo Mail with a generated app password"},
		{id: account.ProtonProvider, title: "Proton Mail Bridge", detail: "Local IMAP & SMTP via Proton Bridge"},
		{id: account.CustomProvider, title: "Custom IMAP / SMTP", detail: "Any provider or self-hosted mail server"},
		{id: "demo", title: "Sample inbox (demo)", detail: "Try a playful demo mailbox before signing in"},
	}
}

func defaultOnboardingSandbox() []onboardingMessage {
	return []onboardingMessage{
		{from: "Poste Desk", subject: "Welcome aboard — press s to star me", unread: true},
		{from: "Coffee Club", subject: "Press j / k (or ↑ / ↓) to move here", unread: true},
		{from: "Old Newsletter", subject: "Press e to archive me out of sight", unread: false},
	}
}

func (m *Model) startOnboarding(fromMail bool) {
	m.mode = modeOnboarding
	m.menu = overlay{}
	m.themePicker = false
	m.folderPicker = false
	m.confirm = confirmNone
	m.confirmChoice = 0
	m.onboarding = onboardingState{
		step:       onboardingWelcome,
		fromMail:   fromMail,
		savedPrefs: m.prefs,
		savedTheme: themeStyles().theme.ID,
		sandbox:    defaultOnboardingSandbox(),
	}
}

// OpenOnboarding launches the guided setup from an active mailbox (e.g. from
// Command Palette, Settings, or --onboarding).
func (m *Model) OpenOnboarding() {
	m.startOnboarding(m.email != "" || m.demo)
}

func (m Model) onboardingThemeIndex() int {
	id := themeStyles().theme.ID
	for i, t := range themes {
		if t.ID == id {
			return i
		}
	}
	return 0
}

func (m *Model) onboardingSetTheme(index int) {
	if len(themes) == 0 {
		return
	}
	index = (index%len(themes) + len(themes)) % len(themes)
	m.prefs.Theme = themes[index].ID
	_ = SetTheme(themes[index].ID)
	m.refreshTheme()
}

func (m *Model) onboardingStepTo(step int) {
	step = max(0, min(onboardingSteps-1, step))
	m.onboarding.step = step
	m.onboarding.row = 0
	if step == onboardingTryKeys && len(m.onboarding.sandbox) == 0 {
		m.onboarding.sandbox = defaultOnboardingSandbox()
		m.onboarding.sandboxCursor = 0
	}
}

func (m Model) onboardingVisibleSandbox() []int {
	var indices []int
	for i, msg := range m.onboarding.sandbox {
		if !msg.archived {
			indices = append(indices, i)
		}
	}
	return indices
}

func (m *Model) onboardingClampSandboxCursor() {
	visible := m.onboardingVisibleSandbox()
	if len(visible) == 0 {
		m.onboarding.sandboxCursor = 0
		return
	}
	m.onboarding.sandboxCursor = max(0, min(m.onboarding.sandboxCursor, len(visible)-1))
}

func (m Model) onboardingSandboxDone() bool {
	return m.onboarding.triedMove && m.onboarding.triedStar && m.onboarding.triedArchive
}

func (m *Model) onboardingPersistPrefs() {
	m.prefs.OnboardingDone = true
	if !m.demo {
		_ = account.SavePreferences(m.prefs)
	}
}

// skipOnboarding exits onboarding immediately from any step. For a brand-new
// user it marks onboarding complete and drops straight into sign-in; when
// re-run from an open mailbox it restores prior preferences and returns.
func (m *Model) skipOnboarding() tea.Cmd {
	if m.onboarding.fromMail {
		m.prefs = m.onboarding.savedPrefs
		_ = SetTheme(m.onboarding.savedTheme)
		m.refreshTheme()
		m.mode = modeMail
		m.setStatus("Onboarding skipped", false)
		return nil
	}
	m.onboardingPersistPrefs()
	m.mode = modeSetup
	m.focusSetupField(setupFieldEmail)
	return nil
}

func (m *Model) finishOnboardingToMail() tea.Cmd {
	m.onboardingPersistPrefs()
	m.mode = modeMail
	m.updateBody()
	m.setStatus("Desk updated · "+themeStyles().theme.Name+" · T changes theme anytime", false)
	if m.html.original {
		return m.renderHTML()
	}
	return nil
}

func (m *Model) finishOnboardingToDemo() tea.Cmd {
	m.onboardingPersistPrefs()
	m.demo = true
	m.startDemo("")
	return m.Init()
}

func (m *Model) finishOnboardingToProvider(id string) tea.Cmd {
	if id == "demo" {
		return m.finishOnboardingToDemo()
	}
	m.onboardingPersistPrefs()
	m.mode = modeSetup
	m.microsoftSetup = id == account.MicrosoftProvider
	if !m.microsoftSetup {
		m.prepareSetup(id)
	}
	return nil
}

func (m Model) onboardingWelcomeChoices() []confirmOption {
	if m.onboarding.fromMail {
		return []confirmOption{
			{title: "Start quick setup", detail: "Tune your colors, editor keys, and send safety net (~30s)", key: "Enter"},
			{title: "Skip & return to inbox", detail: "Keep everything as it is and go back to your mail", key: "Esc"},
		}
	}
	return []confirmOption{
		{title: "Start quick setup", detail: "Pick your colors, keys, and mail provider (~30s)", key: "Enter"},
		{title: "Try the sample inbox", detail: "Explore a playful demo inbox before connecting an account", key: "d"},
		{title: "Skip straight to sign-in", detail: "Keep the calm defaults and sign in right away", key: "Esc"},
	}
}

func (m Model) onboardingFinishMailChoices() []confirmOption {
	return []confirmOption{
		{title: "Save & return to inbox", detail: "Apply your choices and head back to your mail", key: "Enter"},
		{title: "Add another account", detail: "Save your choices and connect another mailbox", key: "a"},
		{title: "Discard changes & go back", detail: "Restore your previous look and settings", key: "Esc"},
	}
}

func (m *Model) onboardingKey(v tea.KeyPressMsg) tea.Cmd {
	key := v.String()
	switch key {
	case "ctrl+c":
		if m.onboarding.fromMail {
			return m.skipOnboarding()
		}
		return m.quit()
	case "esc":
		return m.skipOnboarding()
	case "backspace":
		if m.onboarding.step > 0 {
			m.onboardingStepTo(m.onboarding.step - 1)
		}
		return nil
	}

	switch m.onboarding.step {
	case onboardingWelcome:
		return m.onboardingWelcomeKey(key)
	case onboardingLook:
		return m.onboardingLookKey(key)
	case onboardingHands:
		return m.onboardingHandsKey(key)
	case onboardingTryKeys:
		return m.onboardingSandboxKey(key)
	case onboardingFinish:
		return m.onboardingFinishKey(key)
	}
	return nil
}

func (m *Model) onboardingWelcomeKey(key string) tea.Cmd {
	choices := m.onboardingWelcomeChoices()
	count := len(choices)
	switch key {
	case "up", "k", "shift+tab":
		m.onboarding.welcomeChoice = (m.onboarding.welcomeChoice - 1 + count) % count
	case "down", "j", "tab":
		m.onboarding.welcomeChoice = (m.onboarding.welcomeChoice + 1) % count
	case "d", "D":
		if !m.onboarding.fromMail {
			return m.finishOnboardingToDemo()
		}
	case "enter", " ", "right":
		return m.runOnboardingWelcomeChoice(m.onboarding.welcomeChoice)
	}
	return nil
}

func (m *Model) runOnboardingWelcomeChoice(choice int) tea.Cmd {
	if m.onboarding.fromMail {
		if choice == 0 {
			m.onboardingStepTo(onboardingLook)
			return nil
		}
		return m.skipOnboarding()
	}
	switch choice {
	case 0:
		m.onboardingStepTo(onboardingLook)
	case 1:
		return m.finishOnboardingToDemo()
	case 2:
		return m.skipOnboarding()
	}
	return nil
}

func (m *Model) onboardingLookKey(key string) tea.Cmd {
	const rows = 3
	switch key {
	case "up", "k", "shift+tab":
		m.onboarding.row = (m.onboarding.row - 1 + rows) % rows
	case "down", "j", "tab":
		m.onboarding.row = (m.onboarding.row + 1) % rows
	case "left", "h":
		m.onboardingAdjustLook(-1)
	case "right", "l", " ":
		m.onboardingAdjustLook(1)
	case "enter":
		m.onboardingStepTo(onboardingHands)
	}
	return nil
}

func (m *Model) onboardingAdjustLook(delta int) {
	switch m.onboarding.row {
	case 0:
		m.onboardingSetTheme(m.onboardingThemeIndex() + delta)
	case 1:
		m.prefs.Compact = !m.prefs.Compact
	case 2:
		m.prefs.ShowUnreadCounts = !m.prefs.ShowUnreadCounts
	}
}

func (m *Model) onboardingHandsKey(key string) tea.Cmd {
	const rows = 3
	switch key {
	case "up", "k", "shift+tab":
		m.onboarding.row = (m.onboarding.row - 1 + rows) % rows
	case "down", "j", "tab":
		m.onboarding.row = (m.onboarding.row + 1) % rows
	case "left", "h":
		m.onboardingAdjustHands(-1)
	case "right", "l", " ":
		m.onboardingAdjustHands(1)
	case "enter":
		m.onboardingStepTo(onboardingTryKeys)
	}
	return nil
}

func (m *Model) onboardingAdjustHands(delta int) {
	switch m.onboarding.row {
	case 0:
		m.prefs.VimBindings = !m.prefs.VimBindings
	case 1:
		idx := slices.Index(onboardingSendDelays, m.prefs.SendDelay)
		if idx < 0 {
			idx = 2 // default 10s
		}
		idx = (idx + delta + len(onboardingSendDelays)) % len(onboardingSendDelays)
		m.prefs.SendDelay = onboardingSendDelays[idx]
	case 2:
		m.prefs.SpellCheck = !m.prefs.SpellCheck
	}
}

func (m *Model) onboardingSandboxKey(key string) tea.Cmd {
	visible := m.onboardingVisibleSandbox()
	switch key {
	case "down", "j":
		if len(visible) > 1 {
			next := min(len(visible)-1, m.onboarding.sandboxCursor+1)
			if next != m.onboarding.sandboxCursor {
				m.onboarding.sandboxCursor = next
				m.onboarding.triedMove = true
			}
		}
	case "up", "k":
		if len(visible) > 1 {
			next := max(0, m.onboarding.sandboxCursor-1)
			if next != m.onboarding.sandboxCursor {
				m.onboarding.sandboxCursor = next
				m.onboarding.triedMove = true
			}
		}
	case "s", "S":
		if len(visible) > 0 {
			idx := visible[m.onboarding.sandboxCursor]
			m.onboarding.sandbox[idx].starred = !m.onboarding.sandbox[idx].starred
			m.onboarding.triedStar = true
		}
	case "e", "E":
		if len(visible) > 0 {
			idx := visible[m.onboarding.sandboxCursor]
			m.onboarding.sandbox[idx].archived = true
			m.onboarding.triedArchive = true
			m.onboardingClampSandboxCursor()
		}
	case "r", "R":
		m.onboarding.sandbox = defaultOnboardingSandbox()
		m.onboarding.sandboxCursor = 0
	case "left":
		m.onboardingStepTo(onboardingHands)
	case "enter", "right", "tab":
		m.onboardingStepTo(onboardingFinish)
	}
	return nil
}

func (m *Model) onboardingFinishKey(key string) tea.Cmd {
	if m.onboarding.fromMail {
		choices := m.onboardingFinishMailChoices()
		count := len(choices)
		switch key {
		case "up", "k", "shift+tab":
			m.onboarding.row = (m.onboarding.row - 1 + count) % count
		case "down", "j", "tab":
			m.onboarding.row = (m.onboarding.row + 1) % count
		case "a", "A":
			m.onboardingPersistPrefs()
			m.mode = modeMail
			return m.addAccount()
		case "left":
			m.onboardingStepTo(onboardingTryKeys)
		case "enter", " ":
			return m.runOnboardingFinishMailChoice(m.onboarding.row)
		}
		return nil
	}

	providers := onboardingProviders()
	count := len(providers)
	switch key {
	case "up", "k", "shift+tab":
		m.onboarding.providerRow = (m.onboarding.providerRow - 1 + count) % count
	case "down", "j", "tab":
		m.onboarding.providerRow = (m.onboarding.providerRow + 1) % count
	case "d", "D":
		return m.finishOnboardingToDemo()
	case "left":
		m.onboardingStepTo(onboardingTryKeys)
	case "enter", " ":
		return m.finishOnboardingToProvider(providers[m.onboarding.providerRow].id)
	}
	return nil
}

func (m *Model) runOnboardingFinishMailChoice(choice int) tea.Cmd {
	switch choice {
	case 0:
		return m.finishOnboardingToMail()
	case 1:
		m.onboardingPersistPrefs()
		m.mode = modeMail
		return m.addAccount()
	case 2:
		return m.skipOnboarding()
	}
	return nil
}

func (m *Model) onboardingMouse(v mouseMsg, t target) tea.Cmd {
	if v.Button == tea.MouseWheelDown || v.Button == tea.MouseWheelUp {
		delta := 1
		if v.Button == tea.MouseWheelUp {
			delta = -1
		}
		switch m.onboarding.step {
		case onboardingLook:
			if m.onboarding.row == 0 {
				m.onboardingSetTheme(m.onboardingThemeIndex() + delta)
			}
		case onboardingFinish:
			if !m.onboarding.fromMail {
				n := len(onboardingProviders())
				m.onboarding.providerRow = (m.onboarding.providerRow + delta + n) % n
			}
		}
		return nil
	}
	if v.Button != tea.MouseLeft {
		return nil
	}
	switch t.kind {
	case "onboardSkip":
		return m.skipOnboarding()
	case "onboardBack":
		if m.onboarding.step > 0 {
			m.onboardingStepTo(m.onboarding.step - 1)
		}
	case "onboardNext":
		if m.onboarding.step < onboardingSteps-1 {
			m.onboardingStepTo(m.onboarding.step + 1)
		} else if m.onboarding.fromMail {
			return m.runOnboardingFinishMailChoice(m.onboarding.row)
		} else {
			providers := onboardingProviders()
			return m.finishOnboardingToProvider(providers[m.onboarding.providerRow].id)
		}
	case "onboardStep":
		if t.index >= 0 && t.index < onboardingSteps {
			m.onboardingStepTo(t.index)
		}
	case "onboardWelcome":
		if t.index >= 0 && t.index < len(m.onboardingWelcomeChoices()) {
			m.onboarding.welcomeChoice = t.index
			return m.runOnboardingWelcomeChoice(t.index)
		}
	case "onboardLook":
		if t.index >= 0 && t.index < 3 {
			m.onboarding.row = t.index
			m.onboardingAdjustLook(1)
		}
	case "onboardThemePrev":
		m.onboarding.row = 0
		m.onboardingSetTheme(m.onboardingThemeIndex() - 1)
	case "onboardThemeNext":
		m.onboarding.row = 0
		m.onboardingSetTheme(m.onboardingThemeIndex() + 1)
	case "onboardHands":
		if t.index >= 0 && t.index < 3 {
			m.onboarding.row = t.index
			m.onboardingAdjustHands(1)
		}
	case "onboardDelay":
		if t.index >= 0 && t.index < len(onboardingSendDelays) {
			m.onboarding.row = 1
			m.prefs.SendDelay = onboardingSendDelays[t.index]
		}
	case "onboardSandbox":
		visible := m.onboardingVisibleSandbox()
		if t.index >= 0 && t.index < len(visible) {
			if t.index != m.onboarding.sandboxCursor {
				m.onboarding.sandboxCursor = t.index
				m.onboarding.triedMove = true
			} else {
				idx := visible[t.index]
				m.onboarding.sandbox[idx].starred = !m.onboarding.sandbox[idx].starred
				m.onboarding.triedStar = true
			}
		}
	case "onboardSandboxStar":
		return m.onboardingSandboxKey("s")
	case "onboardSandboxArchive":
		return m.onboardingSandboxKey("e")
	case "onboardSandboxReset":
		return m.onboardingSandboxKey("r")
	case "onboardProvider":
		providers := onboardingProviders()
		if t.index >= 0 && t.index < len(providers) {
			m.onboarding.providerRow = t.index
			return m.finishOnboardingToProvider(providers[t.index].id)
		}
	case "onboardFinishMail":
		if t.index >= 0 && t.index < len(m.onboardingFinishMailChoices()) {
			m.onboarding.row = t.index
			return m.runOnboardingFinishMailChoice(t.index)
		}
	}
	return nil
}

func (m Model) onboardingSummaryLine() string {
	density := "Spacious"
	if m.prefs.Compact {
		density = "Compact"
	}
	keys := "Standard"
	if m.prefs.VimBindings {
		keys = "Vim"
	}
	delay := "Instant send"
	if m.prefs.SendDelay > 0 {
		delay = strings.TrimSpace(strings.ReplaceAll(strings.Join([]string{
			strconvItoa(m.prefs.SendDelay), "s undo",
		}, ""), "  ", " "))
	}
	return themeStyles().theme.Name + " · " + density + " · " + keys + " · " + delay
}

func strconvItoa(n int) string {
	switch n {
	case 0:
		return "0"
	case 5:
		return "5"
	case 10:
		return "10"
	case 30:
		return "30"
	default:
		if n < 0 {
			return "0"
		}
		var buf [12]byte
		i := len(buf)
		for n > 0 {
			i--
			buf[i] = byte('0' + n%10)
			n /= 10
		}
		return string(buf[i:])
	}
}
