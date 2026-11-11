package ui

import (
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"poste/internal/account"
	"poste/internal/mailbox"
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
	height := messageRowHeight
	if m.prefs.Compact {
		height = 2
	}
	if m.searchExcerptsActive() {
		height++ // the search excerpt line
	}
	return height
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
			m.focus = paneList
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
	if cmd, handled := m.sendNowMouse(v); handled {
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
			m.focus = paneReader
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
				m.focus = paneList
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
		m.focus = paneReader
		return nil
	}
	if v.X >= left {
		if end := m.listEndRow(); end >= 0 && v.Y == mailTopPadding+end && m.nextBefore != 0 {
			m.focus = paneList
			return m.turnPage(1)
		}
		row := v.Y - mailTopPadding - m.listHeaderHeight()
		if row < 0 || row >= m.listCapacity()*m.rowHeight() || (!m.prefs.Compact && row%m.rowHeight() == m.rowHeight()-1) {
			return nil
		}
		index := min(m.offset, max(0, len(m.messages)-m.listCapacity())) + row/m.rowHeight()
		if index < len(m.messages) {
			m.focus = paneList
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
func (m *Model) mailKey(v tea.KeyMsg) tea.Cmd {
	key := v.String()
	if key == "q" || key == "ctrl+c" {
		return tea.Quit
	}
	if key == "ctrl+b" {
		return m.toggleMailboxRail()
	}
	if key == "b" {
		m.folderPicker = true
		m.folderChoice = m.folder
		return nil
	}
	if key == "?" {
		m.openMenu("help")
		return nil
	}
	if key == "tab" {
		if m.mailboxRailHidden {
			if m.focus == paneList {
				m.focus = paneReader
			} else {
				m.focus = paneList
			}
			return nil
		}
		m.focus = (m.focus + 1) % 3
		return nil
	}
	if key == "shift+tab" {
		if m.mailboxRailHidden {
			if m.focus == paneReader {
				m.focus = paneList
			} else {
				m.focus = paneReader
			}
			return nil
		}
		m.focus = (m.focus + 2) % 3
		return nil
	}
	if key == "esc" {
		if m.query != "" && !m.busy {
			if !m.searchClearArmed {
				m.searchClearArmed = true
				m.focus = paneList
				m.setStatus("Press Esc again to clear the search", false)
				return nil
			}
			m.searchClearArmed = false
			m.query = ""
			m.search.SetValue("")
			m.resetPages()
			return m.load()
		}
		m.focus = paneList
		return nil
	}
	if key == "j" || key == "down" || key == "k" || key == "up" {
		delta := 1
		if key == "k" || key == "up" {
			delta = -1
		}
		if m.focus == paneFolders && !m.busy {
			next := max(0, min(len(m.folders)-1, m.folder+delta))
			if next != m.folder {
				m.folder = next
				m.cursor = 0
				m.resetPages()
				m.query = ""
				m.search.SetValue("")
				return m.load()
			}
		}
		if m.focus == paneList {
			next := max(0, min(len(m.messages)-1, m.cursor+delta))
			if next != m.cursor {
				m.cursor = next
				m.ensureVisible()
				return m.preview()
			}
		}
		if m.focus == paneReader {
			if delta > 0 {
				m.viewport.LineDown(1)
			} else {
				m.viewport.LineUp(1)
			}
		}
		return nil
	}
	if key == "pgdown" || key == "ctrl+f" {
		if key == "pgdown" && m.focus == paneList {
			return m.turnPage(1)
		}
		m.viewport.HalfViewDown()
		return nil
	}
	if key == "pgup" {
		if key == "pgup" && m.focus == paneList {
			return m.turnPage(-1)
		}
		m.viewport.HalfViewUp()
		return nil
	}
	if m.busy {
		return nil
	}
	if key == "[" || key == "]" {
		delta := 1
		if key == "[" {
			delta = -1
		}
		next := max(0, min(len(m.messages)-1, m.cursor+delta))
		if next != m.cursor {
			m.cursor = next
			m.ensureVisible()
			return m.preview()
		}
		return nil
	}
	switch key {
	case "t":
		return m.openThread()
	case "/":
		if m.focus == paneReader && m.visibleLetter() != nil {
			return m.startReaderFind()
		}
		return m.startSearch()
	case "g":
		m.cursor = 0
		m.ensureVisible()
		return m.preview()
	case "G":
		m.cursor = max(0, len(m.messages)-1)
		m.ensureVisible()
		return m.preview()
	case "R":
		return m.load()
	case "ctrl+n", "right":
		return m.turnPage(1)
	case "ctrl+p", "left":
		return m.turnPage(-1)
	case "L":
		return m.turnPage(1)
	case "i":
		if !m.online {
			m.microsoftSetup = account.IdentityFor(m.email).Provider == account.MicrosoftProvider
			m.mode = modeSetup
			m.busy = false
			m.inputs[0].SetValue(m.mailAddress())
			m.field = 1
			m.inputs[0].Blur()
			m.inputs[1].Focus()
			return textinput.Blink
		}
	case "c":
		return m.startCompose(false)
	case "r":
		return m.startCompose(true)
	case "d":
		m.openDraftList(false)
		return m.refreshDraftsCmd()
	case "enter":
		if m.canEditDraft() {
			return m.editSelectedDraft()
		}
		m.focus = paneReader
		if item, ok := m.selected(); ok && item.Unread {
			return m.flag(`\Seen`, true)
		}
	case "s":
		if item, ok := m.selected(); ok {
			return m.flag(`\Flagged`, !item.Starred)
		}
	case "u":
		if item, ok := m.selected(); ok {
			return m.flag(`\Seen`, item.Unread)
		}
	case "e":
		if m.folder < len(m.folders) && m.folders[m.folder].Role != "inbox" {
			m.setStatus("Archive is available in Inbox", false)
			return nil
		}
		return m.move("all")
	case "#", "delete", "x":
		if m.canEditDraft() {
			return m.deleteSelectedDraft()
		}
		if _, ok := m.selected(); ok && key != "x" {
			m.confirm = confirmTrash
		}
	case "D":
		if m.letter != nil && len(m.letter.Attachments) > 0 {
			a := append([]mailbox.Attachment(nil), m.letter.Attachments...)
			return func() tea.Msg { return saveAttachments(a) }
		}
	}
	return nil
}
