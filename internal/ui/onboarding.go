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
	when     string
	body     string
	unread   bool
	starred  bool
	archived bool
}

type onboardingState struct {
	step           int
	row            int
	welcomeChoice  int
	providerRow    int
	fromMail       bool
	returnToFinish bool
	savedPrefs     account.Preferences
	savedTheme     string
	sandbox        []onboardingMessage
	sandboxCursor  int
	sandboxUndo    []int
	sandboxNote    string
	triedMove      bool
	triedStar      bool
	triedRead      bool
	triedArchive   bool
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
		{id: "demo", title: "Sample inbox", detail: "Poke around fake mail first, no login needed"},
	}
}

func defaultOnboardingSandbox() []onboardingMessage {
	return []onboardingMessage{
		{
			from:    "Alex",
			subject: "Wi-Fi password is still wrong",
			when:    "10:42",
			body:    "Did you change the office Wi-Fi again? Nobody can connect. Press s to star this so it stays at the top of your head.",
			unread:  true,
		},
		{
			from:    "Parking",
			subject: "Your car is fine",
			when:    "09:15",
			body:    "Just testing j and k. Nothing actually happened to your car. Try pressing u to toggle read and unread.",
			unread:  true,
		},
		{
			from:    "Sam",
			subject: "Found your jacket",
			when:    "Yesterday",
			body:    "You left it on the back of the chair at dinner last night. I'll bring it by tomorrow afternoon.",
			unread:  false,
		},
		{
			from:    "Weekly Digest",
			subject: "47 updates you don't need",
			when:    "Mon",
			body:    "Top 47 trending threads you never signed up for. Press e to archive this out of sight. Hit z if you change your mind.",
			unread:  false,
		},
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
	return m.onboarding.triedMove && m.onboarding.triedStar && m.onboarding.triedRead && m.onboarding.triedArchive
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
	m.setStatus("Settings saved · "+themeStyles().theme.Name, false)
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
	m.onboarding.returnToFinish = true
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
			{title: "Set things up", detail: "Change your colors, composer keys, and undo timer.", key: "Enter"},
			{title: "Back to inbox", detail: "Leave everything alone and head back.", key: "Esc"},
		}
	}
	return []confirmOption{
		{title: "Set things up", detail: "Pick your colors, keys, and mail server.", key: "Enter"},
		{title: "Look around first", detail: "Open a sample inbox with fake mail, no account needed.", key: "d"},
		{title: "Skip to sign-in", detail: "Leave the defaults as they are and connect an account.", key: "Esc"},
	}
}

func (m Model) onboardingFinishMailChoices() []confirmOption {
	return []confirmOption{
		{title: "Save and go back", detail: "Apply these settings and return to your inbox.", key: "Enter"},
		{title: "Add another account", detail: "Save these settings and connect another mailbox.", key: "a"},
		{title: "Cancel", detail: "Revert to your old theme and settings.", key: "Esc"},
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
	case "backspace", "b":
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
				m.onboarding.sandboxNote = ""
			}
		}
	case "up", "k":
		if len(visible) > 1 {
			next := max(0, m.onboarding.sandboxCursor-1)
			if next != m.onboarding.sandboxCursor {
				m.onboarding.sandboxCursor = next
				m.onboarding.triedMove = true
				m.onboarding.sandboxNote = ""
			}
		}
	case "s", "S":
		if len(visible) > 0 {
			idx := visible[m.onboarding.sandboxCursor]
			m.onboarding.sandbox[idx].starred = !m.onboarding.sandbox[idx].starred
			m.onboarding.triedStar = true
			if m.onboarding.sandbox[idx].starred {
				m.onboarding.sandboxNote = "Starred " + m.onboarding.sandbox[idx].from
			} else {
				m.onboarding.sandboxNote = "Removed star from " + m.onboarding.sandbox[idx].from
			}
		}
	case "u", "U":
		if len(visible) > 0 {
			idx := visible[m.onboarding.sandboxCursor]
			m.onboarding.sandbox[idx].unread = !m.onboarding.sandbox[idx].unread
			m.onboarding.triedRead = true
			if m.onboarding.sandbox[idx].unread {
				m.onboarding.sandboxNote = "Marked unread"
			} else {
				m.onboarding.sandboxNote = "Marked read"
			}
		}
	case "e", "E":
		if len(visible) > 0 {
			idx := visible[m.onboarding.sandboxCursor]
			m.onboarding.sandbox[idx].archived = true
			m.onboarding.sandboxUndo = append(m.onboarding.sandboxUndo, idx)
			m.onboarding.triedArchive = true
			m.onboarding.sandboxNote = "Archived " + m.onboarding.sandbox[idx].from + " · press z to undo"
			m.onboardingClampSandboxCursor()
		}
	case "z", "Z":
		if n := len(m.onboarding.sandboxUndo); n > 0 {
			idx := m.onboarding.sandboxUndo[n-1]
			m.onboarding.sandboxUndo = m.onboarding.sandboxUndo[:n-1]
			if idx >= 0 && idx < len(m.onboarding.sandbox) {
				m.onboarding.sandbox[idx].archived = false
				m.onboarding.sandboxNote = "Restored " + m.onboarding.sandbox[idx].from
				for vi, orig := range m.onboardingVisibleSandbox() {
					if orig == idx {
						m.onboarding.sandboxCursor = vi
						break
					}
				}
			}
		}
	case "r", "R":
		m.onboarding.sandbox = defaultOnboardingSandbox()
		m.onboarding.sandboxCursor = 0
		m.onboarding.sandboxUndo = nil
		m.onboarding.sandboxNote = "Reset sample messages"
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
		case onboardingTryKeys:
			if delta > 0 {
				return m.onboardingSandboxKey("j")
			}
			return m.onboardingSandboxKey("k")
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
	case "onboardSandboxRead":
		return m.onboardingSandboxKey("u")
	case "onboardSandboxArchive":
		return m.onboardingSandboxKey("e")
	case "onboardSandboxUndo":
		return m.onboardingSandboxKey("z")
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
	density := "Roomy"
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
