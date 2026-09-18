package ui

import (
	"fmt"
	"poste/internal/account"
	"poste/internal/terminaltext"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

const mailTopPadding = 1

func clip(s string, w int) string {
	return terminaltext.Truncate(terminaltext.Prepare(s), max(0, w), "…")
}
func wrap(s string, w int) string {
	return terminaltext.Wrap(s, w)
}
func (m Model) readerWidth() int {
	if m.readerFullscreen {
		return m.width - m.attachmentSidebarWidth()
	}
	if !m.mailboxRailVisible() {
		return m.width - m.listWidth()
	}
	return m.width - 22 - m.listWidth()
}
func (m Model) mailboxRailVisible() bool {
	return !m.readerFullscreen && m.width >= 110 && !m.mailboxRailHidden
}
func panel(s string, w, h int) string {
	return lipgloss.NewStyle().Width(w).Height(h).MaxWidth(w).MaxHeight(h).Render(s)
}
func readerDivider(width int) string {
	return lipgloss.NewStyle().Foreground(themeStyles().line).Render(strings.Repeat("─", max(0, width)))
}

// Keep focus local to the pane without adding another header or changing layout.
func (m Model) focusDivider(width int, focused, working bool) string {
	if !focused && !working {
		return readerDivider(width)
	}
	mark := min(3, max(0, width))
	position := 0
	if working {
		phase := m.saveProgressFrame
		if phase > 20 {
			phase = 40 - phase
		}
		position = max(0, width-mark) * phase / 20
	}
	return readerDivider(position) + themeStyles().accent.Render(strings.Repeat("━", mark)) + readerDivider(width-mark-position)
}

func (m Model) listWorking() bool {
	return m.busy || m.syncing || m.savingMail()
}

func (m Model) readerWorking() bool {
	return m.reading || m.thread.reading || m.thread.loading || m.html.loading || m.remoteImages.loading || m.otp.busy || m.attachments.reading
}
func (m Model) View() string {
	return paintFrame(m.selectionView(m.viewContent()), m.width, m.height)
}
func (m Model) viewContent() string {
	if m.menu.kind != "" && m.width >= 60 && m.height >= 18 {
		return m.menuView()
	}
	if m.width < 60 || m.height < 18 {
		return themeStyles().normal.Render("\n  poste\n\n  A little more room, please.\n  Resize to at least 60 × 18.\n\n  Ctrl+C to exit.")
	}
	if m.mode == "connecting" {
		return m.connectingView()
	}
	if m.mode == "setup" {
		return m.setupView()
	}
	if m.mode == "compose" {
		return m.composeView()
	}
	if m.help {
		return m.helpView()
	}
	if m.themePicker {
		return m.themeView()
	}
	if m.folderPicker {
		return m.folderView()
	}
	h := m.contentHeight()
	var content string
	if m.readerFullscreen {
		content = m.reader(m.readerWidth(), h)
		if m.attachmentSidebarWidth() > 0 {
			content = lipgloss.JoinHorizontal(lipgloss.Top, content, m.attachmentSidebar(h))
		}
	} else if m.mailboxRailVisible() {
		content = lipgloss.JoinHorizontal(lipgloss.Top, m.sidebar(22, h), m.messageList(m.listWidth(), h), m.reader(m.readerWidth(), h))
	} else {
		content = lipgloss.JoinHorizontal(lipgloss.Top, m.messageList(m.listWidth(), h), m.reader(m.readerWidth(), h))
	}
	protocol := m.imageProtocol
	if !m.html.original && !m.attachments.open {
		protocol += m.remoteImages.protocol
	}
	return protocol + lipgloss.NewStyle().Background(themeStyles().ink).Foreground(themeStyles().paper).Width(m.width).Height(m.height).MaxHeight(m.height).Render(strings.Repeat("\n", mailTopPadding)+content+"\n"+m.footerView())
}
func (m Model) sidebar(w, h int) string {
	rows := []string{themeStyles().label.Bold(true).Render("  MAILBOXES"), ""}
	icons := map[string]string{"inbox": "▣", "starred": "☆", "sent": "↗", "drafts": "≡", "all": "▤", "trash": "⌫", "spam": "!", "label": "·", "important": "!"}
	// Keep the selected mailbox visible even with a long Gmail label list.
	count := m.sidebarFolderCapacity()
	start := max(0, m.folder-count+1)
	for i := start; i < len(m.folders) && i < start+count; i++ {
		f := m.folders[i]
		text := "  " + icons[f.Role] + "  " + f.Name
		style := lipgloss.NewStyle().Foreground(themeStyles().secondary)
		if i == m.folder {
			style = themeStyles().accent.Bold(true).Background(themeStyles().selectedBG)
			if m.focus == 0 {
				text = "▎ " + icons[f.Role] + "  " + f.Name
			}
		}
		rows = append(rows, style.Width(w-2).Render(clip(text, w-3)))
	}
	for len(rows) < h-6 {
		rows = append(rows, "")
	}
	rows = append(rows, themeStyles().quiet.Render("  c  New message"), themeStyles().quiet.Render("  d  Local draft"), "", themeStyles().quiet.Render("  ,  Settings"), "", m.accountSwitcher(w))
	return lipgloss.NewStyle().BorderRight(true).BorderStyle(lipgloss.NormalBorder()).BorderForeground(themeStyles().line).Render(panel(strings.Join(rows, "\n"), w-1, h))
}
func (m Model) messageList(w, h int) string {
	title := "Inbox"
	if m.folder < len(m.folders) {
		title = m.folders[m.folder].Name
	}
	if m.mailboxRailVisible() {
		title = ""
	}
	if m.query != "" {
		title = "Search: " + m.query
	}
	if m.unreadFilter {
		if title == "" {
			title = "Unread"
		} else {
			title += " · unread"
		}
	}
	if m.focus == 0 && !m.mailboxRailVisible() {
		title = "‹ " + title + " ›"
	}
	var rows []string
	if len(m.batchSelection) > 0 && !m.searching {
		rows = append(rows, themeStyles().accent.Bold(true).Render("  "+clip(fmt.Sprintf("%d selected · Actions ▾", len(m.batchSelection)), w-4)))
	} else if m.searching {
		input := m.search
		input.Width = max(1, w-7)
		rows = append(rows, "   "+input.View())
	} else if title == "" {
		rows = append(rows, themeStyles().quiet.Render("   / Search"))
	} else {
		rows = append(rows, themeStyles().accent.Bold(true).Render("  "+clip(title, w-13))+themeStyles().quiet.Render("  / Search"))
	}
	divider := m.focusDivider(w-5, m.focus == 1, m.listWorking())
	if m.searching && !m.listWorking() {
		divider = themeStyles().accent.Render(strings.Repeat("─", max(0, w-5)))
	}
	rows = append(rows, "  "+divider)
	rows = append(rows, m.searchCompletionRows(w)...)
	rows = append(rows, "")
	capacity := m.listCapacity()
	start := min(m.offset, max(0, len(m.messages)-capacity))
	if len(m.messages) == 0 {
		text := "Nothing here.\n\n  Enjoy a little quiet."
		if m.busy || m.syncing {
			text = "Fetching 20 messages…"
		} else if m.query != "" {
			text = "No matching messages.\n\n  Esc to clear search."
		}
		rows = append(rows, themeStyles().quiet.Render("  "+text))
	}
	for i := start; i < len(m.messages) && i < start+capacity; i++ {
		msg := m.messages[i]
		dot := " "
		if msg.Unread {
			dot = "●"
		}
		star := ""
		if msg.Starred {
			star = " ★"
		}
		date := localListDate(msg.Date, time.Now())
		who := clip(oneLine(msg.From), w-14)
		p := themeStyles()
		bg := p.ink
		if i == m.cursor || m.batchSelection[msg.UID] {
			bg = p.selectedBG
		}
		base := lipgloss.NewStyle().Background(bg)
		senderStyle := base.Foreground(p.secondary)
		if msg.Unread {
			senderStyle = base.Foreground(p.senderColor).Bold(true)
		}
		prefix := " "
		if i == m.cursor {
			prefix = "▎"
		}
		first := base.Foreground(p.sage).Render(prefix) + base.Foreground(p.labelColor).Render(dot) + " " + senderStyle.Render(who) + strings.Repeat(" ", max(1, w-6-ansi.StringWidth(who)-len(date))) + base.Foreground(p.muted).Render(date)
		second := "   " + base.Foreground(p.paper).Render(clip(oneLine(msg.Subject), w-6-len(star)))
		if msg.Starred {
			second += base.Foreground(p.brass).Render(" ★")
		}
		rows = append(rows, fillSurface(clip(first, w-2), bg, w-1), fillSurface(second, bg, w-1))
		if !m.prefs.Compact {
			rows = append(rows, "")
		}
	}
	if m.listEndRow() >= 0 {
		if m.nextBefore != 0 {
			rows = append(rows, themeStyles().accent.Render("   n  Move to next page"))
		} else {
			label := "End of mailbox"
			if m.query != "" || m.unreadFilter {
				label = "End of results"
			}
			rows = append(rows, themeStyles().quiet.Render("   "+label))
		}
	}
	content := strings.Join(rows, "\n")
	if !m.mailboxRailVisible() {
		content = panel(content, w-1, h-1) + "\n" + m.accountSwitcher(w)
	}
	return lipgloss.NewStyle().BorderRight(true).BorderStyle(lipgloss.NormalBorder()).BorderForeground(themeStyles().line).Render(panel(content, w-1, h))
}
func (m Model) reader(w, h int) string {
	if m.attachments.open && m.attachmentSidebarWidth() == 0 {
		return m.attachmentReader(w, h)
	}
	if m.reading || (m.thread.open && m.thread.reading) {
		return panel("   "+m.focusDivider(w-6, m.focus == 2, true)+"\n"+themeStyles().quiet.Render("   Opening message…"), w, h)
	}
	if m.visibleLetter() == nil {
		return panel(themeStyles().quiet.Render("\n   YOUR READING ROOM\n\n   Select a message to settle in."), w, h)
	}
	l := m.visibleLetter()
	star := ""
	if l.Starred {
		star = lipgloss.NewStyle().Foreground(themeStyles().brass).Render("  ★")
	}
	headingText := m.subjectHeading()
	if m.largeSubject() {
		headingText = "\n" + strings.ReplaceAll(headingText, "\n", "\n\n")
	}
	heading := themeStyles().strong.Render(headingText) + star
	sender := themeStyles().sender.Bold(true).Render(clip(oneLine(l.From), w-7))
	if m.thread.open {
		position := fmt.Sprintf("  %d/%d", m.thread.active+1, len(m.thread.entries))
		sender = themeStyles().sender.Bold(true).Render(clip(oneLine(l.From), w-7-len(position))) + themeStyles().quiet.Render(position)
	}
	meta := m.readerMetaLine(l.Address, l.Date, w-6)
	recipient := themeStyles().label.Bold(true).Render("to ") + themeStyles().quiet.Render(clip(oneLine(l.To), w-9))
	if l.Source != nil {
		identity := account.IdentityFor(l.Source.Account)
		label := identity.Email
		if m.sharedAddress(identity) {
			label += " · " + identity.ProviderLabel()
		}
		recipient = themeStyles().label.Bold(true).Render("account ") + themeStyles().quiet.Render(clip(label, w-14)) + " · " + recipient
		recipient = clip(recipient, w-6)
	}
	if m.thread.open {
		recipient += "\n" + themeStyles().accent.Bold(true).Render(clip(m.replySummary(m.thread.active), w-6))
	}
	vp := m.viewport
	vp.Width = w - 6
	vp.Height = m.readerBodyHeight()
	divider := readerDivider(w - 6)
	bodyLead := "\n"
	if find := m.readerFindView(w - 6); find != "" {
		bodyLead = find + "\n"
	}
	headingDivider := m.focusDivider(w-6, m.focus == 2 && !m.searching && !m.attachments.focused, m.readerWorking() || (m.readerFullscreen && m.listWorking()))
	content := heading + "\n" + headingDivider + "\n\n" + sender + "\n" + meta + "\n" + recipient + "\n" + divider + "\n" + bodyLead + themeStyles().normal.Render(vp.View())
	return panel(lipgloss.NewStyle().Padding(0, 3).Render(content), w, h)
}

func (m Model) readerMetaLine(address string, date time.Time, width int) string {
	width = max(1, width)
	stamp := date.Local().Format("Jan 2, 15:04 MST")
	stampWidth := ansi.StringWidth(stamp)
	if stampWidth >= width {
		return themeStyles().quiet.Render(clip(stamp, width))
	}
	address = clip(oneLine(address), max(0, width-stampWidth-2))
	gap := strings.Repeat(" ", max(1, width-terminaltext.Width(address)-stampWidth))
	return themeStyles().quiet.Render(address + gap + stamp)
}
func (m Model) setupView() string {
	if m.microsoftSetup {
		return m.microsoftSetupView()
	}
	w := min(66, m.width-8)
	check := "[ ]"
	if m.remember {
		check = "[✓]"
	}
	status := themeStyles().quiet.Render("Your password goes directly to Google.")
	if m.status != "" {
		s := themeStyles().quiet
		if m.failure {
			s = themeStyles().warning
		}
		status = s.Render(wrap(m.status, w-4))
	}
	if m.busy {
		status = m.spin.View() + " " + status
	}
	content := themeStyles().accent.Bold(true).Render("poste") + themeStyles().quiet.Render("  /  make room for your mail") + "\n\n" + themeStyles().strong.Render("Your inbox. A little quieter.") + "\n\n" + themeStyles().normal.Render("Connect Gmail in one small step.") + "\n" + themeStyles().quiet.Render("Use your email and a Google app password.") + "\n\n" + themeStyles().quiet.Render("EMAIL ADDRESS") + "\n" + m.inputs[0].View() + "\n\n" + themeStyles().quiet.Render("APP PASSWORD") + "\n" + m.inputs[1].View() + "\n\n" + themeStyles().accent.Render(check+" Remember in system keyring") + themeStyles().quiet.Render("  ctrl+r") + "\n\n" + themeStyles().normal.Render("1. Open myaccount.google.com/apppasswords") + "\n" + themeStyles().normal.Render("2. Name it “poste”, then paste the generated code") + "\n" + themeStyles().quiet.Render("Requires 2-Step Verification. Managed accounts may restrict it.") + "\n\n" + status + "\n\n" + themeStyles().accent.Render("enter connect") + themeStyles().quiet.Render("   tab next   ctrl+o open Google   esc quit")
	content += "\n\n" + themeStyles().accent.Render("ctrl+p  Sign in with Microsoft")
	card := lipgloss.NewStyle().Padding(1, 2).Width(w).Border(lipgloss.RoundedBorder()).BorderForeground(themeStyles().line).Render(content)
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, card)
}
func (m Model) composeView() string {
	w := min(88, m.width-12)
	title := "New message"
	if m.replyID != "" {
		title = "Reply"
	}
	status := m.status
	style := themeStyles().quiet
	if m.failure {
		style = themeStyles().warning
	}
	if m.busy {
		status = m.spin.View() + " " + status
	}
	if m.confirm == "send" {
		status = "Send this message?   y / Enter send · Esc cancel"
		style = themeStyles().accent
	}
	if m.confirm == "draft" {
		status = "Keep this draft?   s / Enter save · d discard · Esc keep writing"
		style = themeStyles().accent
	}
	text := themeStyles().accent.Bold(true).Render("poste") + themeStyles().quiet.Render("  /  "+title) + "\n\n" + themeStyles().quiet.Render("From    ") + themeStyles().normal.Render(m.mailAddress()) + "\n" + themeStyles().quiet.Render("To      ") + m.compose[0].View() + "\n" + themeStyles().quiet.Render("Cc      ") + m.compose[2].View() + "\n" + themeStyles().quiet.Render("Bcc     ") + m.compose[3].View() + "\n" + themeStyles().quiet.Render("Subject ") + m.compose[1].View() + "\n\n" + themeStyles().quiet.Render(strings.Repeat("─", w-4)) + "\n" + m.body.View() + "\n" + themeStyles().link.Render(fmt.Sprintf("%d attachments · Ctrl+N recipients · Ctrl+A account", len(m.draftFiles))) + "\n" + style.Render(wrap(status, w-4)) + "\n\n" + themeStyles().quiet.Render("Ctrl+X send · Ctrl+S save · Ctrl+O attach · Ctrl+D files · Esc close")
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, lipgloss.NewStyle().Width(w).Padding(1, 2).Border(lipgloss.RoundedBorder()).BorderForeground(themeStyles().line).Render(text))
}
func (m Model) helpView() string { m.openMenu("help"); return m.menuView() }

func (m Model) contentHeight() int         { return m.height - 3 - mailTopPadding }
func (m Model) sidebarFolderCapacity() int { return max(1, m.contentHeight()-8) }
func (m Model) listHeaderHeight() int {
	start, end := m.searchChoiceRange()
	return 3 + end - start
}
func (m Model) accountSwitcher(w int) string {
	return themeStyles().quiet.Render("  " + clip(m.accountAddressLabel(), w-6) + " ▾")
}
func (m Model) listWidth() int {
	if m.prefs.ListWidth >= 25 && m.prefs.ListWidth <= 50 {
		available := m.width
		if m.mailboxRailVisible() {
			available -= 22
		}
		return max(25, available*m.prefs.ListWidth/100)
	}
	if m.width >= 110 {
		available := m.width
		if m.mailboxRailVisible() {
			available -= 22
		}
		return max(36, min(52, available/3))
	}
	return max(25, min(36, m.width*2/5))
}
func (m Model) subjectHeading() string {
	l := m.visibleLetter()
	if l == nil {
		return ""
	}
	text := oneLine(l.Subject)
	limit := 3
	if m.largeSubject() {
		text = terminaltext.Large(text)
		limit = 2
	}
	width := m.readerWidth() - 8
	if l.Starred {
		width-- // Leave room for the star and both reader gutters.
	}
	lines := strings.Split(wrap(text, width), "\n")
	if len(lines) > limit {
		lines = lines[:limit]
		tail := "…"
		if m.largeSubject() {
			tail = terminaltext.Large(tail)
		}
		lines[limit-1] = terminaltext.Truncate(lines[limit-1], width-terminaltext.Width(tail), "") + tail
	}
	return strings.Join(lines, "\n")
}
func (m Model) largeSubject() bool {
	l := m.visibleLetter()
	return l != nil && terminaltext.Enabled() && terminaltext.HasScalableHeadingText(l.Subject) && m.readerWidth() >= 50 && m.height >= 24
}
func (m Model) subjectHeight() int {
	lines := strings.Count(m.subjectHeading(), "\n") + 1
	if m.largeSubject() {
		return 2 * lines
	}
	return lines
}
func (m Model) readerBodyHeight() int {
	headingLines := m.subjectHeight()
	extra := 0
	if m.thread.open {
		extra = 1
	}
	return max(3, m.contentHeight()-8-(headingLines-1)-extra)
}
func (m Model) readerBodyTop() int {
	extra := 0
	if m.thread.open {
		extra = 1
	}
	return mailTopPadding + m.subjectHeight() + 7 + extra
}
func localListDate(date, now time.Time) string {
	date = date.In(now.Location())
	if date.Year() == now.Year() && date.YearDay() == now.YearDay() {
		return date.Format("15:04")
	}
	return date.Format("Jan 02")
}
