package ui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

type composeCloseOption struct {
	title       string
	detail      string
	key         string
	destructive bool
}

func (m Model) composeCloseOptions() []composeCloseOption {
	if m.draftOriginal != nil {
		return []composeCloseOption{
			{title: "Save changes", detail: "Save your edits to this draft and return to mail", key: "s"},
			{title: "Discard changes", detail: "Drop your edits and keep the previously saved draft", key: "d", destructive: true},
			{title: "Keep writing", detail: "Return to the composer", key: "Esc"},
		}
	}
	return []composeCloseOption{
		{title: "Save draft", detail: "Save this message as a draft and return to mail", key: "s"},
		{title: "Discard & close", detail: "Close the composer without saving", key: "d", destructive: true},
		{title: "Keep writing", detail: "Return to the composer", key: "Esc"},
	}
}

// confirmCloseKey handles keyboard navigation and hotkeys in the close/discard popup.
func (m *Model) confirmCloseKey(key string) tea.Cmd {
	options := m.composeCloseOptions()
	count := len(options)
	switch key {
	case "esc":
		m.confirm = confirmNone
		m.confirmChoice = 0
		return nil
	case "up", "k", "shift+tab":
		m.confirmChoice = (m.confirmChoice - 1 + count) % count
		return nil
	case "down", "j", "tab":
		m.confirmChoice = (m.confirmChoice + 1) % count
		return nil
	case "s", "S":
		return m.runComposeCloseOption(0)
	case "d", "D", "ctrl+d":
		return m.runComposeCloseOption(1)
	case "enter", " ":
		return m.runComposeCloseOption(m.confirmChoice)
	}
	return nil
}

func (m *Model) runComposeCloseOption(choice int) tea.Cmd {
	switch choice {
	case 0:
		m.confirmChoice = 0
		return m.saveDraft()
	case 1:
		if err := m.discardDraft(); err != nil {
			m.setStatus(err.Error(), true)
			return nil
		}
		m.confirm = confirmNone
		m.confirmChoice = 0
		m.mode = modeMail
		hadOriginal := m.draftOriginal != nil
		draftID := m.draftID
		m.clearComposeBuffers()
		if hadOriginal {
			m.setStatus("Changes discarded · draft kept as it was", false)
		} else {
			m.setStatus("Unsaved changes discarded", false)
		}
		return m.syncDraftCmd(draftID)
	case 2:
		m.confirm = confirmNone
		m.confirmChoice = 0
	}
	return nil
}

func (m *Model) composeCloseMouse(v mouseMsg, t target) tea.Cmd {
	count := len(m.composeCloseOptions())
	switch {
	case v.Button == tea.MouseWheelDown:
		m.confirmChoice = (m.confirmChoice + 1) % count
	case v.Button == tea.MouseWheelUp:
		m.confirmChoice = (m.confirmChoice - 1 + count) % count
	case v.Button == tea.MouseLeft && t.kind == "composeClose":
		if t.index >= 0 && t.index < count {
			m.confirmChoice = t.index
			return m.runComposeCloseOption(t.index)
		}
	case v.Button == tea.MouseLeft && t.kind != "composeCloseBox":
		m.confirm = confirmNone
		m.confirmChoice = 0
	}
	return nil
}

// composeClosePopup floats a centered modal dialog over the dimmed composer
// asking whether to save the draft, discard and close, or keep writing.
func (m Model) composeClosePopup(base string) (string, zones) {
	p := themeStyles()
	options := m.composeCloseOptions()
	choice := max(0, min(m.confirmChoice, len(options)-1))
	w := min(52, max(36, m.width-10))

	title := "Keep this draft?"
	subtitle := "Save this message as a draft, or discard and close."
	if m.draftOriginal != nil {
		title = "Keep your changes?"
		subtitle = "Save your edits, or discard them and keep the original."
	}

	var cardZones zones
	rows := []string{
		p.accent.Bold(true).Render(m.clip(title, w)),
	}
	for _, line := range strings.Split(m.wrap(subtitle, w), "\n") {
		rows = append(rows, p.quiet.Render(line))
	}
	rows = append(rows, "")

	const keyCol = 5
	for i, opt := range options {
		selected := i == choice
		prefix, titleStyle, keyStyle := "  ", p.normal, p.accent
		if opt.destructive {
			keyStyle = p.warning
		}
		if selected {
			prefix, titleStyle = "› ", p.strong
			if opt.destructive {
				titleStyle = p.warning.Bold(true)
			}
		}
		label := titleStyle.Render(m.clip(opt.title, w-keyCol-4))
		badge := strings.Repeat(" ", max(0, keyCol-lipgloss.Width(opt.key))) + opt.key
		line := prefix + label + strings.Repeat(" ", max(1, w-keyCol-lipgloss.Width(prefix+label))) + keyStyle.Render(badge)
		if selected {
			line = fillSurface(line, p.selectedBG, w)
		}
		// Inside the border (x=1, y=1+len(rows)), spanning the left/right padding.
		cardZones.add(fmt.Sprintf("composeClose:%d", i), 1, 1+len(rows), w+2, 1, zPopupRow)
		rows = append(rows, line)
	}

	rows = append(rows, p.quiet.Render(strings.Repeat("─", w)))
	rows = append(rows, p.normal.Render(m.clip(options[choice].detail, w)))
	if m.failure && m.status != "" {
		rows = append(rows, p.warning.Render(m.clip(m.status, w)))
	}
	hintLines := m.keyLines([]keyHint{
		{"↑/↓", "choose"},
		{"Enter", "confirm"},
		{"s", "save"},
		{"d", "discard"},
		{"Esc", "cancel"},
	}, w)
	rows = append(rows, hintLines...)

	card := lipgloss.NewStyle().
		Width(w+4).
		Padding(0, 1).
		Border(lipgloss.RoundedBorder()).
		BorderForeground(p.accent.GetForeground()).
		Render(strings.Join(rows, "\n"))

	cardW, cardH := lipgloss.Width(card), lipgloss.Height(card)
	x := max(0, (m.width-cardW)/2)
	y := max(0, (m.height-cardH)/2)

	var all zones
	all.add("composeCloseBox", x, y, cardW, cardH, zPane)
	all.place(x, y, cardZones)

	screen := lipgloss.NewCanvas(m.width, m.height).Compose(lipgloss.NewCompositor(
		lipgloss.NewLayer(dimmed(base)),
		lipgloss.NewLayer(card).X(x).Y(y).Z(1),
	)).Render()
	return screen, all
}
