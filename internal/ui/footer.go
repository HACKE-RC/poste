package ui

import (
	"fmt"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type keyHint struct{ key, action string }
type hintGroup struct {
	name string
	keys []keyHint
}

// Groups are shown in priority order. The first group that does not fit keeps
// its leading hints that do, so each group's most important keys (such as
// delete) stay visible; keys are never cut in half. The status, current
// context, and action row keep their own positions.
func (m Model) footerView() string {
	if m.selectionToolbarVisible() {
		return m.selectionFooter()
	}
	p := themeStyles()
	mode, status := "", m.status
	color := p.sage
	groups := []hintGroup{
		{"MOVE", []keyHint{{"j/k", "move"}, {"V", "select"}, {"^N/^P", "page"}}},
		{"MAIL", []keyHint{{"#", "trash"}, {"e", "archive"}, {"r", "reply"}, {"a", "files"}, {"t", "thread"}}},
		{"FIND", []keyHint{{"/", "search"}, {"b", "folders"}, {"^B", "panel"}}},
	}
	if m.focus == paneReader {
		groups[0] = hintGroup{"READ", []keyHint{{"j/k", "scroll"}, {"[/]", "message"}}}
		groups[2] = hintGroup{"TEXT", []keyHint{{"/", "find"}, {"drag", "copy"}, {"click", "link"}}}
	}
	if m.thread.open {
		mode = "THREAD"
		groups[0] = hintGroup{"READ", []keyHint{{"{/}", "reply"}, {"P", "parent"}}}
		groups[1] = hintGroup{"MAIL", []keyHint{{"r", "reply"}, {"a", "files"}, {"t", "close"}}}
		groups[2] = hintGroup{"HISTORY", []keyHint{{"v", "quotes"}, {"o", "older"}}}
	}
	if l := m.visibleLetter(); l != nil && l.HTML != "" {
		groups[1].keys = append(groups[1].keys, keyHint{"H", "HTML"})
	}
	if m.folder < len(m.folders) && m.folders[m.folder].Role != "inbox" && !m.thread.open {
		// Archive only works in Inbox; don't advertise it elsewhere.
		for i := range groups {
			groups[i].keys = slices.DeleteFunc(groups[i].keys, func(h keyHint) bool { return h.key == "e" && h.action == "archive" })
		}
	}
	if m.html.original {
		mode = "HTML"
		groups[0] = hintGroup{"READ", []keyHint{{"j/k", "scroll"}, {"H", "text"}}}
	}
	if n := len(m.batchSelection); n > 0 {
		mode, status = "SELECT", fmt.Sprintf("%d messages selected", n)
		groups = []hintGroup{
			{"SELECT", []keyHint{{"Space", "toggle"}, {"*", "page"}, {"Esc", "clear"}}},
			{"MAIL", []keyHint{{"e", "archive"}, {"u", "read"}, {"#", "trash"}}},
			{"ORGANIZE", []keyHint{{"m", "move"}, {"l", "label"}, {"z", "undo"}}},
		}
		if m.failure {
			status = m.status
		}
		if m.mailRange.active {
			mode = "RANGE"
			groups[0] = hintGroup{"RANGE", []keyHint{{"j/k", "extend"}, {"V", "keep"}, {"Esc", "clear"}}}
		}
	}
	if m.busy {
		status = m.spin.View() + " " + status
	}
	quietSync := m.syncing && !m.restoring && len(m.messages) > 0
	if m.syncing {
		if m.restoring {
			status = m.spin.View() + " Connecting to Gmail"
			if m.isMicrosoft() {
				status = m.spin.View() + " Connecting to Outlook"
			}
		} else if !quietSync {
			status = fmt.Sprintf("Loading page %d…", m.pageIndex+1)
		}
	}
	if m.thread.loading {
		status = m.spin.View() + " Loading conversation…"
	}
	if m.html.loading && !m.attachments.open {
		status = m.spin.View() + " Rendering HTML"
	}
	if m.failure {
		color = lipgloss.Color(p.theme.Colors[8])
	}
	if m.attachments.open && (m.attachmentSidebarWidth() == 0 || m.attachments.focused) {
		mode = "FILES"
		groups = []hintGroup{
			{"FILE", []keyHint{{"j/k", "select"}, {"[/]", "file"}}},
			{"VIEW", []keyHint{{"Tab", "scroll"}, {"n/p", "PDF page"}}},
			{"SAVE", []keyHint{{"D", "save"}, {"Esc", "back"}}},
		}
		if m.attachments.previewFocus {
			groups[0].keys[0].action = "scroll"
			groups[1].keys[0].action = "select"
		}
	}
	if m.selection.active && m.selection.dragged {
		status = "Release to copy selected text"
	}
	if m.readerFullscreen {
		mode = "FULL"
		viewKeys := []keyHint{{"F", "split"}, {"Esc", "back"}}
		if !m.attachments.open {
			viewKeys = append(viewKeys, keyHint{"R", "refresh"})
		}
		groups = append([]hintGroup{{"VIEW", viewKeys}}, groups...)
	} else if !m.attachments.open {
		groups[0].keys = append(groups[0].keys, keyHint{"R", "refresh"}, keyHint{"F", "expand"})
	}
	if m.canEditDraft() && !m.attachments.open {
		mode = "DRAFT"
		// Draft rows are deleted as drafts; the DRAFT group owns that key.
		for i := range groups {
			groups[i].keys = slices.DeleteFunc(groups[i].keys, func(h keyHint) bool { return h.key == "#" })
		}
		groups = append([]hintGroup{{"DRAFT", []keyHint{{"Enter", "edit draft"}, {"x", "delete"}, {"d", "all drafts"}}}}, groups...)
	}
	if m.query != "" && m.visibleLetter() != nil && !m.attachments.open && !m.searching {
		groups = append([]hintGroup{{"MATCH", []keyHint{{"n/N", "matches"}, {"^N/^P", "page"}}}}, groups...)
	}
	if m.searching {
		groups = []hintGroup{{"SEARCH", []keyHint{{"↑/↓", "choose"}, {"Tab", "complete"}, {"Enter", "search"}, {"Esc", "cancel"}}}}
	}
	if m.readerFind.editing {
		mode, status = "FIND", m.readerFindNotice()
		groups = []hintGroup{{"FIND", []keyHint{{"Enter", "done"}, {"Esc", "clear"}}}}
	} else if m.readerFind.query != "" {
		mode, status = "FIND", m.readerFindNotice()
		groups = []hintGroup{{"FIND", []keyHint{{"n/N", "matches"}, {"/", "edit"}, {"Esc", "clear"}, {"^N/^P", "page"}}}}
	}
	if m.confirm == confirmTrash {
		mode, status, color = "TRASH", "Move this message to Trash?", lipgloss.Color(p.theme.Colors[8])
		if len(m.batchSelection) > 0 {
			status = fmt.Sprintf("Move %d selected messages to Trash?", len(m.batchSelection))
		}
		groups = []hintGroup{{"CONFIRM", []keyHint{{"y/Enter", "move"}, {"Esc", "cancel"}}}}
	}
	if pending := m.pendingNotice(); pending != "" && m.confirm == confirmNone {
		status = pending
	}
	if indicator := m.dictationIndicator(); indicator != "" {
		status, color = indicator, p.sage
		if m.dictation != nil {
			mode = "DICTATION"
			keys := []keyHint{{"Esc", "cancel"}}
			if m.dictationPhase == dictationRecording {
				keys = append([]keyHint{{"Alt+D", "transcribe"}}, keys...)
			}
			groups = []hintGroup{{"DICTATION", keys}}
		}
	}
	if status == "" && !m.savingMail() {
		status = "Ready"
	}
	bar := lipgloss.NewStyle().Background(p.barBG).Foreground(p.secondary)
	badge := ""
	if mode != "" {
		badge = lipgloss.NewStyle().Background(color).Foreground(p.ink).Bold(true).Render(" " + mode + " ")
	}
	context := fmt.Sprintf("%d/%d", m.pageIndex+1, max(1, (m.total+pageSize-1)/pageSize))
	if m.width >= 100 {
		context = p.theme.Name + "  │  Page " + context
	}
	if m.demo {
		context = "Demo · " + context
	}
	if summary := m.reminderSummary(); summary != "" && m.width >= 100 {
		context = summary + " · " + context
	}
	right := bar.Foreground(p.labelColor).Render(" " + context + " ")
	if quietSync {
		right = bar.Foreground(p.sage).Render(" ↻ ") + right
	}
	if m.savingMail() {
		right = bar.Foreground(p.sage).Render(" "+m.saveProgressBar()+" ") + right
	}
	room := max(0, m.width-lipgloss.Width(badge)-lipgloss.Width(right)-2)
	statusStyle := bar
	if m.failure || m.confirm == confirmTrash {
		statusStyle = bar.Foreground(color)
	}
	left := badge + statusStyle.Render(" "+m.clip(status, room))
	statusRow := left + strings.Repeat(" ", max(0, m.width-lipgloss.Width(left)-lipgloss.Width(right))) + right
	settings := m.renderHints(hintGroup{"", []keyHint{{"^K", "commands"}}})
	if m.width >= 80 {
		settings = m.renderHints(hintGroup{"", []keyHint{{",", "settings"}, {"^K", "commands"}}})
	}
	if m.width >= 100 {
		settings = m.renderHints(hintGroup{"", []keyHint{{",", "settings"}, {"^K", "commands"}, {"q", "quit"}}})
	}
	if m.searching || m.confirm != confirmNone || m.attachments.open {
		settings = ""
	}
	var actions string
	fits := func(piece string) bool {
		sep := ""
		if actions != "" {
			sep = p.quiet.Render("  │  ")
		}
		return lipgloss.Width(actions+sep+piece)+lipgloss.Width(settings)+5 <= m.width
	}
	add := func(piece string) {
		if actions != "" {
			actions += p.quiet.Render("  │  ")
		}
		actions += piece
	}
	for _, group := range groups {
		if piece := m.renderHints(group); fits(piece) {
			add(piece)
			continue
		}
	trim:
		for n := len(group.keys) - 1; n > 0; n-- {
			// A trimmed group gives up its label before its first keys.
			for _, name := range []string{group.name, ""} {
				if piece := m.renderHints(hintGroup{name, group.keys[:n]}); fits(piece) {
					add(piece)
					break trim
				}
			}
		}
		break
	}
	shortcuts := " " + actions + strings.Repeat(" ", max(1, m.width-lipgloss.Width(actions)-lipgloss.Width(settings)-2)) + settings + " "
	return readerDivider(m.width) + "\n" + fillSurface(statusRow, p.barBG, m.width) + "\n" + shortcuts
}

func (m Model) savingMail() bool {
	return len(m.pendingFlagValues) > 0 || len(m.pendingMoves) > 0
}

func (m Model) saveProgressBar() string {
	position := m.saveProgressFrame
	if position > 7 {
		position = 14 - position
	}
	return strings.Repeat("─", position) + "━━━" + strings.Repeat("─", 7-position)
}

func (m Model) renderHints(group hintGroup) string {
	p := themeStyles()
	var parts []string
	if group.name != "" && m.width >= 100 {
		parts = append(parts, p.label.Bold(true).Render(group.name))
	}
	for _, hint := range group.keys {
		if m.width < 80 && group.name == "MOVE" && hint.key == "^N/^P" {
			continue
		}
		if m.width < 80 && hint.action == "message" {
			hint.action = "msg"
		}
		parts = append(parts, p.accent.Bold(true).Render(hint.key)+" "+p.normal.Render(hint.action))
	}
	gap := "  "
	if m.width < 80 {
		gap = " "
	}
	return strings.Join(parts, gap)
}

// keyLines renders shortcuts for popups and the composer like the main
// footer. Lines break between hints, never inside one, and are balanced so no
// hint is left on its own.
func (m Model) keyLines(hints []keyHint, w int) []string {
	p := themeStyles()
	var parts []string
	total := 0
	for _, hint := range hints {
		part := p.quiet.Render(hint.action)
		if hint.key != "" {
			part = p.accent.Bold(true).Render(hint.key) + " " + part
		}
		parts = append(parts, part)
		total += lipgloss.Width(part) + 2
	}
	flow := func(limit int) []string {
		var lines []string
		line := ""
		for _, part := range parts {
			if line != "" && lipgloss.Width(line)+2+lipgloss.Width(part) > limit {
				lines, line = append(lines, line), ""
			}
			if line != "" {
				line += "  "
			}
			line += part
		}
		if line != "" {
			lines = append(lines, line)
		}
		return lines
	}
	lines := flow(w)
	for limit := total / max(1, len(lines)); limit < w; limit++ {
		if balanced := flow(limit); len(balanced) <= len(lines) {
			return balanced
		}
	}
	return lines
}

// footerHit reports a left click on label in a footer row, counted up from the
// bottom row (0). The target comes from the rendered footer, so a hint dropped
// for lack of room never leaves an invisible button behind.
func (m Model) footerHit(v tea.MouseMsg, fromBottom int, label string) bool {
	if v.Y != m.height-1-fromBottom || v.Button != tea.MouseButtonLeft || v.Action != tea.MouseActionPress {
		return false
	}
	rows := strings.Split(m.footerView(), "\n")
	if fromBottom >= len(rows) {
		return false
	}
	row := ansi.Strip(rows[len(rows)-1-fromBottom])
	at := strings.Index(row, label)
	if at < 0 {
		return false
	}
	start := ansi.StringWidth(row[:at])
	return v.X >= start && v.X < start+ansi.StringWidth(label)
}
