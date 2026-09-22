package ui

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// Keep editing guidance beside the writing controls, not in the title or the
// transient autosave/status message. Whole shortcuts wrap without splitting keys.
func (m Model) composeHintRows(width int, prefix string, hints []keyHint) []string {
	var rows []string
	row := prefix
	for _, hint := range hints {
		text := m.renderHints(hintGroup{keys: []keyHint{hint}})
		if row != "" && lipgloss.Width(row)+2+lipgloss.Width(text) > width {
			rows = append(rows, row)
			row = ""
		}
		if row != "" {
			row += "  "
		}
		row += text
	}
	return append(rows, row)
}

func (m Model) composeFooter(width int) string {
	p := themeStyles()
	compact := m.height < 26
	actions := []keyHint{{"Ctrl+X", "send"}, {"Ctrl+S", "save"}, {"Ctrl+O", "attach"}, {"Ctrl+D", "files"}, {"Ctrl+C", "close"}}
	if compact {
		actions = []keyHint{{"Ctrl+X", "send"}, {"Ctrl+S", "save"}, {"Ctrl+C", "close"}}
	}
	if m.confirm == "send" {
		actions = []keyHint{{"y/Enter", "send"}, {"Esc", "cancel"}}
		if !m.online {
			actions[0].action = "queue"
		}
	} else if m.confirm == "draft" {
		actions = []keyHint{{"s/Enter", "save"}, {"d", "discard"}, {"Esc", "keep writing"}}
	}
	rows := m.composeHintRows(width, "", actions)

	mode := "VIM OFF"
	hints := []keyHint{{"Ctrl+K", "enable Vim bindings"}}
	if m.prefs.VimBindings {
		mode = "VIM INSERT"
		hints = []keyHint{{"Esc", "normal mode"}, {"Tab", "next field"}, {"Ctrl+K", "actions"}}
		if m.vim.normal {
			mode = "VIM NORMAL"
			hints = []keyHint{{"i/a", "insert"}, {"hjkl", "move"}, {"w/b/e", "word"}, {"dd/dw", "delete"}, {"yy/p", "yank/paste"}, {"u", "undo"}, {"Ctrl+R", "redo"}, {"gg/G", "start/end"}}
		}
		if compact {
			hints = []keyHint{{"Esc", "normal"}, {"Tab", "field"}}
			if m.vim.normal {
				hints = []keyHint{{"i", "insert"}, {"hjkl", "move"}, {"u", "undo"}}
			}
		}
	}
	if m.confirm != "" {
		hints = []keyHint{{"Esc", "return to editing"}}
	}
	badge := p.accent.Bold(true).Background(p.selectedBG).Render(" " + mode + " ")
	if m.prefs.VimBindings && m.vim.normal && (m.vim.count > 0 || m.vim.pending != "") {
		pending := m.vim.pending
		if m.vim.count > 0 {
			pending = strconv.Itoa(m.vim.count) + pending
		}
		badge += " " + p.label.Bold(true).Render(pending)
	}
	modeRows := m.composeHintRows(width, badge, hints)
	// Reserve the same space for Insert/Normal/Off so mode switches don't move
	// the text being edited. Short terminals keep the essential keys in one row.
	reserved := 2
	if width < 60 {
		reserved = 3
	}
	if compact {
		reserved = 1
	}
	for len(modeRows) < reserved {
		modeRows = append(modeRows, "")
	}
	return strings.Join(append(rows, modeRows...), "\n")
}

func (m Model) composeBottom(width int) string {
	p := themeStyles()
	status, style := m.status, p.quiet
	if m.failure {
		style = p.warning
	}
	if m.busy {
		status = m.spin.View() + " " + status
	}
	if m.confirm == "send" {
		status, style = "Send this message?", p.accent
		if !m.online {
			status = "Queue until online on this device?"
		}
	} else if m.confirm == "draft" {
		status, style = "Keep this draft?", p.accent
	}
	attachments := fmt.Sprintf("%d attachments · Ctrl+N recipients · Ctrl+A account", len(m.draftFiles))
	gap := "\n\n"
	if m.height < 26 {
		attachments = fmt.Sprintf("%d attachments · Ctrl+K actions", len(m.draftFiles))
		gap = "\n"
	}
	return p.link.Render(m.wrap(attachments, width)) + "\n" + style.Render(m.wrap(status, width)) + gap + m.composeFooter(width)
}

func (m Model) composePadding() int {
	if m.height < 26 {
		return 0
	}
	return 1
}

func (m Model) composeBodyHeight(bottom string) int {
	// Nine fixed header rows plus the border and vertical padding. Status can
	// wrap (for example a draft conflict); it must not push the mode row offscreen.
	return max(1, m.height-9-lipgloss.Height(bottom)-2-2*m.composePadding())
}
