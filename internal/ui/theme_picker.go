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
	// The subject is the letter's title, in the weight the reader gives it.
	subject := m.compose[1].Styles()
	subject.Focused.Text, subject.Blurred.Text = s.strong, s.strong
	m.compose[1].SetStyles(subject)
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

func (m Model) themePopup(base string) (string, zones) {
	s := themeStyles()
	width := min(50, max(34, m.width-12))
	countStr := fmt.Sprintf("%d / %d", min(m.themeChoice+1, len(themes)), len(themes))
	header := s.accent.Bold(true).Render("Choose your colors")
	header += strings.Repeat(" ", max(1, width-lipgloss.Width(header)-len(countStr))) + s.quiet.Render(countStr)
	rows := []string{header, s.quiet.Render("Live preview · your inbox, your palette"), ""}
	count := max(1, min(len(themes), m.height-10))
	start := max(0, m.themeChoice-count+1)
	var cardZones zones
	for i := start; i < min(len(themes), start+count); i++ {
		selected := i == m.themeChoice
		prefix, nameStyle := "  ", s.normal
		if selected {
			prefix, nameStyle = "› ", s.strong
		}
		t := themes[i]
		swatches := ""
		for _, c := range []string{t.Colors[9], t.Colors[10], t.Colors[11], t.Colors[6]} {
			swatches += lipgloss.NewStyle().Foreground(lipgloss.Color(c)).Render("● ")
		}
		name := nameStyle.Render(m.clip(t.Name, max(1, width-lipgloss.Width(swatches)-4)))
		line := prefix + name + strings.Repeat(" ", max(1, width-lipgloss.Width(prefix+name)-lipgloss.Width(swatches))) + swatches
		if selected {
			line = fillSurface(line, s.selectedBG, width)
		}
		cardZones.add(fmt.Sprintf("theme:%d", i), 1, 1+len(rows), width+2, 1, zPopupRow)
		rows = append(rows, line)
	}
	rows = append(rows, s.quiet.Render(strings.Repeat("─", width)))
	rows = append(rows, s.quiet.Render(m.clip("↑/↓ preview · Enter save · Esc cancel", width)))
	card := lipgloss.NewStyle().
		Width(width+4).
		Padding(0, 1).
		Border(lipgloss.RoundedBorder()).
		BorderForeground(s.accent.GetForeground()).
		Render(strings.Join(rows, "\n"))
	cardW, cardH := lipgloss.Width(card), lipgloss.Height(card)
	x := max(0, (m.width-cardW)/2)
	y := max(0, (m.height-cardH)/2)
	var all zones
	all.add("themeBox", x, y, cardW, cardH, zPane)
	all.place(x, y, cardZones)
	// Float over the live (undimmed) mail view so the user sees the palette on their inbox.
	screen := lipgloss.NewCanvas(m.width, m.height).Compose(lipgloss.NewCompositor(
		lipgloss.NewLayer(base),
		lipgloss.NewLayer(card).X(x).Y(y).Z(1),
	)).Render()
	return screen, all
}

func (m *Model) themeMouse(v mouseMsg, t target) tea.Cmd {
	switch {
	case v.Button == tea.MouseWheelDown:
		return m.themeKey(tea.KeyPressMsg{Code: tea.KeyDown})
	case v.Button == tea.MouseWheelUp:
		return m.themeKey(tea.KeyPressMsg{Code: tea.KeyUp})
	case v.Button == tea.MouseLeft && t.kind == "theme":
		if t.index >= 0 && t.index < len(themes) {
			if m.themeChoice == t.index {
				return m.themeKey(tea.KeyPressMsg{Code: tea.KeyEnter})
			}
			m.themeChoice = t.index
			_ = SetTheme(themes[m.themeChoice].ID)
			m.refreshTheme()
		}
	case v.Button == tea.MouseLeft && t.kind != "themeBox":
		return m.themeKey(tea.KeyPressMsg{Code: tea.KeyEscape})
	}
	return nil
}
