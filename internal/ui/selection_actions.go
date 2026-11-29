package ui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/hacke-rc/poste/internal/mailbox"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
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
	if !m.hasLabels() {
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
	x := len(fmt.Sprintf(" %d selected ", len(m.batchSelection)))
	var result []selectionButton
	for _, button := range choices {
		if button.id == "l" && !m.hasLabels() {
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
	count := fmt.Sprintf(" %d selected ", len(m.batchSelection))
	status := ""
	if pending := m.pendingNotice(); pending != "" {
		status = pending
	}
	if m.busy || m.failure && m.statusShown() {
		status = m.status
	}
	line := p.label.Bold(true).Render(count)
	if status != "" {
		// Work in progress and failures take the buttons' place.
		line += p.quiet.Render("· ")
		count += "· "
		status = m.clip(status, max(0, m.width-lipgloss.Width(count)-2))
		if at := strings.Index(ansi.Strip(status), sendNowLabel); at >= 0 {
			m.zone("sendNow", lipgloss.Width(count)+ansi.StringWidth(ansi.Strip(status)[:at]), 0, ansi.StringWidth(sendNowLabel), 1, zButton)
		}
		style := p.normal
		if m.failure {
			style = p.warning
		}
		return fillSurface(line+style.Render(status), p.barBG, m.width)
	}
	for _, button := range m.selectionButtons() {
		m.zone("selection:"+button.id, button.start, 0, button.end-button.start, 1, zButton)
		line += lipgloss.NewStyle().Background(p.selectedBG).Foreground(p.sage).Bold(true).Render(" "+button.text+" ") + " "
	}
	return fillSurface(line, p.barBG, m.width)
}
