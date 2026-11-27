package ui

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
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
	m.zone("pane:attachments", 0, 0, w, h, zPane)
	var content string
	if m.attachments.open {
		var reader zones
		content, reader = m.collect(func(m Model) string { return m.attachmentReader(w-1, h) })
		m.placeZones(1, 0, reader) // right of the border
	} else {
		rows := []string{themeStyles().strong.Render("Attachments"), readerDivider(w - 5)}
		parts := m.visibleLetter().Attachments
		count := min(len(parts), max(1, (h-5)/2))
		for i, part := range parts[:count] {
			m.zone(fmt.Sprintf("attachment:%d", i), 0, len(rows), w, 2, zRow)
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
