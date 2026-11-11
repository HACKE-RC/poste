package ui

import (
	"fmt"
	"poste/internal/mailbox"
	"strings"
)

type threadRow struct {
	text   string
	target int
	active bool
}

func (m Model) threadRows(width int, after bool) []threadRow {
	t := m.thread
	var rows []threadRow
	if !after {
		for _, line := range strings.Split(themeStyles().accent.Render(m.wrap(m.threadBanner(), width)), "\n") {
			rows = append(rows, threadRow{text: line, target: -1})
		}
		rows = append(rows, threadRow{target: -1})
	}
	for i, e := range t.entries {
		if (!after && i > t.active) || (after && i <= t.active) {
			continue
		}
		marker, style := "▸ ", themeStyles().quiet
		if i == t.active {
			marker, style = "▾ ", themeStyles().strong
		} else if t.links[t.active].Parent == i {
			style = themeStyles().accent
		}
		heading := fmt.Sprintf("%s#%d %s · %s", marker, i+1, oneLine(e.From), e.Date.Local().Format("Jan 2, 15:04"))
		rows = append(rows, threadRow{style.Render(m.clip(heading, width)), i, i == t.active})
		label, target := m.replyLabel(i), i
		link := t.links[i]
		if link.Parent >= 0 {
			target = link.Parent
		}
		relationStyle := themeStyles().quiet
		if i == t.active && link.Parent >= 0 {
			relationStyle = themeStyles().accent.Bold(true)
			label += " · P open"
		}
		for _, line := range strings.Split(m.wrap(label, max(1, width-2)), "\n") {
			rows = append(rows, threadRow{relationStyle.Render("  " + line), target, false})
		}
		if i == t.active {
			for _, child := range m.directReplies(i) {
				label := fmt.Sprintf("↪ Replied by #%d · %s", child+1, oneLine(t.entries[child].From))
				for _, line := range strings.Split(m.wrap(label, max(1, width-2)), "\n") {
					rows = append(rows, threadRow{themeStyles().accent.Render("  " + line), child, false})
				}
			}
		}
	}
	return rows
}
func (m Model) replyLabel(i int) string {
	link := m.thread.links[i]
	if link.Parent >= 0 {
		return fmt.Sprintf("↳ Reply to #%d · %s", link.Parent+1, oneLine(m.thread.entries[link.Parent].From))
	}
	if (link.State == mailbox.ReplySelf || link.State == mailbox.ReplyNone) && i == 0 && m.thread.before == 0 && len(m.thread.entries) >= m.thread.total {
		return "Conversation start"
	}
	switch link.State {
	case mailbox.ReplyNone:
		return "No reply linked"
	case mailbox.ReplyUnknown:
		return "Reply link not loaded"
	case mailbox.ReplyMultiple:
		return "Replies to multiple messages"
	case mailbox.ReplySelf:
		return "No earlier reply linked"
	case mailbox.ReplyMissing:
		if m.thread.before != 0 {
			return "Reply target not loaded · o load older"
		}
		return "Reply target unavailable"
	default:
		return "Reply relationship unavailable"
	}
}
func (m Model) directReplies(index int) []int {
	var replies []int
	for i, link := range m.thread.links {
		if link.Parent == index {
			replies = append(replies, i)
		}
	}
	return replies
}
func (m Model) replySummary(index int) string {
	label := m.replyLabel(index)
	count := len(m.directReplies(index))
	if count == 1 {
		label += " · 1 reply"
	} else if count > 1 {
		label += fmt.Sprintf(" · %d replies", count)
	}
	return label
}
func threadRowsText(rows []threadRow) string {
	lines := make([]string, len(rows))
	for i, row := range rows {
		lines[i] = row.text
	}
	return strings.Join(lines, "\n")
}
