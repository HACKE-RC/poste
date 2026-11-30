package ui

import (
	"fmt"
	"strings"

	"github.com/hacke-rc/poste/internal/mailbox"

	"charm.land/lipgloss/v2"
)

// composeBottom is what follows the message body: the Files and Quote rows
// when there is a file or an original, the status, and under a rule the
// footer. A question asked about the message has a popup of its own, so the
// composer behind it never repeats it.
func (m Model) composeBottom(width int) string {
	bottom, _ := m.composeBottomZones(width)
	return bottom
}

// composeBottomZones is composeBottom and its clickable rows, from its
// first row.
func (m Model) composeBottomZones(width int) (string, zones) {
	p := themeStyles()
	var rows []string
	var zs zones
	if len(m.draftFiles) > 0 {
		zs.add("composeFiles", 0, len(rows), width, 1, zButton)
		rows = append(rows, m.composeFilesRow(width))
	}
	if row := m.composeQuoteRow(width); row != "" {
		zs.add("composeQuote", 0, len(rows), width, 1, zButton)
		rows = append(rows, row)
	}
	rows = append(rows, m.composeStatus(width))
	rows = append(rows, lipgloss.NewStyle().Foreground(p.line).Render(strings.Repeat("─", width)))
	footer, footerZones := m.composeFooter(width)
	zs.place(0, strings.Count(strings.Join(rows, "\n"), "\n")+1, footerZones)
	rows = append(rows, footer)
	return strings.Join(rows, "\n"), zs
}

// composeStatus is what the composer last did or what went wrong. Its line
// stays when empty, so a message arriving never moves the body.
func (m Model) composeStatus(width int) string {
	p := themeStyles()
	status, style := m.status, p.quiet
	if m.failure {
		style = p.warning
	}
	if m.busy {
		status = m.spin.View() + " " + status
	}
	if indicator := m.dictationIndicator(); indicator != "" {
		status, style = indicator, p.accent
	}
	return style.Render(m.wrap(status, width))
}

// composeFooter is the composer's last row, as a setup card ends: the way
// out on the left, the keys in the middle and the Send button on the right.
// The button names only its action; its key leads the hints. When the
// middle does not fit, hints give way from the end, keeping the send key
// and, while there is room, ^K, which lists the rest.
func (m Model) composeFooter(width int) (string, zones) {
	p := themeStyles()
	out, hints, action := m.composeFooterKeys()
	left := p.quiet.Render(out.key + " " + out.action)
	right := ""
	if action != "" {
		right = p.accent.Bold(true).Render(action + " →")
	}
	middle := ""
	for len(hints) > 0 {
		parts := make([]string, len(hints))
		for i, h := range hints {
			parts[i] = h.key + " " + h.action
		}
		middle = p.quiet.Render(strings.Join(parts, " · "))
		if lipgloss.Width(left)+lipgloss.Width(middle)+lipgloss.Width(right)+4 <= width {
			break
		}
		middle = ""
		switch {
		case len(hints) > 2:
			hints = append(hints[:len(hints)-2:len(hints)-2], hints[len(hints)-1])
		case len(hints) == 2:
			hints = hints[:1]
		default:
			hints = nil
		}
	}
	var zs zones
	zs.add("composeClose", 0, 0, lipgloss.Width(left), 1, zButton)
	if right != "" {
		zs.add("composeSend", width-lipgloss.Width(right), 0, lipgloss.Width(right), 1, zButton)
	}
	return spreadRow(width, left, middle, right), zs
}

// composeFooterKeys are the footer's way out, its hints, most useful first,
// and the button's action. Vim editing keys and the rarer composer actions
// stay in help and the ^K list; dictation shows only its own keys.
func (m Model) composeFooterKeys() (out keyHint, hints []keyHint, action string) {
	if m.spaceHold != nil {
		return keyHint{"Esc", "cancel"}, []keyHint{{"release Space", "dictate"}}, ""
	}
	if m.dictation != nil && !m.dictationClosing {
		if m.dictationPhase == dictationRecording {
			return keyHint{"Esc", "cancel"}, []keyHint{{"Alt+D", "transcribe"}}, ""
		}
		return keyHint{"Esc", "cancel"}, nil, ""
	}
	out = keyHint{"Esc", "close"}
	if m.prefs.VimBindings {
		out.key = "^C"
	}
	send := keyHint{"^X", "send"}
	if m.fullKeys {
		send.key = "Shift+Enter"
	}
	return out, []keyHint{send, {"^S", "save"}, {"^O", "attach"}, {"^K", "more"}}, "Send"
}

func (m Model) composePadding() int {
	if m.height < 26 {
		return 0
	}
	return 1
}

// composeHeaderRows counts the card's rows above the body: the title and
// the gap under it, From, To, Cc and Bcc while they show, Subject, the gap
// above the rule on all but the shortest terminals, and the rule.
func (m Model) composeHeaderRows() int {
	rows := 6
	if m.composeCopiesShown() {
		rows += 2
	}
	if m.height >= 22 {
		rows++
	}
	return rows
}

func (m Model) composeBodyHeight(bottom string) int {
	return max(1, m.height-m.composeHeaderRows()-m.composeSuggestionRows()-lipgloss.Height(bottom)-3-2*m.composePadding())
}

func (m Model) composeMode() string {
	if !m.prefs.VimBindings {
		return ""
	}
	switch {
	case m.vim.visual == "v":
		return "VISUAL"
	case m.vim.visual == "V":
		return "VISUAL LINE"
	case m.vim.normal:
		return "NORMAL"
	}
	return "INSERT"
}

// composeFilesRow, under the body of a message with files, lists them with
// their sizes and the total against the provider's limit. It lines up with
// the header's 8-cell labels.
func (m Model) composeFilesRow(width int) string {
	p := themeStyles()
	label := p.quiet.Render("Files   ")
	total := 0
	for _, a := range m.draftFiles {
		total += len(a.Data)
	}
	limits := mailbox.AttachmentLimitsFor(m.service)
	totalStyle := p.quiet
	if int64(total) > limits.TotalBytes*9/10 {
		totalStyle = p.warning
	}
	summary := fmt.Sprintf("  %s · %s of %s · ^D manage", fmt.Sprintf("%d file%s", len(m.draftFiles), plural(len(m.draftFiles))), sizeText(total), sizeText(int(limits.TotalBytes)))
	names := make([]string, len(m.draftFiles))
	for i, a := range m.draftFiles {
		names[i] = p.link.Render(m.privateText(oneLine(a.Name))) + p.quiet.Render(" "+sizeText(len(a.Data)))
	}
	// Whole names while they fit, then a count of the rest.
	room := width - 8 - lipgloss.Width(summary)
	list := ""
	for i, name := range names {
		next := list
		if i > 0 {
			next += p.quiet.Render(" · ")
		}
		next += name
		rest := ""
		if i < len(names)-1 {
			rest = fmt.Sprintf(" · +%d more", len(names)-1-i)
		}
		if lipgloss.Width(next+rest) > room {
			if list == "" {
				list = clip(name, room)
			} else {
				list += p.quiet.Render(fmt.Sprintf(" · +%d more", len(names)-i))
			}
			break
		}
		list = next
	}
	list += strings.Repeat(" ", max(0, room-lipgloss.Width(list)))
	return label + list + totalStyle.Render(summary)
}

// sizeText is a file size the way people read one.
func sizeText(n int) string {
	switch {
	case n < 1000:
		return fmt.Sprintf("%d B", n)
	case n < 1000*1024:
		return fmt.Sprintf("%d KB", (n+1023)/1024)
	}
	return strings.TrimSuffix(fmt.Sprintf("%.1f", float64(n)/(1<<20)), ".0") + " MB"
}
