package ui

import (
	"fmt"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"poste/internal/mailbox"
)

func selectionMenu() menuSpec {
	return menuSpec{
		heading: func(m Model) string { return fmt.Sprintf("%d selected · Actions", len(m.batchSelection)) },
		items:   Model.selectionActions,
		choose: func(m *Model, item menuItem) tea.Cmd {
			m.menu = overlay{}
			return m.selectionAction(item.id)
		},
		hotkeys: true,
	}
}

func (m Model) selectionActions() []menuItem {
	detail := fmt.Sprintf("Applies to %d selected messages on this page", len(m.batchSelection))
	items := []menuItem{
		{"e", "SELECTION", "Archive", detail, "e"},
		{"star", "SELECTION", "Star", detail, "s"},
		{"unstar", "SELECTION", "Remove star", detail, ""},
		{"read", "SELECTION", "Mark read", detail, "u"},
		{"unread", "SELECTION", "Mark unread", detail, ""},
		{"#", "SELECTION", "Move to Trash", detail + " · asks for confirmation", "#"},
		{"m", "SELECTION", "Move to mailbox…", detail, "m"},
		{"l", "SELECTION", "Apply label…", detail, "l"},
		{"*", "SELECTION", "Toggle entire page", "Select or deselect this page", "*"},
		{"clear", "SELECTION", "Clear selection", "Return to reading", ""},
	}
	if m.isMicrosoft() {
		items = slices.DeleteFunc(items, func(item menuItem) bool { return item.id == "l" })
	}
	return items
}

func (m *Model) selectionAction(id string) tea.Cmd {
	m.mailRange = mailRange{}
	if len(m.batchSelection) == 0 {
		m.setStatus("Selection is empty", false)
		return nil
	}
	switch id {
	case "actions":
		m.openMenu(menuSelection)
		return nil
	case "clear":
		m.batchSelection = nil
		m.setStatus("Selection cleared", false)
		return nil
	case "read", "unread":
		return m.applyBatch(mailbox.Mutation{Kind: mailbox.MutationFlag, Flag: mailbox.FlagSeen, Value: id == "read"})
	case "star", "unstar":
		return m.applyBatch(mailbox.Mutation{Kind: mailbox.MutationFlag, Flag: mailbox.FlagStarred, Value: id == "star"})
	}
	return m.executeCommand(id)
}

func (m Model) selectionToolbarVisible() bool {
	return len(m.batchSelection) > 0 && !m.searching && m.confirm == confirmNone &&
		!m.readerFullscreen && !m.attachments.open
}

type selectionButton struct {
	id, text   string
	start, end int
}

// Share layout between rendering and hit testing; always keep the full menu
// entry visible, including at the minimum supported terminal width.
func (m Model) selectionButtons() []selectionButton {
	choices := []selectionButton{
		{id: "actions", text: "Enter Actions"},
		{id: "e", text: "e Archive"},
		{id: "star", text: "s Star"},
		{id: "read", text: "u Read"},
		{id: "#", text: "# Trash"},
		{id: "m", text: "m Move"},
		{id: "l", text: "l Label"},
		{id: "clear", text: "Esc Clear"},
	}
	x := 1
	var result []selectionButton
	for _, button := range choices {
		if button.id == "l" && m.isMicrosoft() {
			continue
		}
		button.start, button.end = x, x+lipgloss.Width(button.text)+2
		if button.end > m.width-1 {
			break
		}
		result = append(result, button)
		x = button.end + 1
	}
	return result
}

func (m Model) selectionFooter() string {
	p := themeStyles()
	hint := "Space toggle · V range · * page · Esc clear"
	if m.mailRange.active {
		hint = "↑/↓ extend · V keep · Esc clear"
	}
	status := fmt.Sprintf("%d selected · %s", len(m.batchSelection), hint)
	if pending := m.pendingNotice(); pending != "" {
		status = fmt.Sprintf("%d selected · %s", len(m.batchSelection), pending)
	}
	if m.busy || m.failure {
		status = fmt.Sprintf("%d selected · %s", len(m.batchSelection), m.status)
	}
	var buttons strings.Builder
	buttons.WriteString(" ")
	for _, button := range m.selectionButtons() {
		buttons.WriteString(lipgloss.NewStyle().Background(p.selectedBG).Foreground(p.sage).Bold(true).Render(" " + button.text + " "))
		buttons.WriteString(" ")
	}
	return readerDivider(m.width) + "\n" + fillSurface(p.label.Bold(true).Render(" "+m.clip(status, m.width-2)), p.barBG, m.width) +
		"\n" + fillSurface(buttons.String(), p.barBG, m.width)
}

func (m *Model) selectionToolbarMouse(v tea.MouseMsg) (tea.Cmd, bool) {
	if !m.selectionToolbarVisible() || v.Y != m.height-1 || v.Action != tea.MouseActionPress || v.Button != tea.MouseButtonLeft {
		return nil, false
	}
	for _, button := range m.selectionButtons() {
		if v.X >= button.start && v.X < button.end {
			return m.selectionAction(button.id), true
		}
	}
	return nil, true
}
