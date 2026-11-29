package ui

import (
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/hacke-rc/poste/internal/account"
)

// Two text lines and a gap between messages.
const messageRowHeight = 3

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

// selectMessage moves the cursor to a message, clamped to the page, and
// previews it. Staying on the same message does nothing.
func (m *Model) selectMessage(index int) tea.Cmd {
	index = max(0, min(len(m.messages)-1, index))
	if index == m.cursor {
		return nil
	}
	m.setLookaheadDirection(index - m.cursor)
	m.cursor = index
	m.ensureVisible()
	return m.preview()
}

// jumpToMessage is g and G: it previews its target even when the cursor is
// already there.
func (m *Model) jumpToMessage(index int) tea.Cmd {
	m.setLookaheadDirection(index - m.cursor)
	m.cursor = max(0, index)
	m.ensureVisible()
	return m.preview()
}

// openFolder shows another mailbox from its first page, without the search
// that applied to the previous one.
func (m *Model) openFolder(index int) tea.Cmd {
	m.folder = index
	m.cursor = 0
	m.resetPages()
	m.query = ""
	m.search.SetValue("")
	return m.load()
}

func (m *Model) folderKey(k tea.KeyPressMsg) tea.Cmd {
	switch k.String() {
	case "esc", "b":
		m.folderPicker = false
	case "j", "down":
		m.folderChoice = min(len(m.folders)-1, m.folderChoice+1)
	case "k", "up":
		m.folderChoice = max(0, m.folderChoice-1)
	case "ctrl+c":
		return m.quit()
	case "enter":
		if m.busy {
			m.setStatus("Mailbox is still loading; choose again when it finishes", false)
			return nil
		}
		m.folderPicker = false
		if m.folderChoice != m.folder {
			m.focus = paneList
			return m.openFolder(m.folderChoice)
		}
	}
	return nil
}

func (m Model) folderView() string {
	styles := themeStyles()
	width := min(48, m.width-12)
	rows := []string{styles.accent.Bold(true).Render("Mailboxes"), ""}
	capacity := max(1, m.height-10)
	start := max(0, m.folderChoice-capacity+1)
	for i := start; i < len(m.folders) && i < start+capacity; i++ {
		text := "  " + m.folders[i].Name
		style := styles.normal
		if i == m.folderChoice {
			text = "› " + m.folders[i].Name
			style = styles.accent.Bold(true).Background(styles.selectedBG)
		}
		rows = append(rows, style.Width(width).Render(m.clip(text, width)))
	}
	hint := "↑/↓ choose   Enter open   Esc cancel"
	if m.busy {
		hint = "Loading mailbox… choose now, open when ready"
	}
	rows = append(rows, "", styles.quiet.Render(hint))
	card := lipgloss.NewStyle().Padding(1, 2).Border(lipgloss.RoundedBorder()).BorderForeground(styles.line).Render(strings.Join(rows, "\n"))
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, card)
}

func (m *Model) startSearch() tea.Cmd {
	if m.searching && m.searchUI.account == m.email {
		return m.search.Focus()
	}
	var resize tea.Cmd
	m.clearReaderFind()
	if m.readerFullscreen {
		resize = m.toggleReaderFullscreen()
	}
	m.beginSearchControls()
	m.searching = true
	if !m.demo {
		m.recentSearches = account.RecentSearches(m.email)
	}
	m.selection = readerSelection{}
	m.search.SetWidth(max(1, m.listWidth()-7))
	m.search.SetValue(m.effectiveQuery())
	m.search.CursorEnd()
	m.search.Focus()
	m.searchAddresses = m.recipientCandidates()
	m.refreshSearchCompletions()
	m.ensureVisible()
	return tea.Batch(resize, textinput.Blink)
}

// searchKey edits the mailbox search field and runs the search on Enter.
func (m *Model) searchKey(v tea.KeyPressMsg) tea.Cmd {
	if cmd, handled := m.searchFilterKey(v); handled {
		return cmd
	}
	switch v.String() {
	case "ctrl+s":
		m.toggleSearchScope()
		return nil
	case "ctrl+f":
		m.focusSearchFilter()
		return nil
	case "tab":
		m.completeSearch()
		return nil
	case "up", "down", "shift+tab":
		if count := len(m.searchChoices); count > 0 {
			delta := 1
			if v.String() != "down" {
				delta = -1
			}
			m.searchChoice = (m.searchChoice + delta + count) % count
			m.searchChoiceMoved = true
		}
		return nil
	case "esc":
		m.searching = false
		m.spot = spotlightState{}
		m.searchUI.scopePath = m.folderPath()
		m.searchUI.filterFocus = false
		m.search.SetValue(m.effectiveQuery())
		m.search.Blur()
		m.ensureVisible()
		return nil
	case "enter":
		query := strings.TrimSpace(m.search.Value())
		if recent, ok := m.enterRecentSearch(); ok {
			query = recent
		}
		if feedback, blocked := m.searchProviderFeedback(query, m.searchScopePath()); blocked {
			m.setStatus(feedback, false)
			return nil
		}
		found := false
		for i, folder := range m.folders {
			if folder.Path == m.searchScopePath() {
				m.folder = i
				found = true
				break
			}
		}
		if !found {
			m.setStatus("Search mailbox is no longer available; cancel and choose a mailbox", true)
			return nil
		}
		return m.applySearch(query)
	case "ctrl+c":
		return m.quit()
	}
	if m.searchUI.filterFocus {
		m.editSearchFilter()
	}
	var cmd tea.Cmd
	m.search, cmd = m.search.Update(v)
	m.refreshSearchCompletions()
	m.ensureVisible()
	return cmd
}
