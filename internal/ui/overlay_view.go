package ui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// menuLayout sizes a popup from its unfiltered contents, so typing a filter
// never resizes it. The view, mouse hit testing and row capacity share it.
type menuLayout struct {
	x, y, w, h int
	capacity   int      // list rows between the filter and the rule
	details    int      // lines reserved for the selected item's description
	keys       []string // rendered shortcut lines
}

func (m Model) menuLayout() menuLayout {
	w, maxH := min(88, m.width-8), min(30, m.height-4)
	if m.menu.kind == "providers" || m.menu.kind == "otp" {
		w = min(60, m.width-8)
	}
	all := m
	all.menu.filter.SetValue("")
	items := all.menuItems()
	details, rows := 0, len(items)
	groups := map[string]bool{}
	for _, item := range items {
		if item.detail != "" {
			details = max(details, min(2, strings.Count(m.wrap(item.detail, w), "\n")+1))
		}
		groups[item.group] = true
	}
	if m.menu.kind == "help" || m.menu.kind == "commands" {
		rows += len(groups)
	}
	// One quiet row separates the last item from the rule; short lists keep
	// room for "No matching items" while filtering.
	rows = max(4, rows+1)
	if strings.HasPrefix(m.menu.kind, "edit-") {
		rows = 0
	}
	keys := m.menuKeyLines(w)
	chrome := 4 + 1 + details + len(keys)
	if m.menuShowsStatus() {
		chrome++
	}
	h := min(maxH, chrome+rows)
	capacity := h - chrome
	if rows > 0 {
		capacity = max(2, capacity)
	}
	return menuLayout{(m.width - w - 4) / 2, (m.height - h - 2) / 2, w, h, capacity, details, keys}
}

func (m Model) menuGeometry() (int, int, int, int) {
	l := m.menuLayout()
	return l.x, l.y, l.w, l.h
}

type menuRow struct {
	item    int
	heading string
}

// View and mouse hit testing share the same visible row map.
func (m Model) menuRows(items []menuItem, capacity int) []menuRow {
	cursor := min(m.menu.cursor, max(0, len(items)-1))
	grouped := m.menu.kind == "help" || m.menu.kind == "commands"
	for start := 0; start <= cursor; start++ {
		var rows []menuRow
		group := ""
		visible := false
		for i := start; i < len(items); i++ {
			cost := 1
			if grouped && group != items[i].group {
				cost++
			}
			if len(rows)+cost > capacity {
				break
			}
			if cost == 2 {
				group = items[i].group
				rows = append(rows, menuRow{item: -1, heading: group})
			}
			rows = append(rows, menuRow{item: i})
			visible = visible || i == cursor
		}
		if visible || len(items) == 0 {
			return rows
		}
	}
	return nil
}

// menuKeys lists a popup's shortcuts: its own actions first, then
// navigation, then Esc. A hint without a key is a quiet note.
func (m Model) menuKeys() []keyHint {
	if hints := m.reminderMenuKeys(); hints != nil {
		return hints
	}
	if m.menu.editingNumber {
		return []keyHint{{"Enter", "save"}, {"Esc", "cancel"}}
	}
	if settingsSection(m.menu.kind) {
		items := m.menuItems()
		id := ""
		if len(items) > 0 {
			id = items[min(m.menu.cursor, len(items)-1)].id
		}
		action := keyHint{"Enter", "select"}
		if _, ok := m.numberSetting(id); ok {
			action = keyHint{"Enter", "edit"}
		} else if isCycleSetting(id) {
			action = keyHint{"Enter ←/→", "change"}
		}
		return []keyHint{action, {"↑/↓", "choose"}, {"Esc", "back"}}
	}
	switch m.menu.kind {
	case "otp":
		return []keyHint{{"Enter", "copy"}, {"↑/↓", "choose"}, {"Esc", "cancel"}}
	case "accounts":
		return []keyHint{{"Enter", "switch"}, {"+", "add"}, {"r", "rename"}, {"x", "remove"}, {"s", "signature"}, {"d", "default sender"}, {"R", "reconnect"}, {"Esc", "back"}}
	case "providers":
		return []keyHint{{"Enter", "continue"}, {"↑/↓", "choose"}, {"Esc", "back"}}
	case "drafts":
		return []keyHint{{"Enter", "edit draft"}, {"x", "delete"}, {"c", "keep conflicted copy"}, {"↑/↓", "select"}, {"Esc", "back"}}
	case "outbox":
		return []keyHint{{"Enter", "review"}, {"x", "delete"}, {"↑/↓", "select"}, {"Esc", "back"}}
	case "labels":
		return []keyHint{{"Enter", "apply"}, {"-", "remove"}, {"+", "create"}, {"r", "rename"}, {"x", "delete"}, {"/", "filter"}, {"Esc", "back"}}
	case "help":
		return []keyHint{{"↑/↓", "browse"}, {"/", "search"}, {"Esc", "close"}}
	case "commands":
		return []keyHint{{"Enter", "run"}, {"↑/↓", "choose"}, {"Esc", "close"}}
	case "composefiles":
		return []keyHint{{"Enter", "remove"}, {"↑/↓", "choose"}, {"Esc", "back"}}
	case "history":
		return []keyHint{{"Enter", "undo/cancel"}, {"r", "resolve reviewed operation"}, {"Esc", "back"}}
	}
	if strings.HasPrefix(m.menu.kind, "edit-") {
		return []keyHint{{"Enter", "save"}, {"Esc", "cancel"}}
	}
	return []keyHint{{"Enter", "select"}, {"↑/↓", "choose"}, {"/", "filter"}, {"Esc", "back"}}
}

// menuKeyLines renders shortcuts like the main footer. Lines break between
// hints, never inside one, and are balanced so no hint is left on its own.
func (m Model) menuKeyLines(w int) []string {
	p := themeStyles()
	var parts []string
	total := 0
	for _, hint := range m.menuKeys() {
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

// menuShowsStatus is false where running an item closes the popup, so a
// status line would only ever be empty.
func (m Model) menuShowsStatus() bool {
	return m.menu.kind != "help" && m.menu.kind != "commands" && m.menu.kind != "otp"
}

func (m Model) menuView() string {
	p := themeStyles()
	layout := m.menuLayout()
	w := layout.w
	title := map[string]string{"accounts": "Accounts", "settings": "Settings", "appearance": "Appearance", "reading": "Reading", "sync": "Sync & storage", "composing": "Composing", "help": "Keyboard guide", "commands": "Command palette", "remove": "Remove account", "delete-draft": "Delete draft", "edit-search": "Save search", "searches": "Saved searches", "edit-label": "Label name", "delete-label": "Delete label", "drafts": "Drafts", "outbox": "Outbox", "files": "Attach a file", "composefiles": "Attachments", "recipients": "Recipients", "history": "Recent actions", "move": "Move to mailbox", "labels": "Labels", "edit-name": "Account name", "edit-signature": "Signature"}[m.menu.kind]
	items := m.menuItems()
	for _, section := range settingsSections {
		if section.id == m.menu.kind {
			title = section.title
		}
	}
	if m.menu.kind == "edit-notify-hours" {
		title = "Quiet hours · local time"
	}
	if heading := m.reminderMenuTitle(); heading != "" {
		title = heading
	}
	if m.menu.kind == "providers" {
		title = "Add account"
	}
	if m.menu.kind == "otp" {
		title = "Copy OTP"
	}
	if m.menu.kind == "selection" {
		title = fmt.Sprintf("%d selected · Actions", len(m.batchSelection))
	}
	cursor := min(m.menu.cursor, max(0, len(items)-1))
	count := fmt.Sprintf("%d / %d", min(cursor+1, len(items)), len(items))
	if m.menu.kind == "commands" {
		noun := "actions"
		if len(items) == 1 {
			noun = "action"
		}
		count = fmt.Sprintf("%d %s", len(items), noun)
		if m.menu.filter.Value() != "" {
			noun = "matches"
			if len(items) == 1 {
				noun = "match"
			}
			count = fmt.Sprintf("%d %s", len(items), noun)
		}
	}
	if strings.HasPrefix(m.menu.kind, "edit-") {
		count = ""
	}
	header := p.accent.Bold(true).Render(m.clip(title, w-12))
	header += strings.Repeat(" ", max(1, w-lipgloss.Width(header)-len(count))) + p.quiet.Render(count)
	input := m.menu.filter
	input.Width = w - 2
	context := ""
	if m.menu.kind == "providers" {
		context = p.quiet.Render("Choose your email provider")
	}
	if m.menu.kind == "otp" {
		context = p.quiet.Render("Choose the code to copy")
	}
	if m.menu.kind == "accounts" {
		context = p.accent.Render("● ") + p.strong.Render(m.clip(m.accountAddressLabel(), max(1, w-2)))
	}
	if m.menu.kind == "commands" {
		context = p.label.Bold(true).Render(m.commandContextLabel())
	}
	if text := m.reminderMenuContext(); text != "" {
		context = p.quiet.Render(m.clip(text, w))
	}
	rows := []string{header, context, m.inputView(input, false), ""}
	values := make([]string, len(items))
	valueWidth := 10
	for i, item := range items {
		value := item.key
		if m.menu.editingNumber && item.id == m.menu.target {
			numberInput := m.menu.numberInput
			numberInput.Width = max(1, max(len(numberInput.Value()), len(numberInput.Placeholder)))
			value = numberInput.View()
			if spec, ok := m.numberSetting(item.id); ok && spec.unit != "" {
				value += p.quiet.Render(" " + spec.unit)
			}
		}
		values[i] = value
		valueWidth = max(valueWidth, lipgloss.Width(value))
	}
	valueWidth = min(valueWidth, max(10, w/2))
	visible := m.menuRows(items, layout.capacity)
	for _, r := range visible {
		if r.item < 0 {
			rows = append(rows, p.label.Bold(true).Render(r.heading))
			continue
		}
		item := items[r.item]
		prefix := "  "
		if r.item == cursor {
			prefix = "› "
		}
		value := m.clip(values[r.item], valueWidth)
		label := p.normal.Render(m.clip(item.title, w-valueWidth-4))
		if r.item == cursor {
			label = p.strong.Render(m.clip(item.title, w-valueWidth-4))
		}
		value += strings.Repeat(" ", max(0, valueWidth-lipgloss.Width(value)))
		line := prefix + label + strings.Repeat(" ", max(1, w-valueWidth-lipgloss.Width(prefix+label))) + p.accent.Render(value)
		if r.item == cursor {
			line = fillSurface(line, p.selectedBG, w)
		}
		rows = append(rows, line)
	}
	if len(items) == 0 && !strings.HasPrefix(m.menu.kind, "edit-") {
		rows = append(rows, p.quiet.Render("No matching items"))
	}
	for len(rows) < 4+layout.capacity {
		rows = append(rows, "")
	}
	rows = append(rows, p.quiet.Render(strings.Repeat("─", w)))
	// Below the rule, each line has one job: what the highlighted row does,
	// what the last action in this popup did, and which keys apply.
	detail := ""
	if len(items) > 0 {
		detail = items[cursor].detail
	}
	var details []string
	if detail != "" {
		details = strings.Split(m.wrap(detail, w), "\n")
	}
	for i := range layout.details {
		line := ""
		if i < len(details) {
			line = details[i]
			if i == layout.details-1 {
				line = strings.Join(details[i:], " ")
			}
		}
		rows = append(rows, p.normal.Render(m.clip(line, w)))
	}
	if m.menuShowsStatus() {
		status, statusStyle := "", p.accent
		if m.statusSeq != m.menu.statusSeq {
			status = m.status
		}
		if m.failure {
			statusStyle = p.warning
		}
		rows = append(rows, statusStyle.Render(m.clip(status, w)))
	}
	rows = append(rows, layout.keys...)
	card := lipgloss.NewStyle().Width(w+2).Height(layout.h).Padding(0, 1).Border(lipgloss.RoundedBorder()).BorderForeground(p.line).Render(strings.Join(rows, "\n"))
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, card)
}

func (m *Model) menuMouse(v tea.MouseMsg) tea.Cmd {
	if v.Button == tea.MouseButtonWheelDown {
		return m.menuKey(tea.KeyMsg{Type: tea.KeyDown})
	}
	if v.Button == tea.MouseButtonWheelUp {
		return m.menuKey(tea.KeyMsg{Type: tea.KeyUp})
	}
	if v.Action != tea.MouseActionPress || v.Button != tea.MouseButtonLeft {
		return nil
	}
	layout := m.menuLayout()
	x, y, w := layout.x, layout.y, layout.w
	rows := m.menuRows(m.menuItems(), layout.capacity)
	row := v.Y - y - 5
	if v.X > x && v.X < x+w+3 && row >= 0 && row < len(rows) && rows[row].item >= 0 {
		m.menu.cursor = rows[row].item
		return m.chooseMenu()
	}
	return nil
}
