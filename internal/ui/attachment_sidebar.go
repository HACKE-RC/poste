package ui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func (m Model) attachmentSidebarWidth() int {
	l := m.visibleLetter()
	if !m.readerFullscreen || l == nil || len(l.Attachments) == 0 {
		return 0
	}
	return min(40, max(24, m.width/3))
}

func (m Model) readerLeft() int {
	if m.readerFullscreen {
		return 0
	}
	return m.width - m.readerWidth()
}

func (m Model) attachmentLeft() int {
	if w := m.attachmentSidebarWidth(); w > 0 {
		return m.width - w
	}
	return m.readerLeft()
}

func (m Model) attachmentWidth() int {
	if w := m.attachmentSidebarWidth(); w > 0 {
		return w - 1
	}
	return m.readerWidth()
}

func (m Model) attachmentSidebar(h int) string {
	w := m.attachmentSidebarWidth()
	var content string
	if m.attachments.open {
		content = m.attachmentReader(w-1, h)
	} else {
		rows := []string{themeStyles().strong.Render("Attachments"), readerDivider(w - 5)}
		parts := m.visibleLetter().Attachments
		count := min(len(parts), max(1, (h-5)/2))
		for _, part := range parts[:count] {
			rows = append(rows, themeStyles().accent.Render(m.clip(oneLine(part.Name), w-5)), themeStyles().quiet.Render(fmt.Sprintf("%d KB", max(1, len(part.Data)/1024))))
		}
		if count < len(parts) {
			rows = append(rows, themeStyles().quiet.Render(fmt.Sprintf("+%d more", len(parts)-count)))
		}
		rows = append(rows, "", themeStyles().quiet.Render("a preview · D save all"))
		content = panel(lipgloss.NewStyle().Padding(0, 2).Render(strings.Join(rows, "\n")), w-1, h)
	}
	return lipgloss.NewStyle().BorderLeft(true).BorderStyle(lipgloss.NormalBorder()).BorderForeground(themeStyles().line).Render(content)
}

func (m *Model) attachmentSidebarMouse(v tea.MouseMsg) tea.Cmd {
	if v.Action == tea.MouseActionPress || v.Button == tea.MouseButtonWheelDown || v.Button == tea.MouseButtonWheelUp {
		m.attachments.focused = true
	}
	if m.attachments.open {
		return m.attachmentMouse(v)
	}
	if v.Action != tea.MouseActionPress || v.Button != tea.MouseButtonLeft {
		return nil
	}
	row := v.Y - mailTopPadding - 2
	count := min(len(m.visibleLetter().Attachments), max(1, (m.contentHeight()-5)/2))
	if row < 0 || row >= count*2 {
		return nil
	}
	cmd := m.openAttachments()
	if m.attachments.open && row/2 != 0 {
		return m.selectAttachment(row / 2)
	}
	return cmd
}
