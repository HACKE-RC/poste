package ui

import (
	tea "github.com/charmbracelet/bubbletea"
	"strings"
	"time"
)

func settingsSection(kind string) bool {
	for _, section := range settingsSections {
		if section.id == kind && kind != "accounts" {
			return true
		}
	}
	return false
}

func (m *Model) workflowMenuKey(k tea.KeyMsg) (tea.Cmd, bool) {
	if cmd, handled := m.reminderMenuKey(k); handled {
		return cmd, true
	}
	if m.menu.kind == "edit-notify-hours" {
		switch k.String() {
		case "esc":
			m.openMenu("notifications")
			return nil, true
		case "enter":
			parts := strings.Split(strings.TrimSpace(m.menu.filter.Value()), "-")
			if len(parts) != 2 {
				m.setStatus("Enter quiet hours as HH:MM-HH:MM", true)
				return nil, true
			}
			for _, part := range parts {
				if _, err := time.Parse("15:04", part); err != nil {
					m.setStatus("Use 24-hour local times: HH:MM-HH:MM", true)
					return nil, true
				}
			}
			before := m.prefs
			m.prefs.NotificationQuietStart = parts[0]
			m.prefs.NotificationQuietEnd = parts[1]
			cmd := m.persistSettings(before, "notify-hours")
			if !m.failure {
				m.openMenu("notifications")
			}
			return cmd, true
		default:
			var cmd tea.Cmd
			m.menu.filter, cmd = m.menu.filter.Update(k)
			return cmd, true
		}
	}
	if m.menu.editing {
		return nil, false
	}
	items := m.menuItems()
	if len(items) == 0 {
		return nil, false
	}
	item := items[min(m.menu.cursor, len(items)-1)]
	if m.menu.kind == "drafts" && k.String() == "c" {
		return m.keepDraftCopy(item.id), true
	}
	if m.menu.kind == "history" && k.String() == "r" && strings.HasPrefix(item.id, "operation:") {
		return m.acknowledgeJournalOperation(item.id), true
	}
	return nil, false
}
