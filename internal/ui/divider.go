package ui

import (
	"fmt"

	"github.com/hacke-rc/poste/internal/account"

	tea "charm.land/bubbletea/v2"
)

// Dragging the border between the list and the reader sets the list's
// width, the same preference as Settings › Appearance › List width. The
// panes follow the pointer; the width is saved on release.

// dragDivider follows a drag of the list's border.
func (m *Model) dragDivider(v mouseMsg) tea.Cmd {
	available := m.width - m.listLeft()
	percent := max(25, min(50, ((v.X-m.listLeft()+1)*100+available/2)/available))
	if percent != m.prefs.ListWidth {
		m.prefs.ListWidth = percent
		m.search.SetWidth(max(1, m.listWidth()-7))
		m.ensureVisible()
		m.updateBody()
	}
	// A press ends a drag whose release the terminal never sent.
	if v.Action == mouseMotion {
		m.setStatus(fmt.Sprintf("List %d%% · release to keep", percent), false)
		return nil
	}
	m.resizing = false
	if err := account.SavePreferences(m.prefs); err != nil {
		m.setStatus("Could not save the list width: "+err.Error(), true)
	} else {
		m.setStatus(fmt.Sprintf("List width %d%% · Settings › Appearance resets it", percent), false)
	}
	return m.resize(tea.WindowSizeMsg{Width: m.width, Height: m.height})
}
