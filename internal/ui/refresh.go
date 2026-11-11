package ui

import (
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

type refreshDue int

func (m Model) refreshTimer() tea.Cmd {
	if m.prefs.RefreshSeconds <= 0 {
		return nil
	}
	epoch := m.refreshEpoch
	return tea.Tick(time.Duration(m.prefs.RefreshSeconds)*time.Second, func(time.Time) tea.Msg { return refreshDue(epoch) })
}

// canRefresh reports whether the mail screen is idle enough to reload its
// page without interrupting other work.
func (m Model) canRefresh() bool {
	return m.mode == modeMail && !m.busy && !m.syncing && !m.reading && m.online
}

func (m *Model) acceptRefreshDue(v refreshDue) tea.Cmd {
	if int(v) != m.refreshEpoch {
		return nil
	}
	if m.canRefresh() {
		return tea.Batch(m.load(), m.refreshTimer())
	}
	return m.refreshTimer()
}

// windowFocused refreshes mail when the user comes back to the terminal.
func (m *Model) windowFocused() tea.Cmd {
	if !m.windowBlurred {
		return nil
	}
	m.windowBlurred = false
	if m.canRefresh() {
		return m.load()
	}
	return nil
}
