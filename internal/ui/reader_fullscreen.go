package ui

import tea "github.com/charmbracelet/bubbletea"

func (m *Model) toggleReaderFullscreen() tea.Cmd {
	if !m.readerFullscreen && m.visibleLetter() == nil {
		return nil
	}
	m.readerFullscreen = !m.readerFullscreen
	if m.readerFullscreen {
		m.readerPreviousFocus = m.focus
		m.focus = 2
	} else {
		m.focus = m.readerPreviousFocus
	}
	m.selection = readerSelection{}
	if m.attachments.open {
		return m.loadAttachment()
	}
	cmd := m.renderImages()
	m.updateBody()
	return cmd
}
