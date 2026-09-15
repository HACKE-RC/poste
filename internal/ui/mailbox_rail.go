package ui

import tea "github.com/charmbracelet/bubbletea"

func (m *Model) toggleMailboxRail() tea.Cmd {
	m.mailboxRailHidden = !m.mailboxRailHidden
	if m.mailboxRailHidden && m.focus == 0 {
		m.focus = 1
	}
	m.selection = readerSelection{}
	m.imageContent = ""
	m.updateBody()
	if m.mailboxRailHidden {
		m.setStatus("Mailbox panel hidden · Ctrl+B shows it", false)
	} else if m.width < 110 {
		m.setStatus("Mailbox panel will appear when the terminal is wider", false)
	} else {
		m.setStatus("Mailbox panel shown", false)
	}
	return m.renderImages()
}
