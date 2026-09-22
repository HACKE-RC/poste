package ui

import (
	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/mailbox"
)

// Reads run through the account's normal cache: overlapping foreground reads
// coalesce, successful bodies persist, and speculative failures remain silent.
// No result enters the reader or marks a message seen.
func (m Model) prefetchMessages() tea.Cmd {
	if !m.online || m.service == nil || m.cursor < 0 || m.cursor >= len(m.messages) {
		return nil
	}
	var next [3]mailbox.Message
	count := copy(next[:], m.messages[m.cursor+1:])
	anchor := pageAnchor{before: m.nextBefore, validity: m.pageValidity}
	for count < len(next) && anchor.before != 0 {
		page, ok := m.preloaded[pageKey(m.folderPath(), m.effectiveQuery(), anchor)]
		if !ok || (anchor.validity != 0 && page.Validity != anchor.validity) {
			break
		}
		count += copy(next[count:], page.Messages)
		if page.NextBefore == anchor.before {
			break
		}
		anchor = pageAnchor{before: page.NextBefore, validity: page.Validity}
	}
	service, folder := m.service, m.folderPath()
	commands := make([]tea.Cmd, 0, count)
	for _, message := range next[:count] {
		commands = append(commands, func() tea.Msg {
			_, _ = service.Read(folder, message)
			return nil
		})
	}
	return tea.Batch(commands...)
}
