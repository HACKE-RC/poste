package ui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"poste/internal/account"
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
	m.search.TextStyle, m.search.PromptStyle, m.search.PlaceholderStyle = s.normal, s.accent, s.quiet
	m.readerFind.input.TextStyle, m.readerFind.input.PromptStyle, m.readerFind.input.PlaceholderStyle = s.normal, s.accent, s.quiet
	for i := range m.inputs {
		m.inputs[i].TextStyle, m.inputs[i].PromptStyle, m.inputs[i].PlaceholderStyle = s.normal, s.accent, s.quiet
	}
	for i := range m.compose {
		m.compose[i].TextStyle, m.compose[i].PromptStyle, m.compose[i].PlaceholderStyle = s.normal, s.accent, s.quiet
	}
	m.body.FocusedStyle.Text, m.body.BlurredStyle.Text = s.normal, s.normal
	m.body.FocusedStyle.Placeholder, m.body.BlurredStyle.Placeholder = s.quiet, s.quiet
	m.body.FocusedStyle.CursorLine = s.normal
}

func (m *Model) themeKey(k tea.KeyMsg) tea.Cmd {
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
		return tea.Quit
	default:
		return nil
	}
	_ = SetTheme(themes[m.themeChoice].ID)
	m.refreshTheme()
	return nil
}

func (m Model) themeView() string {
	s := themeStyles()
	width := min(54, m.width-12)
	rows := []string{s.accent.Bold(true).Render("Choose your colors"), s.quiet.Render("Live preview · your inbox, your palette"), ""}
	count := max(1, m.height-12)
	start := max(0, m.themeChoice-count+1)
	for i := start; i < min(len(themes), start+count); i++ {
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
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, card)
}

func (m *Model) themeMouse(v tea.MouseMsg) tea.Cmd {
	if v.Button == tea.MouseButtonWheelDown {
		return m.themeKey(tea.KeyMsg{Type: tea.KeyDown})
	}
	if v.Button == tea.MouseButtonWheelUp {
		return m.themeKey(tea.KeyMsg{Type: tea.KeyUp})
	}
	if v.Button != tea.MouseButtonLeft || v.Action != tea.MouseActionPress {
		return nil
	}
	count := max(1, m.height-12)
	visible := min(len(themes), count)
	top := (m.height-visible-9)/2 + 5
	width := min(54, m.width-12) + 6
	left := (m.width - width) / 2
	if v.X < left || v.X >= left+width || v.Y < top || v.Y >= top+visible {
		return nil
	}
	start := max(0, m.themeChoice-count+1)
	m.themeChoice = start + v.Y - top
	_ = SetTheme(themes[m.themeChoice].ID)
	m.refreshTheme()
	return nil
}
