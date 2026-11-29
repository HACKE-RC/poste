package ui

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/textinput"

	"github.com/hacke-rc/poste/internal/account"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

func (m *Model) openThemes() {
	m.themePicker = true
	m.themeBefore = themeStyles().theme.ID
	for i, t := range themes {
		if t.ID == m.themeBefore {
			m.themeChoice = i
		}
	}
}

func (m *Model) refreshTheme() {
	s := themeStyles()
	m.spin.Style = s.accent
	m.html.styledSource = ""
	m.updateBody()
	styleInput(&m.search, s)
	styleInput(&m.readerFind.input, s)
	for i := range m.inputs {
		styleInput(&m.inputs[i], s)
	}
	for i := range m.compose {
		styleInput(&m.compose[i], s)
	}
	body := m.body.Styles()
	body.Focused.Text, body.Blurred.Text = s.normal, s.normal
	body.Focused.Placeholder, body.Blurred.Placeholder = s.quiet, s.quiet
	body.Focused.CursorLine = s.normal
	body.Cursor.Color = s.paper
	m.body.SetStyles(body)
}

// styleInput gives a text input the theme's text, prompt, placeholder and
// cursor colors, focused or not.
func styleInput(input *textinput.Model, s *paletteStyles) {
	styles := input.Styles()
	for _, state := range []*textinput.StyleState{&styles.Focused, &styles.Blurred} {
		state.Text, state.Prompt, state.Placeholder = s.normal, s.accent, s.quiet
	}
	styles.Cursor.Color = s.paper
	input.SetStyles(styles)
}

func (m *Model) themeKey(k tea.KeyPressMsg) tea.Cmd {
	switch k.String() {
	case "j", "down":
		m.themeChoice = min(len(themes)-1, m.themeChoice+1)
	case "k", "up":
		m.themeChoice = max(0, m.themeChoice-1)
	case "g", "home":
		m.themeChoice = 0
	case "G", "end":
		m.themeChoice = len(themes) - 1
	case "enter":
		m.prefs.Theme = themes[m.themeChoice].ID
		if err := account.SavePreferences(m.prefs); err != nil {
			m.setStatus("Could not save theme: "+err.Error(), true)
			m.themePicker = false
			return nil
		}
		m.themePicker = false
		m.setStatus("Theme saved · "+themes[m.themeChoice].Name+" · T change", false)
		if m.html.original {
			return m.renderHTML()
		}
		return nil
	case "esc", "T":
		_ = SetTheme(m.themeBefore)
		m.refreshTheme()
		m.themePicker = false
		if m.html.original {
			return m.renderHTML()
		}
		return nil
	case "ctrl+c":
		return m.quit()
	default:
		return nil
	}
	_ = SetTheme(themes[m.themeChoice].ID)
	m.refreshTheme()
	return nil
}

func (m Model) themeView() (string, zones) {
	s := themeStyles()
	width := min(54, m.width-12)
	rows := []string{s.accent.Bold(true).Render("Choose your colors"), s.quiet.Render("Live preview · your inbox, your palette"), ""}
	count := max(1, m.height-12)
	start := max(0, m.themeChoice-count+1)
	var rowZones zones
	for i := start; i < min(len(themes), start+count); i++ {
		rowZones.add(fmt.Sprintf("theme:%d", i), 0, len(rows), width, 1, zPopupRow)
		style, prefix := s.normal, "  "
		if i == m.themeChoice {
			style, prefix = s.accent.Bold(true).Background(s.selectedBG), "› "
		}
		t := themes[i]
		label := prefix + t.Name
		label += strings.Repeat(" ", max(1, width-12-lipgloss.Width(label)))
		for _, c := range []string{t.Colors[9], t.Colors[10], t.Colors[11], t.Colors[6]} {
			label += lipgloss.NewStyle().Foreground(lipgloss.Color(c)).Render("● ")
		}
		rows = append(rows, style.Width(width).Render(label))
	}
	rows = append(rows, "", s.quiet.Render("↑/↓ preview · Enter save · Esc cancel"))
	card := lipgloss.NewStyle().Padding(1, 2).Border(lipgloss.RoundedBorder()).BorderForeground(s.line).Render(strings.Join(rows, "\n"))
	// Rows span the card: placed past its border and top padding, widened by
	// the border and side padding.
	cardWidth, cardHeight := lipgloss.Width(card), lipgloss.Height(card)
	var all zones
	for _, z := range rowZones {
		all.add(z.id, (m.width-cardWidth)/2, (m.height-cardHeight)/2+2+z.bounds.Min.Y, cardWidth, 1, zPopupRow)
	}
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, card), all
}

func (m *Model) themeMouse(v mouseMsg, t target) tea.Cmd {
	switch {
	case v.Button == tea.MouseWheelDown:
		return m.themeKey(tea.KeyPressMsg{Code: tea.KeyDown})
	case v.Button == tea.MouseWheelUp:
		return m.themeKey(tea.KeyPressMsg{Code: tea.KeyUp})
	case v.Button == tea.MouseLeft && t.kind == "theme":
		m.themeChoice = t.index
		_ = SetTheme(themes[m.themeChoice].ID)
		m.refreshTheme()
	}
	return nil
}
