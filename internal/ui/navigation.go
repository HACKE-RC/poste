package ui

import (
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"poste/internal/account"
	"strings"
)

// Two text lines and a gap between messages.
const messageRowHeight = 3

func (m *Model) startSearch() tea.Cmd {
	var resize tea.Cmd
	m.clearReaderFind()
	if m.readerFullscreen {
		resize = m.toggleReaderFullscreen()
	}
	m.searching = true
	if !m.demo {
		m.recentSearches = account.RecentSearches(m.email)
	}
	m.selection = readerSelection{}
	m.search.Width = max(1, m.listWidth()-7)
	m.search.SetValue(m.query)
	m.search.CursorEnd()
	m.search.Focus()
	m.searchAddresses = m.recipientCandidates()
	m.refreshSearchCompletions()
	m.ensureVisible()
	return tea.Batch(resize, textinput.Blink)
}

func (m Model) rowHeight() int {
	if m.prefs.Compact {
		return 2
	}
	return messageRowHeight
}
func (m Model) listCapacity() int {
	reserved := m.listHeaderHeight() + 1 // Keep room for the end-of-page hint.
	if !m.mailboxRailVisible() {
		reserved++
	}
	return max(1, (m.contentHeight()-reserved)/m.rowHeight())
}

func (m Model) listEndRow() int {
	capacity := m.listCapacity()
	start := min(m.offset, max(0, len(m.messages)-capacity))
	if len(m.messages) == 0 || start+capacity < len(m.messages) {
		return -1
	}
	return m.listHeaderHeight() + (len(m.messages)-start)*m.rowHeight()
}
func (m *Model) ensureVisible() {
	m.extendMailRange()
	capacity := m.listCapacity()
	if m.cursor < m.offset {
		m.offset = m.cursor
	}
	if m.cursor >= m.offset+capacity {
		m.offset = m.cursor - capacity + 1
	}
	m.offset = max(0, min(m.offset, max(0, len(m.messages)-capacity)))
}
func (m *Model) folderKey(k tea.KeyMsg) tea.Cmd {
	switch k.String() {
	case "esc", "b":
		m.folderPicker = false
	case "j", "down":
		m.folderChoice = min(len(m.folders)-1, m.folderChoice+1)
	case "k", "up":
		m.folderChoice = max(0, m.folderChoice-1)
	case "ctrl+c":
		return tea.Quit
	case "enter":
		if m.busy {
			m.setStatus("Mailbox is still loading; choose again when it finishes", false)
			return nil
		}
		m.folderPicker = false
		if m.folderChoice != m.folder && !m.busy {
			m.folder = m.folderChoice
			m.cursor = 0
			m.resetPages()
			m.query = ""
			m.search.SetValue("")
			m.focus = 1
			return m.load()
		}
	}
	return nil
}
func (m Model) folderView() string {
	rows := []string{themeStyles().accent.Bold(true).Render("Mailboxes"), ""}
	capacity := max(1, m.height-10)
	start := max(0, m.folderChoice-capacity+1)
	for i := start; i < len(m.folders) && i < start+capacity; i++ {
		text := "  " + m.folders[i].Name
		style := themeStyles().normal
		if i == m.folderChoice {
			text = "› " + m.folders[i].Name
			style = themeStyles().accent.Bold(true).Background(themeStyles().selectedBG)
		}
		rows = append(rows, style.Width(min(48, m.width-12)).Render(m.clip(text, min(48, m.width-12))))
	}
	hint := "↑/↓ choose   Enter open   Esc cancel"
	if m.busy {
		hint = "Loading mailbox… choose now, open when ready"
	}
	rows = append(rows, "", themeStyles().quiet.Render(hint))
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, lipgloss.NewStyle().Padding(1, 2).Border(lipgloss.RoundedBorder()).BorderForeground(themeStyles().line).Render(strings.Join(rows, "\n")))
}
func (m *Model) mouse(v tea.MouseMsg) tea.Cmd {
	if cmd, handled := m.otpHintMouse(v); handled {
		return cmd
	}
	if cmd, handled := m.selectionToolbarMouse(v); handled {
		return cmd
	}
	accountWidth := 22
	if !m.mailboxRailVisible() {
		accountWidth = m.listWidth()
	}
	if !m.readerFullscreen && v.Y == mailTopPadding+m.contentHeight()-1 && v.X >= 0 && v.X < accountWidth-1 && v.Action == tea.MouseActionPress && v.Button == tea.MouseButtonLeft {
		m.openMenu("accounts")
		return nil
	}
	left := 0
	if m.mailboxRailVisible() {
		left = 22
	}
	reader := m.readerLeft()
	if (m.readerFind.editing || m.readerFind.query != "") && v.X >= reader && v.Y == m.readerBodyTop()-1 && v.Button == tea.MouseButtonLeft && v.Action == tea.MouseActionPress {
		return m.startReaderFind()
	}
	if !m.readerFullscreen && v.X >= left && v.X < reader-1 && v.Y == mailTopPadding && v.Button == tea.MouseButtonLeft && v.Action == tea.MouseActionPress {
		if len(m.batchSelection) > 0 {
			return m.selectionAction("actions")
		}
		return m.startSearch()
	}
	if m.thread.open && !m.thread.reading && v.X >= reader && v.Button == tea.MouseButtonLeft && v.Action == tea.MouseActionPress {
		top := m.readerBodyTop()
		if v.Y == top-3 && m.thread.links[m.thread.active].Parent >= 0 {
			return m.threadMessage(m.thread.links[m.thread.active].Parent)
		}
		if v.Y >= top && v.Y < top+m.viewport.Height {
			if index, ok := m.thread.hitRows[v.Y-top+m.viewport.YOffset]; ok {
				return m.threadMessage(index)
			}
		}
	}
	if cmd, handled := m.readerMouse(v); handled {
		return cmd
	}
	if v.Button == tea.MouseButtonWheelUp || v.Button == tea.MouseButtonWheelDown {
		delta := 1
		if v.Button == tea.MouseButtonWheelUp {
			delta = -1
		}
		if v.X >= reader {
			m.focus = 2
			if delta > 0 {
				m.viewport.LineDown(3)
			} else {
				m.viewport.LineUp(3)
			}
			return nil
		}
		if v.X >= left && !m.busy {
			next := max(0, min(len(m.messages)-1, m.cursor+delta))
			if next != m.cursor {
				m.focus = 1
				m.cursor = next
				m.ensureVisible()
				return m.preview()
			}
		}
	}
	if v.Button != tea.MouseButtonLeft || v.Action != tea.MouseActionPress || v.Y < mailTopPadding || v.Y >= mailTopPadding+m.contentHeight() {
		return nil
	}
	if v.X >= reader {
		m.focus = 2
		return nil
	}
	if v.X >= left {
		if end := m.listEndRow(); end >= 0 && v.Y == mailTopPadding+end && m.nextBefore != 0 {
			m.focus = 1
			return m.turnPage(1)
		}
		row := v.Y - mailTopPadding - m.listHeaderHeight()
		if row < 0 || row >= m.listCapacity()*m.rowHeight() || (m.rowHeight() == 3 && row%m.rowHeight() == 2) {
			return nil
		}
		index := min(m.offset, max(0, len(m.messages)-m.listCapacity())) + row/m.rowHeight()
		if index < len(m.messages) {
			m.focus = 1
			// A normal click moves the reading cursor, not the range endpoint.
			m.mailRange = mailRange{}
			if m.thread.open && index == m.cursor {
				return m.closeThread()
			}
			if index != m.cursor {
				m.cursor = index
				m.ensureVisible()
				return m.preview()
			}
		}
		return nil
	}
	if !m.busy {
		count := m.sidebarFolderCapacity()
		start := max(0, m.folder-count+1)
		row := v.Y - mailTopPadding - 2
		index := start + row
		if row >= 0 && index < len(m.folders) && row < count && index != m.folder {
			m.folder = index
			m.cursor = 0
			m.query = ""
			m.resetPages()
			m.search.SetValue("")
			return m.load()
		}
	}
	return nil
}
