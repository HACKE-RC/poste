package ui

import (
	"fmt"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
)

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
