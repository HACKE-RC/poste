package ui

import (
	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/mailbox"
)

// Reversing direction abandons speculative work behind the reader so it does
// not hold the provider connection ahead of the newly useful reads.
func (m *Model) setLookaheadDirection(delta int) {
	if delta == 0 {
		return
	}
	direction := 1
	if delta < 0 {
		direction = -1
	}
	if (m.lookaheadDirection < 0) != (direction < 0) {
		m.lookahead.stop()
	}
	m.lookaheadDirection = direction
}

// Reads run through the account's normal cache: overlapping foreground reads
// coalesce, successful bodies persist, and speculative failures remain silent.
// No result enters the reader or marks a message seen. Leaving the listing
// abandons them, so they do not sit ahead of the next mailbox's requests.
// The messages go to the provider as one batch: Gmail fetches them with a
// single command, and a provider without batches reads them side by side.
func (m *Model) prefetchMessages() tea.Cmd {
	if !m.online || m.service == nil || m.localSearchPreviewVisible() || m.cursor < 0 || m.cursor >= len(m.messages) {
		return nil
	}
	var next [3]mailbox.Message
	count := 0
	if m.lookaheadDirection < 0 {
		for i := m.cursor - 1; i >= 0 && count < len(next); i-- {
			next[count] = m.messages[i]
			count++
		}
		for previous := m.pageIndex - 1; count < len(next) && previous >= 0 && previous < len(m.anchors); previous-- {
			anchor := m.anchors[previous]
			page, ok := m.preloaded[pageKey(m.folderPath(), m.effectiveQuery(), anchor)]
			if !ok || page.Validity != m.pageValidity {
				break
			}
			for i := len(page.Messages) - 1; i >= 0 && count < len(next); i-- {
				next[count] = page.Messages[i]
				count++
			}
		}
	} else {
		count = copy(next[:], m.messages[m.cursor+1:])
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
	}
	if count == 0 {
		return nil
	}
	service, folder := m.service, m.folderPath()
	ctx := m.lookahead.during(m.mailView())
	return func() tea.Msg {
		mailbox.ReadMany(ctx, service, folder, next[:count])
		return nil
	}
}
