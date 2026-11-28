package ui

import (
	"fmt"
	"image/color"
	"poste/internal/account"
	"poste/internal/mailbox"
	"poste/internal/terminaltext"
	"regexp"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"charm.land/lipgloss/v2"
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

// The reader's focus marker grows from the left with its scroll progress.
func (m Model) focusDivider(width int, focused bool, progress float64) string {
	if !focused {
		return readerDivider(width)
	}
	width = max(0, width)
	filled := min(width, max(3, int(float64(width)*min(1, max(0, progress)))))
	// The bar's colour runs from sage to brass across the whole width, so
	// its tip also tells how far down the mail is.
	p := themeStyles()
	return gradient(strings.Repeat("━", filled), lipgloss.Blend1D(width, p.sage, p.brass)) + readerDivider(width-filled)
}

// gradient paints text one cell at a time with colours, a Blend1D of at
// least as many steps as text has characters; extra steps are not drawn.
func gradient(text string, colors []color.Color) string {
	var b strings.Builder
	i := 0
	for _, r := range text {
		if i < len(colors) {
			b.WriteString(ansi.Style{}.ForegroundColor(colors[i]).String())
		}
		b.WriteRune(r)
		i++
	}
	b.WriteString(ansi.ResetStyle)
	return b.String()
}

// wordmark is poste's name in its accent colours.
func wordmark() string {
	p := themeStyles()
	return "\x1b[1m" + gradient("poste", lipgloss.Blend1D(5, p.sage, p.linkColor))
}

// View is the screen and the terminal modes it needs.
func (m Model) View() tea.View {
	frame, cursor := m.frameAndCursor()
	v := tea.NewView(frame)
	v.Cursor = cursor
	v.AltScreen = true
	// Every pointer move, for hover feedback; FilterMotion drops the ones
	// that change nothing.
	v.MouseMode = tea.MouseModeAllMotion
	v.ReportFocus = true
	// Key releases let Hold Space dictation end when Space comes up.
	v.KeyboardEnhancements.ReportEventTypes = true
	v.WindowTitle = m.windowTitle()
	v.ProgramStatus = m.programStatus()
	v.ProgramResume = m.programResume()
	// The terminal's own background, around and beyond the painted cells,
	// is the theme's canvas.
	v.BackgroundColor = themeStyles().ink
	if m.busy || m.savingMail() {
		v.ProgressBar = tea.NewProgressBar(tea.ProgressBarIndeterminate, 0)
	}
	return v
}

// windowTitle names what is open, for the terminal's tab and the task list:
// the mailbox with its unread count, or the message being written.
func (m Model) windowTitle() string {
	switch m.mode {
	case modeCompose:
		if m.replyID != "" {
			return "Reply · poste"
		}
		return "New message · poste"
	case modeMail:
	default:
		return "poste"
	}
	folder, path := "Inbox", "inbox"
	if m.folder < len(m.folders) {
		folder, path = m.folders[m.folder].Name, m.folders[m.folder].Path
	}
	if m.query != "" {
		folder = "Search"
	} else if badge := m.folderUnreadBadge(path); badge != "?" && strings.TrimSuffix(badge, "~") != "0" {
		folder += " (" + badge + ")"
	}
	title := folder + " · poste"
	if !m.prefs.HideEmailAddresses && m.email != "" {
		title += " · " + m.accountAddressLabel()
	}
	return title
}

// frame is the screen's content: every row, painted to the full width.
func (m Model) frame() string {
	frame, _ := m.frameAndCursor()
	return frame
}

// frameAndCursor is the frame and the terminal cursor of its focused input.
func (m Model) frameAndCursor() (string, *tea.Cursor) {
	content, all := m.screen()
	if m.drawn != nil {
		*m.drawn = all
	}
	frame := m.selectionView(m.hoverView(content, all))
	if m.prefs.HideEmailAddresses {
		frame = ClearImages() + m.privateText(frame)
	}
	// Layout is over: the links get their destinations back.
	return m.html.styledDestinations.expand(paintFrame(frame, m.width, m.height)), m.terminalCursor(all)
}
func (m Model) viewContent() string {
	content, _ := m.screen()
	return content
}

// screen is the frame's content and its clickable zones, placed where the
// frame draws them.
func (m Model) screen() (string, zones) {
	m.hits = nil
	if m.menu.kind != menuNone && m.width >= 60 && m.height >= 18 {
		return m.menuFrame()
	}
	if m.width < 60 || m.height < 18 {
		return themeStyles().normal.Render("\n  poste\n\n  A little more room, please.\n  Resize to at least 60 × 18.\n\n  Ctrl+C to exit."), nil
	}
	if m.mode == modeConnecting {
		return m.connectingView(), nil
	}
	if m.mode == modeSetup {
		return m.setupScreen()
	}
	if m.mode == modeCompose {
		return m.composeScreen()
	}
	if m.themePicker {
		return m.themeView()
	}
	if m.folderPicker {
		return m.folderView(), nil
	}
	h := m.contentHeight()
	var all zones
	var blocks []string
	draw := func(x int, block func(Model) string) {
		text, zs := m.collect(block)
		all.place(x, mailTopPadding, zs)
		blocks = append(blocks, text)
	}
	list := func(m Model) string { return m.messageList(m.listWidth(), h) }
	reader := func(m Model) string { return m.reader(m.readerWidth(), h) }
	if m.readerFullscreen {
		draw(0, reader)
		if m.attachmentSidebarWidth() > 0 {
			draw(m.attachmentLeft(), func(m Model) string { return m.attachmentSidebar(h) })
		}
	} else {
		if m.mailboxRailVisible() {
			draw(0, func(m Model) string { return m.sidebar(mailboxRailWidth, h) })
		}
		draw(m.listLeft(), list)
		draw(m.readerLeft(), reader)
		// The list's right border is a handle that resizes it.
		all.add("divider", m.readerLeft()-1, mailTopPadding, 1, h, zButton)
	}
	content := lipgloss.JoinHorizontal(lipgloss.Top, blocks...)
	footer, footerZones := m.collect(Model.footerView)
	all.place(0, mailTopPadding+h, footerZones)
	protocol := m.imageProtocol
	if !m.html.original && !m.attachments.open {
		protocol += m.remoteImages.protocol
	}
	if m.prefs.HideEmailAddresses {
		protocol = ""
	}
	screen := lipgloss.NewStyle().Background(themeStyles().ink).Foreground(themeStyles().paper).Width(m.width).Height(m.height).MaxHeight(m.height).Render(strings.Repeat("\n", mailTopPadding) + content + "\n" + footer)
	return protocol + m.drawToasts(screen, &all), all
}
func (m Model) sidebar(w, h int) string {
	m.zone("pane:folders", 0, 0, w, h, zPane)
	rows := []string{themeStyles().label.Bold(true).Render("  MAILBOXES"), ""}
	icons := map[mailbox.FolderRole]string{mailbox.FolderInbox: "▣", mailbox.FolderStarred: "☆", mailbox.FolderSent: "↗", mailbox.FolderDrafts: "≡", mailbox.FolderAll: "▤", mailbox.FolderTrash: "⌫", mailbox.FolderSpam: "!", mailbox.FolderLabel: "·", mailbox.FolderImportant: "!"}
	// Keep the selected mailbox visible even with a long Gmail label list.
	count := m.sidebarFolderCapacity()
	start := max(0, m.folder-count+1)
	for i := start; i < len(m.folders) && i < start+count; i++ {
		f := m.folders[i]
		text := "  " + icons[f.Role] + "  " + f.Name
		style := lipgloss.NewStyle().Foreground(themeStyles().secondary)
		if i == m.folder {
			style = themeStyles().accent.Bold(true).Background(themeStyles().selectedBG)
			if m.focus == paneFolders {
				text = "▎ " + icons[f.Role] + "  " + f.Name
			}
		}
		label := m.clip(text, w-3)
		if m.prefs.ShowUnreadCounts {
			badge := m.folderUnreadBadge(f.Path)
			label = m.clip(text, w-4-len(badge))
			label += strings.Repeat(" ", max(1, w-3-lipgloss.Width(label)-len(badge))) + badge
		}
		m.zone(fmt.Sprintf("folder:%d", i), 0, len(rows), w-1, 1, zRow)
		rows = append(rows, style.Width(w-2).Render(label))
	}
	for len(rows) < h-6 {
		rows = append(rows, "")
	}
	for id, y := range map[string]int{"key:c": h - 6, "key:d": h - 5, "key:,": h - 3, "accounts": h - 1} {
		m.zone(id, 0, y, w-1, 1, zRow)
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
		title = "/ " + m.query
	}
	if m.unreadFilter {
		if title == "" {
			title = "Unread"
		} else {
			title += " · unread"
		}
	}
	if m.focus == paneFolders && !m.mailboxRailVisible() {
		title = "‹ " + title + " ›"
	}
	m.zone("pane:list", 0, 0, w, h, zPane)
	if len(m.batchSelection) > 0 && !m.searching {
		m.zone("selection:actions", 0, 0, w-1, 1, zRow)
	} else if !m.searching {
		m.zone("search", 0, 0, w-1, 1, zRow)
	}
	var rows []string
	if len(m.batchSelection) > 0 && !m.searching {
		rows = append(rows, themeStyles().accent.Bold(true).Render("  "+m.clip(fmt.Sprintf("%d selected · Actions ▾", len(m.batchSelection)), w-4)))
	} else if m.searching {
		input := m.search
		input.SetWidth(max(1, w-7))
		view, cursor := m.inputView(input, false)
		m.cursorZone(cursor, 3, len(rows))
		rows = append(rows, "   "+view)
	} else if title == "" {
		rows = append(rows, themeStyles().quiet.Render("   / Search"))
	} else {
		width := w - 13
		if m.searchControlsActive() {
			width = w - 4
		}
		rows = append(rows, themeStyles().accent.Bold(true).Render("  "+m.clip(title, width)))
		if !m.searchControlsActive() {
			rows[len(rows)-1] += themeStyles().quiet.Render("  / Search")
		}
	}
	if lines := m.searchControlLines(); len(lines) > 0 {
		m.zone("searchScope", 0, 1, w-1, 1, zRow)
		if m.searching && len(searchFilterTerms(m.searchControlQuery())) > 0 {
			// The filter row reads "‹ 1/2 term › ×": its ends step and remove.
			m.zone("filter:edit", 0, 2, w-1, 1, zRow)
			m.zone("filter:prev", 0, 2, 6, 1, zButton)
			m.zone("filter:next", w-5, 2, 2, 1, zButton)
			m.zone("filter:remove", w-3, 2, 2, 1, zButton)
		}
	}
	rows = append(rows, m.searchControlRows(w)...)
	divider := m.focusDivider(w-5, m.focus == paneList, 0)
	if m.searching {
		divider = themeStyles().accent.Render(strings.Repeat("─", max(0, w-5)))
	}
	rows = append(rows, "  "+divider)
	start, _ := m.searchChoiceRange()
	for i := range m.searchCompletionRows(w) {
		m.zone(fmt.Sprintf("completion:%d", start+i), 0, len(rows)+i, w-1, 1, zRow)
	}
	rows = append(rows, m.searchCompletionRows(w)...)
	rows = append(rows, "")
	capacity := m.listCapacity()
	start = min(m.offset, max(0, len(m.messages)-capacity))
	if len(m.messages) == 0 {
		text := "Nothing here.\n\n  Enjoy a little quiet."
		if m.busy || m.syncing {
			text = "Fetching 20 messages…"
		} else if m.searching {
			text = "Edit query, then Enter to search."
		} else if m.query != "" || m.unreadFilter {
			if m.failure {
				text = "Search could not finish.\n\n  R retries."
			} else {
				text = "Try fewer words or filters.\n\n/ edit query · ^F filters"
				if broad, ok := m.broadSearchFolder(); ok && broad.Path != m.folderPath() {
					text += "\n^S search " + m.clip(broad.Name, w-14)
				}
			}
		}
		for _, line := range strings.Split(text, "\n") {
			rows = append(rows, themeStyles().quiet.Render("  "+m.clip(line, w-4)))
		}
	}
	highlights := searchHighlightsFor(m.query)
	excerpts := m.searchExcerptsActive()
	var senderHits, subjectHits *regexp.Regexp
	if highlights != nil {
		senderHits, subjectHits = highlights.sender, highlights.subject
	}
	rowLines := m.rowHeight()
	if !m.prefs.Compact {
		rowLines--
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
		who := m.clip(oneLine(msg.From), w-14)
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
		first := base.Foreground(p.sage).Render(prefix) + base.Foreground(p.labelColor).Render(dot) + " " + highlightSearch(senderStyle.Render(who), senderHits) + strings.Repeat(" ", max(1, w-6-ansi.StringWidth(who)-len(date))) + base.Foreground(p.muted).Render(date)
		second := "   " + highlightSearch(base.Foreground(p.paper).Render(m.clip(oneLine(msg.Subject), w-6-len(star))), subjectHits)
		if msg.Starred {
			second += base.Foreground(p.brass).Render(" ★")
		}
		// The blank row between messages belongs to neither.
		m.zone(fmt.Sprintf("message:%d", i), 0, len(rows), w-1, rowLines, zRow)
		rows = append(rows, fillSurface(m.clip(first, w-2), bg, w-1), fillSurface(second, bg, w-1))
		if excerpts {
			quiet := func(s string) string { return base.Foreground(p.muted).Italic(true).Render(s) }
			normal := func(s string) string { return base.Foreground(p.secondary).Render(s) }
			rows = append(rows, fillSurface("   "+m.searchExcerptRow(msg, w-6, normal, quiet), bg, w-1))
		}
		if !m.prefs.Compact {
			rows = append(rows, "")
		}
	}
	if m.listEndRow() >= 0 {
		if m.nextBefore != 0 {
			m.zone("nextPage", 0, len(rows), w-1, 1, zRow)
			rows = append(rows, themeStyles().accent.Render("   ^N  Next page"))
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
		m.zone("accounts", 0, h-1, w-1, 1, zRow)
		content = panel(content, w-1, h-1) + "\n" + m.accountSwitcher(w)
	}
	return lipgloss.NewStyle().BorderRight(true).BorderStyle(lipgloss.NormalBorder()).BorderForeground(themeStyles().line).Render(panel(content, w-1, h))
}
func (m Model) reader(w, h int) string {
	if m.attachments.open && m.attachmentSidebarWidth() == 0 {
		return m.attachmentReader(w, h)
	}
	m.zone("pane:reader", 0, 0, w, h, zPane)
	if m.reading || (m.thread.open && m.thread.reading) {
		return panel(themeStyles().quiet.Render("\n   "+m.spin.View()+" Opening message…"), w, h)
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
	sender := themeStyles().sender.Bold(true).Render(m.clip(oneLine(l.From), w-7))
	if m.thread.open {
		count := len(m.thread.entries)
		position := "  " + pageDots(m.thread.active, count)
		name := m.clip(oneLine(l.From), w-7-ansi.StringWidth(position))
		before, after, dot := strings.Cut(position, "●")
		sender = themeStyles().sender.Bold(true).Render(name) + themeStyles().quiet.Render(before)
		if dot {
			sender += themeStyles().accent.Render("●") + themeStyles().quiet.Render(after)
		}
		if count <= maxDots {
			// Each dot opens its reply; the sender row is below the heading,
			// its rule and a blank row, inside the reader's 3-cell gutter.
			row := strings.Count(heading, "\n") + 3
			x := 3 + ansi.StringWidth(name) + 2
			for i := range count {
				m.zone(fmt.Sprintf("threadMessage:%d", i), x+2*i, row, 1, 1, zButton)
			}
		}
	}
	meta := m.readerMetaLine(l.Address, l.Date, w-6)
	recipient := themeStyles().label.Bold(true).Render("to ") + themeStyles().quiet.Render(m.clip(oneLine(l.To), w-9))
	if l.Source != nil {
		identity := account.IdentityFor(l.Source.Account)
		label := identity.Email
		if m.sharedAddress(identity) {
			label += " · " + identity.ProviderLabel()
		}
		recipient = themeStyles().label.Bold(true).Render("account ") + themeStyles().quiet.Render(m.clip(label, w-14)) + " · " + recipient
		recipient = m.clip(recipient, w-6)
	}
	if m.thread.open {
		recipient += "\n" + themeStyles().accent.Bold(true).Render(m.clip(m.replySummary(m.thread.active), w-6))
	}
	vp := m.viewport
	vp.SetWidth(w - 6)
	vp.SetHeight(m.readerBodyHeight())
	divider := readerDivider(w - 6)
	bodyLead := "\n"
	if find, cursor := m.readerFindView(w - 6); find != "" {
		// The find bar is the row above the body, inside the reader's gutter.
		m.cursorZone(cursor, 3, m.readerBodyTop()-mailTopPadding-1)
		bodyLead = find + "\n"
	} else if note := m.readerSearchMatchNote(w - 6); note != "" {
		bodyLead = note + "\n"
	}
	headingDivider := m.focusDivider(w-6, m.focus == paneReader && !m.searching && !m.attachments.focused, vp.ScrollPercent())
	body := vp.View()
	if highlights := searchHighlightsFor(m.query); highlights != nil && m.readerFind.query == "" {
		sender = highlightSearch(sender, highlights.sender)
		// Match navigation already styles the active hit in viewport content.
		if m.readerFind.mailboxQuery == "" {
			body = highlightSearchLines(body, highlights.body)
		}
	}
	bodyTop := m.readerBodyTop() - mailTopPadding
	if m.readerFind.editing || m.readerFind.query != "" {
		m.zone("readerFind", 0, bodyTop-1, w, 1, zRow)
	}
	if m.thread.open {
		if parent := m.thread.links[m.thread.active].Parent; parent >= 0 {
			// The reply summary under the recipients links to the parent.
			m.zone(fmt.Sprintf("threadMessage:%d", parent), 0, bodyTop-3, w, 1, zRow)
		}
		for line, index := range m.thread.hitRows {
			if row := line - vp.YOffset(); row >= 0 && row < vp.Height() {
				m.zone(fmt.Sprintf("threadMessage:%d", index), 0, bodyTop+row, w, 1, zRow)
			}
		}
	}
	content := heading + "\n" + headingDivider + "\n\n" + sender + "\n" + meta + "\n" + recipient + "\n" + divider + "\n" + bodyLead + themeStyles().normal.Render(body)
	return panel(lipgloss.NewStyle().Padding(0, 3).Render(content), w, h)
}

func (m Model) readerMetaLine(address string, date time.Time, width int) string {
	width = max(1, width)
	stamp := date.Local().Format("Jan 2, 15:04 MST")
	stampWidth := ansi.StringWidth(stamp)
	if stampWidth >= width {
		return themeStyles().quiet.Render(m.clip(stamp, width))
	}
	address = m.clip(oneLine(address), max(0, width-stampWidth-2))
	gap := strings.Repeat(" ", max(1, width-terminaltext.Width(address)-stampWidth))
	return themeStyles().quiet.Render(address + gap + stamp)
}
func (m Model) contentHeight() int         { return m.height - 3 - mailTopPadding }
func (m Model) sidebarFolderCapacity() int { return max(1, m.contentHeight()-8) }
func (m Model) listHeaderHeight() int {
	start, end := m.searchChoiceRange()
	return 3 + len(m.searchControlLines()) + end - start
}
func (m Model) accountSwitcher(w int) string {
	return themeStyles().quiet.Render("  " + m.clip(m.accountAddressLabel(), w-6) + " ▾")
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
	text := m.privateText(oneLine(l.Subject))
	limit := 3
	if m.largeSubject() {
		text = terminaltext.Large(text)
		limit = 2
	}
	width := m.readerWidth() - 8
	if l.Starred {
		width-- // Leave room for the star and both reader gutters.
	}
	lines := strings.Split(m.wrap(text, width), "\n")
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

// headingPlace describes where the reader draws a large subject: its column,
// width and height, or "" when no large subject is on screen.
func (m Model) headingPlace() string {
	if m.menu.kind != menuNone || m.width < 60 || m.height < 18 || m.mode != modeMail || m.themePicker || m.folderPicker ||
		m.attachments.open && m.attachmentSidebarWidth() == 0 || m.reading || m.thread.open && m.thread.reading || !m.largeSubject() {
		return ""
	}
	return fmt.Sprint(m.readerLeft(), m.readerWidth(), m.subjectHeight())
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
