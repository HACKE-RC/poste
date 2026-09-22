package ui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func (m Model) menuGeometry() (int, int, int, int) {
	w, h := min(88, m.width-8), min(30, m.height-4)
	if m.menu.kind == "providers" {
		w, h = min(60, m.width-8), min(14, m.height-4)
	}
	if m.menu.kind == "otp" {
		w, h = min(60, m.width-8), min(20, m.height-4, max(11, len(m.menu.otpCodes)+9))
	}
	return (m.width - w - 4) / 2, (m.height - h - 2) / 2, w, h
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

func (m Model) menuHints() []string {
	if hints := m.reminderMenuHints(); hints != nil {
		return hints
	}
	if m.menu.editingNumber {
		return []string{"Type a number · Enter save · Esc cancel"}
	}
	switch m.menu.kind {
	case "otp":
		return []string{"↑/↓ choose · Enter copy · Esc cancel"}
	case "accounts":
		return []string{"Enter switch · + add · r rename · x remove", "s signature · d default sender · R reconnect"}
	case "providers":
		return []string{"↑/↓ choose · Enter continue · Esc back"}
	case "drafts":
		return []string{"↑/↓ select · Enter edit draft · x delete", "c keep conflicted copy · Esc back"}
	case "outbox":
		return []string{"↑/↓ select · Enter review · x delete · Esc back"}
	case "labels":
		return []string{"Enter apply · - remove · + create", "r rename · x delete · / filter · Esc back"}
	case "help":
		return []string{"↑/↓ browse · / search · Esc close"}
	case "commands":
		return []string{"Type to filter · ↑/↓ choose · Enter run · Esc close"}
	case "history":
		return []string{"Enter undo/cancel · r resolve reviewed operation · Esc back"}
	case "appearance", "reading", "sync", "composing":
		items := m.menuItems()
		if len(items) > 0 && isCycleSetting(items[min(m.menu.cursor, len(items)-1)].id) {
			return []string{"←/→ or Enter cycles · ↑/↓ choose · Esc back"}
		}
		return []string{"Enter edits or opens · ↑/↓ choose · Esc back"}
	}
	if strings.HasPrefix(m.menu.kind, "edit-") {
		return []string{"Enter saves · Esc cancels"}
	}
	return []string{"↑/↓ choose · / filter · Enter select · Esc back"}
}

func (m Model) menuCapacity(h int) int { return max(2, h-8-len(m.menuHints())) }

func (m Model) menuView() string {
	p := themeStyles()
	_, _, w, h := m.menuGeometry()
	title := map[string]string{"accounts": "Accounts", "settings": "Settings", "appearance": "Appearance", "reading": "Reading", "sync": "Sync & storage", "composing": "Composing", "help": "Keyboard guide", "commands": "Command palette", "remove": "Remove account", "delete-draft": "Delete draft", "edit-search": "Save search", "searches": "Saved searches", "edit-label": "Label name", "delete-label": "Delete label", "drafts": "Drafts", "outbox": "Outbox", "files": "Attach a file", "composefiles": "Attachments · Enter removes", "recipients": "Recipients", "history": "Recent actions", "move": "Move to mailbox", "labels": "Labels", "edit-name": "Account name", "edit-signature": "Signature"}[m.menu.kind]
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
	visible := m.menuRows(items, m.menuCapacity(h))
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
	for len(rows) < 4+m.menuCapacity(h) {
		rows = append(rows, "")
	}
	rows = append(rows, p.quiet.Render(strings.Repeat("─", w)))
	detail := ""
	if len(items) > 0 {
		detail = items[cursor].detail
	}
	// Selected descriptions have a dedicated two-line area instead of repeating
	// boilerplate beneath every action. Keep both hints and values on small screens.
	details := strings.Split(m.wrap(detail, w), "\n")
	for i := 0; i < 2; i++ {
		line := ""
		if i < len(details) {
			line = m.clip(details[i], w)
		}
		rows = append(rows, p.normal.Render(line))
	}
	for _, hint := range m.menuHints() {
		rows = append(rows, p.quiet.Render(m.clip(hint, w)))
	}
	status := ""
	if m.menu.kind != "help" && m.menu.kind != "commands" && m.menu.kind != "otp" {
		status = m.status
	}
	rows = append(rows, p.quiet.Render(m.clip(status, w)))
	card := lipgloss.NewStyle().Width(w+2).Height(h).Padding(0, 1).Border(lipgloss.RoundedBorder()).BorderForeground(p.line).Render(strings.Join(rows, "\n"))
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
	x, y, w, h := m.menuGeometry()
	rows := m.menuRows(m.menuItems(), m.menuCapacity(h))
	row := v.Y - y - 5
	if v.X > x && v.X < x+w+3 && row >= 0 && row < len(rows) && rows[row].item >= 0 {
		m.menu.cursor = rows[row].item
		return m.chooseMenu()
	}
	return nil
}
