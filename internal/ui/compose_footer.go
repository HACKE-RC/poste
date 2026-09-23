package ui

import (
	"fmt"

	"github.com/charmbracelet/lipgloss"
)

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
		status, style = "Send? Y / Enter · Esc cancel", p.accent
		if !m.online {
			status = "Queue until online? Y / Enter · Esc cancel"
		}
	} else if m.confirm == "send-conflict" {
		status, style = "The server copy of this draft changed or was removed. Send your version and leave that copy as it is? Y / Enter · Esc cancel", p.warning
		if !m.online {
			status = "The server copy of this draft changed or was removed. Queue your version until online and leave that copy as it is? Y / Enter · Esc cancel"
		}
	} else if m.confirm == "draft" {
		status, style = "Keep draft? s save · d discard · Esc cancel", p.accent
	}
	attachments := fmt.Sprintf("%d attachments", len(m.draftFiles))
	return p.link.Render(attachments) + "\n" + style.Render(m.wrap(status, width))
}

func (m Model) composePadding() int {
	if m.height < 26 {
		return 0
	}
	return 1
}

func (m Model) composeBodyHeight(bottom string) int {
	// Compact the spacer above the body on the shortest supported terminals.
	headerRows := 9
	if m.height < 22 {
		headerRows--
	}
	return max(1, m.height-headerRows-lipgloss.Height(bottom)-3-2*m.composePadding())
}

func (m Model) composeMode() string {
	if !m.prefs.VimBindings {
		return ""
	}
	if m.vim.normal {
		return "NORMAL"
	}
	return "INSERT"
}
