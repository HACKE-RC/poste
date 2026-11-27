package ui

import tea "charm.land/bubbletea/v2"

func (m *Model) toggleMailboxRail() tea.Cmd {
	m.mailboxRailHidden = !m.mailboxRailHidden
	if m.mailboxRailHidden && m.focus == paneFolders {
		m.focus = paneList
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
