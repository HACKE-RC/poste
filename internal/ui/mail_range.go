package ui

import tea "github.com/charmbracelet/bubbletea"

type mailRange struct {
	active bool
	anchor int
	base   map[uint32]bool
}

func (m *Model) toggleMailRange() tea.Cmd {
	if m.mailRange.active {
		m.mailRange = mailRange{}
		return nil
	}
	if m.busy || len(m.messages) == 0 {
		return nil
	}
	var resize, thread tea.Cmd
	if m.attachments.open {
		m.resetAttachments()
		m.updateBody()
		resize = m.renderImages()
	}
	if m.readerFullscreen {
		resize = m.toggleReaderFullscreen()
	}
	if m.thread.open {
		thread = m.closeThread()
	}
	m.focus = paneList
	base := make(map[uint32]bool, len(m.batchSelection))
	for uid, selected := range m.batchSelection {
		base[uid] = selected
	}
	m.mailRange = mailRange{active: true, anchor: m.cursor, base: base}
	m.extendMailRange()
	return tea.Batch(resize, thread)
}

func (m *Model) extendMailRange() {
	if !m.mailRange.active {
		return
	}
	m.batchSelection = make(map[uint32]bool, len(m.mailRange.base))
	for uid, selected := range m.mailRange.base {
		m.batchSelection[uid] = selected
	}
	for i := min(m.mailRange.anchor, m.cursor); i <= max(m.mailRange.anchor, m.cursor) && i < len(m.messages); i++ {
		m.batchSelection[m.messages[i].UID] = true
	}
}
