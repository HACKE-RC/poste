package ui

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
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
	if indicator := m.dictationIndicator(); indicator != "" {
		status, style = indicator, p.accent
	}
	// Prompts ask the question here; their keys replace the composer's on the
	// key line below.
	if m.confirm == confirmSend {
		status, style = "Send this message?", p.accent
		if !m.online {
			status = "Queue this message until you are online?"
		}
		if m.mentionsMissingAttachment() {
			status, style = "The message mentions an attachment, but no file is attached. "+status, p.warning
		}
	} else if m.confirm == confirmSendConflict {
		status, style = "The server copy of this draft changed or was removed. Send your version and leave that copy as it is?", p.warning
		if !m.online {
			status = "The server copy of this draft changed or was removed. Queue your version until online and leave that copy as it is?"
		}
	} else if m.confirm == confirmDraft {
		status, style = "Keep this draft?", p.accent
		if m.draftOriginal != nil {
			status = "Keep your changes to this draft?"
		}
	}
	attachments := fmt.Sprintf("%d attachments", len(m.draftFiles))
	keys := m.composeKeyLines(width)
	// Reserve the rows the editing keys need, so a prompt never moves the body.
	editing := m
	editing.confirm = confirmNone
	editing.dictation = nil
	for len(keys) < len(editing.composeKeyLines(width)) {
		keys = append(keys, "")
	}
	return p.link.Render(attachments) + "\n" + style.Render(m.wrap(status, width)) + "\n" + strings.Join(keys, "\n")
}

// composeKeys are the composer's own shortcuts. Vim editing keys stay in
// help; a confirmation prompt shows only its answers.
func (m Model) composeKeys() []keyHint {
	if m.spaceHold != nil {
		return []keyHint{{"release Space", "dictate"}, {"Esc", "cancel"}}
	}
	if m.dictation != nil && !m.dictationClosing {
		if m.dictationPhase == dictationRecording {
			return []keyHint{{"Alt+D", "transcribe"}, {"Esc", "cancel"}}
		}
		return []keyHint{{"Esc", "cancel"}}
	}
	switch m.confirm {
	case "send", "send-conflict":
		verb := "send"
		if !m.online {
			verb = "queue"
		}
		if m.confirm == confirmSendConflict {
			verb += " yours"
		}
		return []keyHint{{"Y/Enter", verb}, {"Esc", "cancel"}}
	case "draft":
		if m.draftOriginal != nil {
			return []keyHint{{"s/Enter", "save"}, {"d", "discard changes"}, {"Esc", "cancel"}}
		}
		return []keyHint{{"s/Enter", "save"}, {"d", "discard"}, {"Esc", "cancel"}}
	}
	closeKey := keyHint{"Esc", "close"}
	if m.prefs.VimBindings {
		closeKey = keyHint{"^C", "close"}
	}
	send := keyHint{"^X", "send"}
	if m.fullKeys {
		send.key = "⇧Enter"
	}
	// Most useful first: composeKeyLines drops from the end on small screens.
	return []keyHint{send, {"^S", "save & close"}, {"^O", "attach"}, {"Alt+D", "dictate"}, {"^N", "contacts"}, {"Tab", "next field"}, {"^D", "files"}, {"^A", "from"}, closeKey}
}

// composeKeyLines keeps the key block to two rows (one on short terminals) so
// it never crowds out the message body. Less useful hints go first; the last
// hint (close or cancel) always stays.
func (m Model) composeKeyLines(width int) []string {
	rows := 2
	if m.height < 22 {
		rows = 1
	}
	hints := m.composeKeys()
	for {
		lines := m.keyLines(hints, width)
		if len(lines) <= rows || len(hints) <= 2 {
			return lines
		}
		hints = append(append([]keyHint(nil), hints[:len(hints)-2]...), hints[len(hints)-1])
	}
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
	switch {
	case m.vim.visual == "v":
		return "VISUAL"
	case m.vim.visual == "V":
		return "VISUAL LINE"
	case m.vim.normal:
		return "NORMAL"
	}
	return "INSERT"
}
