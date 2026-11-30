package ui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
)

func (m Model) onboardingScreen() (string, zones) {
	p := themeStyles()
	maxW := 76
	if m.onboarding.step == onboardingTryKeys {
		maxW = 92
	}
	w := min(maxW, max(50, m.width-8))
	short := m.height < 24
	if m.onboarding.step == onboardingTryKeys && m.height < 26 {
		short = true
	}

	var cardZones zones
	var rows []string

	// Row 0: brand wordmark + clickable progress pips + clickable Skip button.
	brand := wordmark() + p.quiet.Render("  /  welcome")
	skipLabel := "Esc skip"
	skipRendered := p.quiet.Render(skipLabel)
	pips, pipOffsets := m.onboardingPips()
	pipsW := lipgloss.Width(pips)
	brandW := lipgloss.Width(brand)
	skipW := lipgloss.Width(skipRendered)

	headerLine := brand
	pipsX := -1
	if brandW+pipsW+skipW+4 <= w {
		leftGap := (w - brandW - pipsW - skipW) / 2
		rightGap := w - brandW - leftGap - pipsW - skipW
		pipsX = brandW + leftGap
		headerLine = brand + strings.Repeat(" ", max(1, leftGap)) + pips + strings.Repeat(" ", max(1, rightGap)) + skipRendered
	} else {
		gap := max(1, w-brandW-skipW)
		headerLine = brand + strings.Repeat(" ", gap) + skipRendered
	}
	// Card has 1-cell border + 2-cell horizontal padding -> content starts at x=3, y=1 (or y=2 when padded).
	padV := 1
	if short {
		padV = 0
	}
	contentX := 3
	contentY := 1 + padV
	if pipsX >= 0 {
		for i, off := range pipOffsets {
			cardZones.add("onboardStep:"+strconv.Itoa(i), contentX+pipsX+off, contentY+len(rows), 1, 1, zButton)
		}
	}
	cardZones.add("onboardSkip", contentX+max(0, w-skipW), contentY+len(rows), skipW, 1, zButton)
	rows = append(rows, headerLine)

	// Row 1: sage -> brass progress bar advancing across the 5 beats.
	progress := float64(m.onboarding.step+1) / float64(onboardingSteps)
	rows = append(rows, m.focusDivider(w, true, progress))
	if !short {
		rows = append(rows, "")
	}

	// Step body.
	switch m.onboarding.step {
	case onboardingWelcome:
		m.renderOnboardingWelcome(w, short, contentX, contentY, &rows, &cardZones)
	case onboardingLook:
		m.renderOnboardingLook(w, short, contentX, contentY, &rows, &cardZones)
	case onboardingHands:
		m.renderOnboardingHands(w, short, contentX, contentY, &rows, &cardZones)
	case onboardingTryKeys:
		m.renderOnboardingSandbox(w, short, contentX, contentY, &rows, &cardZones)
	case onboardingFinish:
		m.renderOnboardingFinish(w, short, contentX, contentY, &rows, &cardZones)
	}

	// Bottom divider + navigation bar.
	if !short {
		rows = append(rows, "")
	}
	rows = append(rows, p.quiet.Render(strings.Repeat("─", w)))
	m.renderOnboardingFooter(w, contentX, contentY, &rows, &cardZones)

	card := lipgloss.NewStyle().
		Width(w+6).
		Padding(padV, 2).
		Border(lipgloss.RoundedBorder()).
		BorderForeground(p.line).
		Render(strings.Join(rows, "\n"))

	cardW, cardH := lipgloss.Width(card), lipgloss.Height(card)
	x := max(0, (m.width-cardW)/2)
	y := max(0, (m.height-cardH)/2)

	var all zones
	all.place(x, y, cardZones)
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, card), all
}

func (m Model) onboardingPips() (string, []int) {
	p := themeStyles()
	var b strings.Builder
	offsets := make([]int, onboardingSteps)
	col := 0
	for i := range onboardingSteps {
		if i > 0 {
			b.WriteString(" ")
			col++
		}
		offsets[i] = col
		switch {
		case i == m.onboarding.step:
			b.WriteString(p.accent.Bold(true).Render("●"))
		case i < m.onboarding.step:
			b.WriteString(p.accent.Render("●"))
		default:
			b.WriteString(p.quiet.Render("○"))
		}
		col++
	}
	return b.String(), offsets
}

func (m Model) renderOnboardingWelcome(w int, short bool, cx, cy int, rows *[]string, zs *zones) {
	p := themeStyles()
	if !short && w >= 66 {
		stampDay := time.Now().Format("02")
		stampMon := strings.ToUpper(time.Now().Format("Jan"))
		brass := lipgloss.NewStyle().Foreground(p.brass)
		lineStyle := lipgloss.NewStyle().Foreground(p.line)
		postcard := []string{
			lineStyle.Render("╭─────────────────────────────╮"),
			lineStyle.Render("│") + " " + p.accent.Bold(true).Render("POSTE") + "             " + brass.Render("┌───────┐") + " " + lineStyle.Render("│"),
			lineStyle.Render("│") + "                   " + brass.Render("│ ★  "+stampDay+" │") + " " + lineStyle.Render("│"),
			lineStyle.Render("│") + " " + p.quiet.Render("To: ") + p.strong.Render("You") + "           " + brass.Render("│  "+stampMon+"  │") + " " + lineStyle.Render("│"),
			lineStyle.Render("│") + "                   " + brass.Render("└───────┘") + " " + lineStyle.Render("│"),
			lineStyle.Render("│") + " " + p.normal.Render("No tabs. No banners.") + "        " + lineStyle.Render("│"),
			lineStyle.Render("│") + " " + p.normal.Render("Just your mail.") + "             " + lineStyle.Render("│"),
			lineStyle.Render("╰─────────────────────────────╯"),
		}
		leftW := w - 33
		greeting := []string{
			"",
			p.strong.Render("Welcome to poste."),
			"",
		}
		for _, ln := range strings.Split(m.wrap("Email in a terminal shouldn't feel like a chore.", leftW), "\n") {
			greeting = append(greeting, p.normal.Render(ln))
		}
		greeting = append(greeting, "")
		for _, ln := range strings.Split(m.wrap("Pick a palette and how you like to write, or skip straight past this.", leftW), "\n") {
			greeting = append(greeting, p.quiet.Render(ln))
		}
		for i := range max(len(postcard), len(greeting)) {
			l, r := "", ""
			if i < len(greeting) {
				l = greeting[i]
			}
			if i < len(postcard) {
				r = postcard[i]
			}
			gap := max(2, w-lipgloss.Width(l)-lipgloss.Width(r))
			*rows = append(*rows, l+strings.Repeat(" ", gap)+r)
		}
		*rows = append(*rows, "")
	} else {
		*rows = append(*rows, p.strong.Render("Welcome to poste."))
		*rows = append(*rows, p.quiet.Render(m.clip("Pick a palette and how you write, or skip past this.", w)))
		*rows = append(*rows, "")
	}

	choices := m.onboardingWelcomeChoices()
	selected := max(0, min(m.onboarding.welcomeChoice, len(choices)-1))
	for i, c := range choices {
		m.appendOnboardingChoiceRow("onboardWelcome:"+strconv.Itoa(i), c, i == selected, w, cx, cy, rows, zs)
	}
	if !short {
		*rows = append(*rows, "")
	}
	*rows = append(*rows, p.quiet.Render(m.clip(choices[selected].detail, w)))
}

func (m Model) renderOnboardingLook(w int, short bool, cx, cy int, rows *[]string, zs *zones) {
	p := themeStyles()
	*rows = append(*rows, p.strong.Render("Pick your colors"))
	if !short {
		*rows = append(*rows, p.quiet.Render("Everything updates live on the right. Flip through a few."), "")
	}

	theme := themeStyles().theme
	swatches := ""
	for _, c := range []string{theme.Colors[5], theme.Colors[6], theme.Colors[9], theme.Colors[10]} {
		swatches += lipgloss.NewStyle().Foreground(lipgloss.Color(c)).Render("● ")
	}
	swatches = strings.TrimRight(swatches, " ")

	radio := func(active bool, label string, focused bool) string {
		if active {
			st := p.normal
			if focused {
				st = p.accent.Bold(true)
			}
			return st.Render("● " + label)
		}
		return p.quiet.Render("○ " + label)
	}

	if w >= 68 && !short {
		leftW := 38
		rightW := w - leftW - 3
		preview := m.onboardingMiniInbox(rightW)

		controls := make([]string, 0, 8)
		addControl := func(idx int, label, value, caption string) {
			focused := m.onboarding.row == idx
			prefix := "  "
			lblStyle := p.quiet
			if focused {
				prefix = p.accent.Render("› ")
				lblStyle = p.strong
			}
			line := prefix + lblStyle.Render(fmt.Sprintf("%-8s", label)) + value
			if focused {
				line = fillSurface(line, p.selectedBG, leftW)
			}
			rowY := cy + len(*rows) + len(controls)
			zs.add("onboardLook:"+strconv.Itoa(idx), cx, rowY, leftW, 1, zRow)
			controls = append(controls, line)
			if caption != "" {
				controls = append(controls, "  "+p.quiet.Render(m.clip(caption, leftW-2)))
			}
		}

		themeName := m.clip(theme.Name, leftW-16)
		themeVal := p.accent.Render("‹ ") + p.strong.Render(themeName) + p.accent.Render(" ›")
		prevX := cx + 10
		nextX := cx + 10 + 2 + lipgloss.Width(themeName)
		focused0 := m.onboarding.row == 0
		prefix0, lbl0 := "  ", p.quiet
		if focused0 {
			prefix0, lbl0 = p.accent.Render("› "), p.strong
		}
		line0 := prefix0 + lbl0.Render(fmt.Sprintf("%-8s", "Palette")) + themeVal
		if focused0 {
			line0 = fillSurface(line0, p.selectedBG, leftW)
		}
		rowY0 := cy + len(*rows)
		zs.add("onboardLook:0", cx, rowY0, leftW, 1, zRow)
		zs.add("onboardThemePrev", prevX, rowY0, 2, 1, zButton)
		zs.add("onboardThemeNext", nextX, rowY0, 2, 1, zButton)
		controls = append(controls,
			line0,
			"  "+p.quiet.Render(fmt.Sprintf("%d / %d  ", m.onboardingThemeIndex()+1, len(themes)))+swatches,
			"",
		)
		addControl(1, "Rows", radio(!m.prefs.Compact, "Roomy", m.onboarding.row == 1)+"     "+radio(m.prefs.Compact, "Compact", m.onboarding.row == 1), "Blank line between rows, or tighter list.")
		controls = append(controls, "")
		addControl(2, "Unread", radio(m.prefs.ShowUnreadCounts, "Show", m.onboarding.row == 2)+"      "+radio(!m.prefs.ShowUnreadCounts, "Hide", m.onboarding.row == 2), "Unread counts next to folder names.")

		for i := range max(len(controls), len(preview)) {
			l, r := "", ""
			if i < len(controls) {
				l = controls[i]
			}
			if i < len(preview) {
				r = preview[i]
			}
			pad := max(2, leftW-lipgloss.Width(l)+3)
			*rows = append(*rows, l+strings.Repeat(" ", pad)+r)
		}
		return
	}

	// Compact stacked layout for smaller terminals (60x18+).
	themeVal := p.accent.Render("‹ ") + p.strong.Render(m.clip(theme.Name, 20)) + p.accent.Render(" ›") + "  " + swatches
	items := []struct {
		label string
		val   string
	}{
		{"Palette", themeVal},
		{"Rows", radio(!m.prefs.Compact, "Roomy", m.onboarding.row == 1) + "      " + radio(m.prefs.Compact, "Compact", m.onboarding.row == 1)},
		{"Unread", radio(m.prefs.ShowUnreadCounts, "Show", m.onboarding.row == 2) + "       " + radio(!m.prefs.ShowUnreadCounts, "Hide", m.onboarding.row == 2)},
	}
	for i, it := range items {
		focused := m.onboarding.row == i
		prefix, lblStyle := "  ", p.quiet
		if focused {
			prefix, lblStyle = p.accent.Render("› "), p.strong
		}
		line := prefix + lblStyle.Render(fmt.Sprintf("%-9s", it.label)) + it.val
		if focused {
			line = fillSurface(line, p.selectedBG, w)
		}
		zs.add("onboardLook:"+strconv.Itoa(i), cx, cy+len(*rows), w, 1, zPopupRow)
		*rows = append(*rows, line)
	}
	if m.height >= 20 {
		*rows = append(*rows, "")
		*rows = append(*rows, m.onboardingMiniInbox(w)...)
	}
}

func (m Model) onboardingMiniInbox(width int) []string {
	p := themeStyles()
	inner := max(20, width-4)
	header := p.accent.Render("▣ ") + p.strong.Render("Inbox")
	if m.prefs.ShowUnreadCounts {
		header += " " + p.quiet.Render("(2)")
	}
	brass := lipgloss.NewStyle().Foreground(p.brass)
	var lines []string
	lines = append(lines, header)
	lines = append(lines, m.focusDivider(inner, true, 0.35))

	sample := []struct {
		sender, subject string
		unread, starred bool
	}{
		{"Sam", "Found your jacket", true, true},
		{"Receipt", "Coffee & a croissant", true, false},
		{"Mom", "Call me when free", false, false},
	}
	for i, s := range sample {
		dot := "  "
		if s.unread {
			dot = p.accent.Render("● ")
		}
		star := ""
		if s.starred {
			star = " " + brass.Render("★")
		}
		if m.prefs.Compact {
			lead := dot + p.sender.Render(m.clip(s.sender, 11)) + " " + p.quiet.Render(m.clip(s.subject, max(4, inner-17))) + star
			if i == 0 {
				lead = p.accent.Render("▎") + lead
				lead = fillSurface(lead, p.selectedBG, inner)
			} else {
				lead = " " + lead
			}
			lines = append(lines, lead)
		} else {
			r1 := dot + p.strong.Render(m.clip(s.sender, inner-5)) + star
			r2 := "  " + p.quiet.Render(m.clip(s.subject, inner-3))
			if i == 0 {
				r1 = fillSurface(p.accent.Render("▎")+r1, p.selectedBG, inner)
				r2 = fillSurface(p.accent.Render("▎")+r2, p.selectedBG, inner)
			} else {
				r1 = " " + r1
				r2 = " " + r2
			}
			lines = append(lines, r1, r2)
			if i == 1 {
				break // 2 spacious rows fit cleanly in the preview box
			}
		}
	}
	box := lipgloss.NewStyle().
		Width(inner+4).
		Padding(0, 1).
		Border(lipgloss.RoundedBorder()).
		BorderForeground(p.line).
		Render(strings.Join(lines, "\n"))
	return strings.Split(box, "\n")
}

func (m Model) renderOnboardingHands(w int, short bool, cx, cy int, rows *[]string, zs *zones) {
	p := themeStyles()
	*rows = append(*rows, p.strong.Render("How you write"))
	if !short {
		*rows = append(*rows, p.quiet.Render("Pick your composer keys and how long to wait before mail actually leaves."), "")
	}

	radio := func(active bool, label string, focused bool) string {
		if active {
			st := p.normal
			if focused {
				st = p.accent.Bold(true)
			}
			return st.Render("● " + label)
		}
		return p.quiet.Render("○ " + label)
	}

	// Row 0: Composer keys.
	row0Focused := m.onboarding.row == 0
	p0, l0 := "  ", p.quiet
	if row0Focused {
		p0, l0 = p.accent.Render("› "), p.strong
	}
	line0 := p0 + l0.Render(fmt.Sprintf("%-11s", "Keys")) +
		radio(!m.prefs.VimBindings, "Standard", row0Focused) + "   " +
		radio(m.prefs.VimBindings, "Vim", row0Focused)
	if row0Focused {
		line0 = fillSurface(line0, p.selectedBG, w)
	}
	zs.add("onboardHands:0", cx, cy+len(*rows), w, 1, zPopupRow)
	*rows = append(*rows, line0)
	if !short {
		quip := "Normal typing. Tab jumps fields, Ctrl+X sends."
		if m.prefs.VimBindings {
			quip = "Normal, insert, and visual modes inside the composer."
		}
		*rows = append(*rows, "  "+p.quiet.Render(m.clip(quip, w-2)), "")
	}

	// Row 1: Undo-send delay with clickable pills.
	row1Focused := m.onboarding.row == 1
	p1, l1 := "  ", p.quiet
	if row1Focused {
		p1, l1 = p.accent.Render("› "), p.strong
	}
	var pills strings.Builder
	pillX := 13 // len("› ") + 11
	y1 := cy + len(*rows)
	zs.add("onboardHands:1", cx, y1, w, 1, zRow)
	for i, d := range onboardingSendDelays {
		lbl := strconv.Itoa(d) + "s"
		if d == 0 {
			lbl = "Off"
		}
		pill := radio(m.prefs.SendDelay == d, lbl, row1Focused)
		if i > 0 {
			pills.WriteString("   ")
			pillX += 3
		}
		pw := lipgloss.Width(pill)
		zs.add("onboardDelay:"+strconv.Itoa(i), cx+pillX, y1, pw, 1, zButton)
		pills.WriteString(pill)
		pillX += pw
	}
	line1 := p1 + l1.Render(fmt.Sprintf("%-11s", "Undo send")) + pills.String()
	if row1Focused {
		line1 = fillSurface(line1, p.selectedBG, w)
	}
	*rows = append(*rows, line1)
	if !short {
		var delayQuip string
		switch m.prefs.SendDelay {
		case 0:
			delayQuip = "No delay. Sends the second you hit confirm."
		case 5:
			delayQuip = "Five seconds to regret hitting send."
		case 30:
			delayQuip = "Half a minute. Good for emails you shouldn't send angry."
		default:
			delayQuip = "Ten seconds to notice you forgot the attachment."
		}
		*rows = append(*rows, "  "+p.quiet.Render(m.clip(delayQuip, w-2)), "")
	}

	// Row 2: Spell check.
	row2Focused := m.onboarding.row == 2
	p2, l2 := "  ", p.quiet
	if row2Focused {
		p2, l2 = p.accent.Render("› "), p.strong
	}
	line2 := p2 + l2.Render(fmt.Sprintf("%-11s", "Spelling")) +
		radio(m.prefs.SpellCheck, "On", row2Focused) + "         " +
		radio(!m.prefs.SpellCheck, "Off", row2Focused)
	if row2Focused {
		line2 = fillSurface(line2, p.selectedBG, w)
	}
	zs.add("onboardHands:2", cx, cy+len(*rows), w, 1, zPopupRow)
	*rows = append(*rows, line2)
	if !short {
		spellQuip := "Underlines typos in the composer while you write."
		if !m.prefs.SpellCheck {
			spellQuip = "No spellcheck underlines in the composer."
		}
		*rows = append(*rows, "  "+p.quiet.Render(m.clip(spellQuip, w-2)))
	}
}

func (m Model) renderOnboardingSandbox(w int, short bool, cx, cy int, rows *[]string, zs *zones) {
	p := themeStyles()
	brass := lipgloss.NewStyle().Foreground(p.brass)
	*rows = append(*rows, p.strong.Render("Try a few shortcuts (optional)"))

	badge := func(done bool, idle, complete string, style lipgloss.Style) string {
		if done {
			return style.Bold(true).Render(complete)
		}
		return p.quiet.Render("○ " + idle)
	}
	checklist := badge(m.onboarding.triedMove, "j/k move", "✓ Moved", p.accent) + "   " +
		badge(m.onboarding.triedStar, "s star", "★ Starred", brass) + "   " +
		badge(m.onboarding.triedRead, "u read", "✓ Read/unread", p.accent) + "   " +
		badge(m.onboarding.triedArchive, "e archive", "✓ Archived", p.accent)
	*rows = append(*rows, checklist)
	if !short {
		*rows = append(*rows, "")
	}

	visible := m.onboardingVisibleSandbox()
	unreadCount := 0
	for _, idx := range visible {
		if m.onboarding.sandbox[idx].unread {
			unreadCount++
		}
	}

	if w >= 68 && m.height >= 24 {
		listW := max(30, w*44/100)
		readW := w - listW - 2
		listInner := listW - 4
		readInner := readW - 4
		const paneInnerRows = 10

		// Left pane: mini Poste message list with 2-line cards.
		inboxTitle := p.accent.Render("▣ ") + p.strong.Render("Inbox")
		if unreadCount > 0 {
			inboxTitle += " " + p.quiet.Render(fmt.Sprintf("(%d)", unreadCount))
		}
		progress := 1.0
		if len(visible) > 1 {
			progress = float64(m.onboarding.sandboxCursor) / float64(len(visible)-1)
		}
		listLines := []string{
			inboxTitle,
			m.focusDivider(listInner, true, progress),
		}
		paneTopY := cy + len(*rows) + 1 // +1 for top border of the inner box
		if len(visible) == 0 {
			listLines = append(listLines,
				"",
				p.accent.Bold(true).Render("  All clear."),
				p.quiet.Render("  Press z to undo or r to reset."),
			)
		} else {
			for vi, idx := range visible {
				msg := m.onboarding.sandbox[idx]
				selected := vi == m.onboarding.sandboxCursor
				dot := "  "
				if msg.unread {
					dot = p.accent.Render("● ")
				}
				star := ""
				if msg.starred {
					star = " " + brass.Render("★")
				}
				whenStr := p.quiet.Render(msg.when)
				senderStyle := p.sender
				if msg.unread {
					senderStyle = p.strong
				}
				senderMax := max(6, listInner-lipgloss.Width(whenStr)-lipgloss.Width(star)-5)
				sender := senderStyle.Render(m.clip(msg.from, senderMax))
				row1Left := dot + sender + star
				gap1 := max(1, listInner-1-lipgloss.Width(row1Left)-lipgloss.Width(whenStr))
				r1 := row1Left + strings.Repeat(" ", gap1) + whenStr
				subjStyle := p.quiet
				if selected {
					subjStyle = p.normal
				}
				r2 := "  " + subjStyle.Render(m.clip(msg.subject, max(4, listInner-3)))
				if selected {
					r1 = fillSurface(p.accent.Render("▎")+r1, p.selectedBG, listInner)
					r2 = fillSurface(p.accent.Render("▎")+r2, p.selectedBG, listInner)
				} else {
					r1 = " " + r1
					r2 = " " + r2
				}
				// Clickable 2-row hit zone inside left pane border + padding.
				zs.add("onboardSandbox:"+strconv.Itoa(vi), cx+2, paneTopY+len(listLines), listInner, 2, zRow)
				listLines = append(listLines, r1, r2)
			}
		}
		for len(listLines) < paneInnerRows {
			listLines = append(listLines, "")
		}
		listLines = listLines[:paneInnerRows]
		listBox := lipgloss.NewStyle().
			Width(listW).
			Padding(0, 1).
			Border(lipgloss.RoundedBorder()).
			BorderForeground(p.line).
			Render(strings.Join(listLines, "\n"))

		// Right pane: live reading pane for the highlighted sample message.
		readLines := make([]string, 0, paneInnerRows)
		if len(visible) == 0 {
			readLines = append(readLines,
				"",
				p.strong.Render("Nothing left in Inbox"),
				"",
				p.quiet.Render("Press z to undo the last archive,"),
				p.quiet.Render("r to bring all four back, or Enter"),
				p.quiet.Render("to continue."),
			)
		} else {
			msg := m.onboarding.sandbox[visible[m.onboarding.sandboxCursor]]
			star := ""
			if msg.starred {
				star = "  " + brass.Render("★")
			}
			statusTag := ""
			if msg.unread {
				statusTag = p.accent.Render("● unread")
			} else {
				statusTag = p.quiet.Render("read")
			}
			readLines = append(readLines, p.strong.Render(m.clip(msg.subject, readInner-lipgloss.Width(star)))+star)
			fromLeft := p.sender.Render(msg.from) + p.quiet.Render(" · "+msg.when)
			gapMeta := max(1, readInner-lipgloss.Width(fromLeft)-lipgloss.Width(statusTag))
			readLines = append(readLines, fromLeft+strings.Repeat(" ", gapMeta)+statusTag)
			readLines = append(readLines, p.quiet.Render(strings.Repeat("─", readInner)))
			for _, ln := range strings.Split(m.wrap(msg.body, readInner), "\n") {
				if len(readLines) >= paneInnerRows-2 {
					break
				}
				readLines = append(readLines, p.normal.Render(ln))
			}
		}
		for len(readLines) < paneInnerRows-1 {
			readLines = append(readLines, "")
		}
		note := m.onboarding.sandboxNote
		noteStyle := p.accent
		if m.onboardingSandboxDone() {
			note = "✓ Got the hang of it. Hit Enter when ready."
			noteStyle = p.accent.Bold(true)
		} else if note == "" {
			note = "Try j/k, s, u, e, or click any row."
			noteStyle = p.quiet
		}
		readLines = append(readLines, noteStyle.Render(m.clip(note, readInner)))
		readBox := lipgloss.NewStyle().
			Width(readW).
			Padding(0, 1).
			Border(lipgloss.RoundedBorder()).
			BorderForeground(p.line).
			Render(strings.Join(readLines, "\n"))

		lRows := strings.Split(listBox, "\n")
		rRows := strings.Split(readBox, "\n")
		for i := range max(len(lRows), len(rRows)) {
			l, r := "", ""
			if i < len(lRows) {
				l = lRows[i]
			}
			if i < len(rRows) {
				r = rRows[i]
			}
			*rows = append(*rows, l+"  "+r)
		}
	} else {
		// Compact fallback for narrow/short terminals (60x18).
		if len(visible) == 0 {
			*rows = append(*rows,
				p.accent.Bold(true).Render("  All clear."),
				p.quiet.Render("  Hit z to undo, r to reset, or Enter to move on."),
			)
		} else {
			for vi, idx := range visible {
				msg := m.onboarding.sandbox[idx]
				selected := vi == m.onboarding.sandboxCursor
				prefix := "  "
				if selected {
					prefix = p.accent.Render("› ")
				}
				dot := "  "
				if msg.unread {
					dot = p.accent.Render("● ")
				}
				star := "  "
				if msg.starred {
					star = brass.Render("★ ")
				}
				sender := p.sender.Render(fmt.Sprintf("%-14s", m.clip(msg.from, 13)))
				subjW := max(8, w-22)
				subjStyle := p.normal
				if selected {
					subjStyle = p.strong
				}
				line := prefix + dot + star + sender + subjStyle.Render(m.clip(msg.subject, subjW))
				if selected {
					line = fillSurface(line, p.selectedBG, w)
				}
				zs.add("onboardSandbox:"+strconv.Itoa(vi), cx, cy+len(*rows), w, 1, zRow)
				*rows = append(*rows, line)
			}
		}
	}

	if !short {
		*rows = append(*rows, "")
	}
	// Clickable action strip for mouse users too.
	type actionBtn struct {
		id   string
		text string
	}
	btns := []actionBtn{
		{"onboardSandboxStar", p.accent.Render("[s]") + p.quiet.Render(" star")},
		{"onboardSandboxRead", p.accent.Render("[u]") + p.quiet.Render(" read")},
		{"onboardSandboxArchive", p.accent.Render("[e]") + p.quiet.Render(" archive")},
		{"onboardSandboxUndo", p.accent.Render("[z]") + p.quiet.Render(" undo")},
		{"onboardSandboxReset", p.accent.Render("[r]") + p.quiet.Render(" reset")},
	}
	yBtn := cy + len(*rows)
	xBtn := cx
	var btnParts []string
	for _, b := range btns {
		bw := lipgloss.Width(b.text)
		zs.add(b.id, xBtn, yBtn, bw, 1, zButton)
		xBtn += bw + 2
		btnParts = append(btnParts, b.text)
	}
	actionLine := strings.Join(btnParts, "  ")
	if m.onboardingSandboxDone() && (w < 68 || m.height < 24) {
		doneMsg := p.accent.Bold(true).Render("✓ Got the hang of it.")
		if lipgloss.Width(actionLine)+lipgloss.Width(doneMsg)+2 <= w {
			actionLine += strings.Repeat(" ", w-lipgloss.Width(actionLine)-lipgloss.Width(doneMsg)) + doneMsg
		}
	}
	*rows = append(*rows, actionLine)
}

func (m Model) renderOnboardingFinish(w int, short bool, cx, cy int, rows *[]string, zs *zones) {
	p := themeStyles()
	if m.onboarding.fromMail {
		*rows = append(*rows, p.strong.Render("All set"))
		*rows = append(*rows, p.accent.Render(m.clip(m.onboardingSummaryLine(), w)))
		if !short {
			*rows = append(*rows, "")
		}
		choices := m.onboardingFinishMailChoices()
		selected := max(0, min(m.onboarding.row, len(choices)-1))
		for i, c := range choices {
			m.appendOnboardingChoiceRow("onboardFinishMail:"+strconv.Itoa(i), c, i == selected, w, cx, cy, rows, zs)
		}
		if !short {
			*rows = append(*rows, "", p.quiet.Render(m.clip(choices[selected].detail, w)))
		}
		return
	}

	*rows = append(*rows, p.strong.Render("Connect an account"))
	*rows = append(*rows, p.quiet.Render("Selected: ")+p.accent.Render(m.clip(m.onboardingSummaryLine(), max(10, w-10))))
	if !short {
		*rows = append(*rows, "")
	}

	maxRows := len(onboardingProviders())
	if m.height < 22 {
		maxRows = max(4, m.height-11)
	}
	m.providerRows("onboardProvider", m.onboarding.providerRow, maxRows, w, cx, cy, rows, zs)
}

// providerRows draws the provider list, at most maxRows of it scrolled to
// keep the selected row in view, as rows of width w. Row i is the zone id:i.
func (m Model) providerRows(id string, selected, maxRows, w, cx, cy int, rows *[]string, zs *zones) {
	p := themeStyles()
	providers := onboardingProviders()
	selected = max(0, min(selected, len(providers)-1))
	start := max(0, selected-maxRows+1)
	end := min(len(providers), start+maxRows)
	for i := start; i < end; i++ {
		pr := providers[i]
		isSel := i == selected
		prefix, titleStyle := "  ", p.normal
		if isSel {
			prefix, titleStyle = "› ", p.strong
		}
		badge := ""
		if pr.id == "demo" {
			badge = "d"
		}
		detailW := max(0, w-28-len(badge))
		left := prefix + titleStyle.Render(fmt.Sprintf("%-22s", m.clip(pr.title, 21)))
		detail := ""
		if detailW > 8 {
			detail = p.quiet.Render(m.clip(pr.detail, detailW))
		}
		line := left + detail
		if badge != "" {
			line += strings.Repeat(" ", max(1, w-lipgloss.Width(line)-len(badge))) + p.accent.Render(badge)
		}
		if isSel {
			line = fillSurface(line, p.selectedBG, w)
		}
		zs.add(id+":"+strconv.Itoa(i), cx, cy+len(*rows), w, 1, zPopupRow)
		*rows = append(*rows, line)
	}
}

func (m Model) appendOnboardingChoiceRow(id string, c confirmOption, selected bool, w, cx, cy int, rows *[]string, zs *zones) {
	p := themeStyles()
	const keyCol = 6
	prefix, labelStyle := "  ", p.normal
	if selected {
		prefix, labelStyle = "› ", p.strong
	}
	label := labelStyle.Render(m.clip(c.title, w-keyCol-4))
	badge := strings.Repeat(" ", max(0, keyCol-lipgloss.Width(c.key))) + c.key
	line := prefix + label + strings.Repeat(" ", max(1, w-keyCol-lipgloss.Width(prefix+label))) + p.accent.Render(badge)
	if selected {
		line = fillSurface(line, p.selectedBG, w)
	}
	zs.add(id, cx, cy+len(*rows), w, 1, zPopupRow)
	*rows = append(*rows, line)
}

func (m Model) renderOnboardingFooter(w, cx, cy int, rows *[]string, zs *zones) {
	p := themeStyles()
	y := cy + len(*rows)

	left := ""
	if m.onboarding.step > 0 {
		left = p.quiet.Render("Bksp back")
		zs.add("onboardBack", cx, y, lipgloss.Width(left), 1, zButton)
	}

	nextLabel := "Next →"
	switch m.onboarding.step {
	case onboardingWelcome:
		nextLabel = "Start →"
	case onboardingFinish:
		if m.onboarding.fromMail {
			nextLabel = "Done →"
		} else {
			nextLabel = "Connect →"
		}
	}
	right := p.accent.Bold(true).Render(nextLabel)
	rightW := lipgloss.Width(right)
	zs.add("onboardNext", cx+max(0, w-rightW), y, rightW, 1, zButton)

	middle := ""
	switch m.onboarding.step {
	case onboardingLook, onboardingHands:
		middle = p.quiet.Render("↑/↓ row · ←/→ change · Enter next")
	case onboardingTryKeys:
		middle = p.quiet.Render("j/k move · s star · u read · e archive · z undo")
	case onboardingFinish:
		middle = p.quiet.Render("↑/↓ choose · Enter confirm")
	default:
		middle = p.quiet.Render("↑/↓ choose · Enter start · Esc skip")
	}

	*rows = append(*rows, spreadRow(w, left, middle, right))
}

// spreadRow puts left and right at the edges of a w-cell row and middle
// centred between them, dropping middle when the three do not fit.
func spreadRow(w int, left, middle, right string) string {
	leftW, midW, rightW := lipgloss.Width(left), lipgloss.Width(middle), lipgloss.Width(right)
	if leftW+midW+rightW+4 <= w {
		lGap := (w - leftW - midW - rightW) / 2
		rGap := w - leftW - lGap - midW - rightW
		return left + strings.Repeat(" ", max(1, lGap)) + middle + strings.Repeat(" ", max(1, rGap)) + right
	}
	return left + strings.Repeat(" ", max(1, w-leftW-rightW)) + right
}
