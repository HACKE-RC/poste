package ui

import (
	"fmt"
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
		if len(m.folders) > 0 {
			m.folderChoice = min(len(m.folders)-1, m.folderChoice+1)
		}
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
		if len(m.folders) > 0 && m.folderChoice >= 0 && m.folderChoice < len(m.folders) && m.folderChoice != m.folder {
			m.focus = paneList
			return m.openFolder(m.folderChoice)
		}
	}
	return nil
}

func (m Model) folderPopup(base string) (string, zones) {
	styles := themeStyles()
	w := min(48, max(32, m.width-12))
	count := ""
	if len(m.folders) > 0 {
		count = fmt.Sprintf("%d / %d", min(m.folderChoice+1, len(m.folders)), len(m.folders))
	}
	header := styles.accent.Bold(true).Render("Mailboxes")
	if count != "" {
		header += strings.Repeat(" ", max(1, w-lipgloss.Width(header)-len(count))) + styles.quiet.Render(count)
	}
	rows := []string{header, ""}
	capacity := max(1, min(len(m.folders), m.height-10))
	start := max(0, m.folderChoice-capacity+1)
	var cardZones zones
	for i := start; i < len(m.folders) && i < start+capacity; i++ {
		selected := i == m.folderChoice
		prefix, nameStyle := "  ", styles.normal
		if selected {
			prefix, nameStyle = "› ", styles.strong
		}
		marker := ""
		if i == m.folder {
			marker = "●"
		}
		label := nameStyle.Render(m.clip(m.folders[i].Name, w-4-len(marker)))
		line := prefix + label
		if marker != "" {
			line += strings.Repeat(" ", max(1, w-lipgloss.Width(line)-lipgloss.Width(marker))) + styles.accent.Render(marker)
		}
		if selected {
			line = fillSurface(line, styles.selectedBG, w)
		}
		cardZones.add(fmt.Sprintf("folderChoice:%d", i), 1, 1+len(rows), w+2, 1, zPopupRow)
		rows = append(rows, line)
	}
	rows = append(rows, styles.quiet.Render(strings.Repeat("─", w)))
	hint := "↑/↓ choose   Enter open   Esc cancel"
	if m.busy {
		hint = "Loading mailbox… choose now, open when ready"
	}
	rows = append(rows, styles.quiet.Render(m.clip(hint, w)))
	card := lipgloss.NewStyle().
		Width(w+4).
		Padding(0, 1).
		Border(lipgloss.RoundedBorder()).
		BorderForeground(styles.accent.GetForeground()).
		Render(strings.Join(rows, "\n"))
	cardW, cardH := lipgloss.Width(card), lipgloss.Height(card)
	x := max(0, (m.width-cardW)/2)
	y := max(0, (m.height-cardH)/2)
	var all zones
	all.add("folderPickerBox", x, y, cardW, cardH, zPane)
	all.place(x, y, cardZones)
	screen := lipgloss.NewCanvas(m.width, m.height).Compose(lipgloss.NewCompositor(
		lipgloss.NewLayer(dimmed(base)),
		lipgloss.NewLayer(card).X(x).Y(y).Z(1),
	)).Render()
	return screen, all
}

func (m *Model) folderMouse(v mouseMsg, t target) tea.Cmd {
	switch {
	case v.Button == tea.MouseWheelDown:
		return m.folderKey(tea.KeyPressMsg{Code: tea.KeyDown})
	case v.Button == tea.MouseWheelUp:
		return m.folderKey(tea.KeyPressMsg{Code: tea.KeyUp})
	case v.Button == tea.MouseLeft && t.kind == "folderChoice":
		if t.index >= 0 && t.index < len(m.folders) {
			m.folderChoice = t.index
			return m.folderKey(tea.KeyPressMsg{Code: tea.KeyEnter})
		}
	case v.Button == tea.MouseLeft && t.kind != "folderPickerBox":
		m.folderPicker = false
	}
	return nil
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
