package ui

import (
	tea "github.com/charmbracelet/bubbletea"
)

// Width of the mailbox panel when it is shown.
const mailboxRailWidth = 22

// mouseEvent routes a mouse event to the surface under the pointer. It
// reports false when nothing on screen takes mouse input.
func (m *Model) mouseEvent(v tea.MouseMsg) (tea.Cmd, bool) {
	if m.spaceHold != nil || m.dictation != nil {
		return nil, true
	}
	if m.mode == modeMail && m.searching && m.menu.kind == menuNone {
		if cmd, handled := m.searchControlsMouse(v); handled {
			return cmd, true
		}
		if v.Button == tea.MouseButtonLeft && v.Action == tea.MouseActionPress && v.Y == mailTopPadding+m.contentHeight()-1 {
			return m.frameClick(v)
		}
		m.searchCompletionMouse(v)
		return nil, true
	}
	if m.menu.kind != menuNone {
		return m.menuMouse(v), true
	}
	if m.themePicker {
		return m.themeMouse(v), true
	}
	mailScreen := m.mode == modeMail && !m.folderPicker && !m.searching && m.confirm == confirmNone
	if mailScreen && m.attachmentSidebarWidth() > 0 && v.X >= m.attachmentLeft() {
		return m.attachmentSidebarMouse(v), true
	}
	if m.attachments.open {
		if m.attachmentSidebarWidth() > 0 && v.X < m.attachmentLeft() && v.Action == tea.MouseActionPress {
			m.attachments.focused = false
		}
		return m.attachmentMouse(v), true
	}
	if mailScreen {
		return m.mouse(v), true
	}
	return nil, false
}

// listLeft is the first column of the message list.
func (m Model) listLeft() int {
	if m.mailboxRailVisible() {
		return mailboxRailWidth
	}
	return 0
}

// paneAt is the mail-screen column under a screen column.
func (m Model) paneAt(x int) pane {
	switch {
	case x >= m.readerLeft():
		return paneReader
	case x >= m.listLeft():
		return paneList
	}
	return paneFolders
}

// mouse handles the mail screen: footer buttons first, then the fixed rows
// around the panes, then text selection, scrolling and clicks inside a pane.
func (m *Model) mouse(v tea.MouseMsg) tea.Cmd {
	if cmd, handled := m.sendNowMouse(v); handled {
		return cmd
	}
	if cmd, handled := m.selectionToolbarMouse(v); handled {
		return cmd
	}
	leftPress := v.Button == tea.MouseButtonLeft && v.Action == tea.MouseActionPress
	if leftPress {
		if cmd, handled := m.frameClick(v); handled {
			return cmd
		}
	}
	if cmd, handled := m.readerMouse(v); handled {
		return cmd
	}
	column := m.paneAt(v.X)
	switch v.Button {
	case tea.MouseButtonWheelUp:
		return m.wheel(column, -1)
	case tea.MouseButtonWheelDown:
		return m.wheel(column, 1)
	}
	if !leftPress || v.Y < mailTopPadding || v.Y >= mailTopPadding+m.contentHeight() {
		return nil
	}
	switch column {
	case paneReader:
		m.focus = paneReader
		return nil
	case paneList:
		return m.listClick(v.Y)
	}
	return m.sidebarClick(v.Y)
}

// frameClick handles a click on the rows that frame the panes: the account
// switcher, the find bar, the list header and conversation links.
func (m *Model) frameClick(v tea.MouseMsg) (tea.Cmd, bool) {
	if cmd, handled := m.searchControlsMouse(v); handled {
		return cmd, true
	}
	reader := m.readerLeft()
	switcherWidth := mailboxRailWidth
	if !m.mailboxRailVisible() {
		switcherWidth = m.listWidth()
	}
	if !m.readerFullscreen && v.Y == mailTopPadding+m.contentHeight()-1 && v.X >= 0 && v.X < switcherWidth-1 {
		m.openMenu(menuAccounts)
		return nil, true
	}
	if (m.readerFind.editing || m.readerFind.query != "") && v.X >= reader && v.Y == m.readerBodyTop()-1 {
		return m.startReaderFind(), true
	}
	if !m.readerFullscreen && v.X >= m.listLeft() && v.X < reader-1 && v.Y == mailTopPadding {
		if len(m.batchSelection) > 0 {
			return m.selectionAction("actions"), true
		}
		return m.startSearch(), true
	}
	if m.thread.open && !m.thread.reading && v.X >= reader {
		top := m.readerBodyTop()
		if parent := m.thread.links[m.thread.active].Parent; v.Y == top-3 && parent >= 0 {
			return m.threadMessage(parent), true
		}
		if v.Y >= top && v.Y < top+m.viewport.Height {
			if index, ok := m.thread.hitRows[v.Y-top+m.viewport.YOffset]; ok {
				return m.threadMessage(index), true
			}
		}
	}
	return nil, false
}

// wheel scrolls the reader, or moves the message cursor when over the list.
func (m *Model) wheel(column pane, delta int) tea.Cmd {
	switch column {
	case paneReader:
		m.focus = paneReader
		if delta > 0 {
			m.viewport.LineDown(3)
		} else {
			m.viewport.LineUp(3)
		}
	case paneList:
		next := max(0, min(len(m.messages)-1, m.cursor+delta))
		if !m.busy && next != m.cursor {
			m.focus = paneList
			return m.selectMessage(next)
		}
	}
	return nil
}

func (m *Model) listClick(y int) tea.Cmd {
	if end := m.listEndRow(); end >= 0 && y == mailTopPadding+end && m.nextBefore != 0 {
		m.focus = paneList
		return m.turnPage(1)
	}
	row := y - mailTopPadding - m.listHeaderHeight()
	rowHeight := m.rowHeight()
	onGap := !m.prefs.Compact && row%rowHeight == rowHeight-1
	if row < 0 || row >= m.listCapacity()*rowHeight || onGap {
		return nil
	}
	index := min(m.offset, max(0, len(m.messages)-m.listCapacity())) + row/rowHeight
	if index >= len(m.messages) {
		return nil
	}
	m.focus = paneList
	// A normal click moves the reading cursor, not the range endpoint.
	m.mailRange = mailRange{}
	if m.thread.open && index == m.cursor {
		return m.closeThread()
	}
	return m.selectMessage(index)
}

func (m *Model) sidebarClick(y int) tea.Cmd {
	if m.busy {
		return nil
	}
	count := m.sidebarFolderCapacity()
	row := y - mailTopPadding - 2
	index := max(0, m.folder-count+1) + row
	if row < 0 || row >= count || index >= len(m.folders) || index == m.folder {
		return nil
	}
	return m.openFolder(index)
}
