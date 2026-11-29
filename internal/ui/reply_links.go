package ui

import (
	"fmt"
	"github.com/hacke-rc/poste/internal/mailbox"
	"slices"
	"strings"

	"charm.land/lipgloss/v2/tree"
)

type threadRow struct {
	text   string
	target int
	active bool
}

// threadRows are the conversation's rows around the open message's body:
// the banner and the tree down to the open message before it, the rest of
// the tree after it.
func (m Model) threadRows(width int, after bool) []threadRow {
	lines, order := m.threadTree(width)
	var rows []threadRow
	if !after {
		for _, line := range strings.Split(themeStyles().accent.Render(m.wrap(m.threadBanner(), width)), "\n") {
			rows = append(rows, threadRow{text: line, target: -1})
		}
		rows = append(rows, threadRow{target: -1})
	}
	open := slices.Index(order, m.thread.active)
	for k, line := range lines {
		if (!after && k > open) || (after && k <= open) {
			continue
		}
		rows = append(rows, threadRow{line, order[k], order[k] == m.thread.active})
	}
	return rows
}

// threadTree draws the conversation as a reply tree, one line per message:
// each reply under the message it answers, branches in date order. order
// gives the message each line shows.
func (m Model) threadTree(width int) (lines []string, order []int) {
	t := m.thread
	if t.active >= len(t.entries) || len(t.links) != len(t.entries) {
		return nil, nil // the conversation has not loaded yet
	}
	p := themeStyles()
	var roots []int
	for i, link := range t.links {
		if link.Parent < 0 {
			roots = append(roots, i)
		}
	}
	// A conversation with one start is that message's tree; several starts,
	// such as replies whose parent is not loaded, hang off an invisible root.
	indent := 0
	if len(roots) > 1 {
		indent = 1
	}
	var node func(i, depth int) any
	node = func(i, depth int) any {
		order = append(order, i)
		e := t.entries[i]
		text := fmt.Sprintf("#%d %s · %s", i+1, oneLine(e.From), e.Date.Local().Format("Jan 2, 15:04"))
		if label := m.replyLabel(i); t.links[i].Parent < 0 && label != "Conversation start" {
			text += " · " + label
		}
		style := p.quiet
		switch {
		case i == t.active:
			style, text = p.strong, text+"  ◂"
		case t.links[t.active].Parent == i:
			style = p.accent
		}
		label := style.Render(m.clip(text, max(1, width-4*(depth+indent))))
		replies := m.directReplies(i)
		if len(replies) == 0 {
			return label
		}
		branch := threadBranch(tree.Root(label))
		for _, reply := range replies {
			branch.Child(node(reply, depth+1))
		}
		return branch
	}
	var drawn string
	if len(roots) == 1 {
		drawn = fmt.Sprint(node(roots[0], 0))
	} else {
		forest := threadBranch(tree.New())
		for _, root := range roots {
			forest.Child(node(root, 0))
		}
		drawn = forest.String()
	}
	return strings.Split(drawn, "\n"), order
}

// threadBranch gives a branch of the conversation tree its quiet connectors.
func threadBranch(t *tree.Tree) *tree.Tree {
	quiet := themeStyles().quiet.PaddingRight(1) // as Lip Gloss pads its own connectors
	return t.Enumerator(tree.RoundedEnumerator).EnumeratorStyle(quiet).IndenterStyle(quiet)
}

func (m Model) replyLabel(i int) string {
	link := m.thread.links[i]
	if link.Parent >= 0 {
		return fmt.Sprintf("↳ Reply to #%d · %s", link.Parent+1, oneLine(m.thread.entries[link.Parent].From))
	}
	if (link.State == mailbox.ReplySelf || link.State == mailbox.ReplyNone) && i == 0 && m.thread.before == 0 && len(m.thread.entries) >= m.thread.total {
		return "Conversation start"
	}
	switch link.State {
	case mailbox.ReplyNone:
		return "No reply linked"
	case mailbox.ReplyUnknown:
		return "Reply link not loaded"
	case mailbox.ReplyMultiple:
		return "Replies to multiple messages"
	case mailbox.ReplySelf:
		return "No earlier reply linked"
	case mailbox.ReplyMissing:
		if m.thread.before != 0 {
			return "Reply target not loaded · o load older"
		}
		return "Reply target unavailable"
	default:
		return "Reply relationship unavailable"
	}
}
func (m Model) directReplies(index int) []int {
	var replies []int
	for i, link := range m.thread.links {
		if link.Parent == index {
			replies = append(replies, i)
		}
	}
	return replies
}
func (m Model) replySummary(index int) string {
	label := m.replyLabel(index)
	count := len(m.directReplies(index))
	if count == 1 {
		label += " · 1 reply"
	} else if count > 1 {
		label += fmt.Sprintf(" · %d replies", count)
	}
	return label
}
func threadRowsText(rows []threadRow) string {
	lines := make([]string, len(rows))
	for i, row := range rows {
		lines[i] = row.text
	}
	return strings.Join(lines, "\n")
}
