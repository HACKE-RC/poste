package ui

import tea "charm.land/bubbletea/v2"

func (m *Model) toggleReaderFullscreen() tea.Cmd {
	if !m.readerFullscreen && m.visibleLetter() == nil {
		return nil
	}
	m.mailRange = mailRange{}
	m.readerFullscreen = !m.readerFullscreen
	if m.readerFullscreen {
		m.readerPreviousFocus = m.focus
		m.focus = paneReader
	} else {
		m.focus = m.readerPreviousFocus
	}
	m.selection = readerSelection{}
	m.imageContent = ""
	if m.attachments.open && m.attachmentSidebarWidth() > 0 {
		m.resetHTML()
	}
	m.updateBody()
	if m.attachments.open {
		return m.loadAttachment()
	}
	if m.html.original {
		return m.renderHTML()
	}
	return m.renderImages()
}
