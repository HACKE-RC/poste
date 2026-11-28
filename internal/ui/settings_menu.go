package ui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
)

// The Settings popup and its sections edit the settings catalog in settings.go.

func settingsMenu() menuSpec {
	return menuSpec{
		title: "Settings",
		items: func(Model) []menuItem {
			var items []menuItem
			for _, s := range settingsSections {
				items = append(items, menuItem{string(s.id), "SETTINGS", s.title, s.detail, ""})
			}
			return items
		},
		choose: func(m *Model, item menuItem) tea.Cmd {
			m.openMenu(menuKind(item.id))
			return nil
		},
	}
}

func settingsSectionMenu(section settingsSection) menuSpec {
	return menuSpec{
		title:    section.title,
		hints:    Model.settingHints,
		parent:   menuSettings,
		items:    func(m Model) []menuItem { return m.settingItems(section.id) },
		choose:   func(m *Model, item menuItem) tea.Cmd { return m.changeSetting(item.id) },
		sideways: (*Model).cycleSelectedSetting,
		capture:  (*Model).numberSettingKey,
		value:    Model.numberSettingValue,
	}
}

func (m Model) settingHints() []keyHint {
	if m.menu.editingNumber {
		return []keyHint{{"Enter", "save"}, {"Esc", "cancel"}}
	}
	action := keyHint{"Enter", "select"}
	if item, ok := m.menuSelection(); ok {
		switch s, _ := m.findSetting(item.id); {
		case s.toggle != nil:
			action = keyHint{"Enter ←/→", "change"}
		case s.number != nil || s.edit != nil:
			action = keyHint{"Enter", "edit"}
		}
	}
	return []keyHint{action, {"↑/↓", "choose"}, {"Esc", "back"}}
}

// cycleSelectedSetting is ←/→ on a row whose value can be stepped.
func (m *Model) cycleSelectedSetting(string) tea.Cmd {
	item, ok := m.menuSelection()
	if !ok {
		return nil
	}
	if s, _ := m.findSetting(item.id); s.toggle != nil {
		return m.changeSetting(item.id)
	}
	return nil
}

// settingCommands offers the settings as palette commands. IDs are
// namespaced so they cannot collide with mail commands.
func (m Model) settingCommands() []command {
	var list []command
	for _, section := range settingsSections {
		for _, s := range m.settings(section.id) {
			// While composing, expose only in-place preferences. Navigation and
			// service actions must not interrupt or switch the active draft.
			if m.mode == modeCompose && !s.inPlace() {
				continue
			}
			list = append(list, command{
				id:     "setting:" + string(section.id) + ":" + s.id,
				group:  "PERSONALIZE",
				title:  s.title,
				detail: section.title + " · " + s.detail,
				key:    s.value,
				run:    func(m *Model) tea.Cmd { return m.runSettingCommand(section.id, s) },
			})
		}
	}
	return list
}

// runSettingCommand changes a setting from the palette. A number is edited
// in place, so its section opens with the row selected.
func (m *Model) runSettingCommand(section menuKind, s setting) tea.Cmd {
	if s.number != nil {
		m.openMenu(section)
		for i, item := range m.settingItems(section) {
			if item.id == s.id {
				m.menu.cursor = i
				break
			}
		}
	}
	return m.changeSetting(s.id)
}

// Number settings are typed into their own row.

func (m *Model) openNumberSetting(s setting) {
	styles := themeStyles()
	input := textinput.New()
	input.Prompt = ""
	input.Placeholder = strconv.Itoa(*s.number.at(&m.prefs))
	input.CharLimit = 4
	input.SetWidth(max(1, len(input.Placeholder)))
	inputStyles := input.Styles()
	inputStyles.Focused.Text, inputStyles.Focused.Placeholder = styles.strong, styles.quiet
	inputStyles.Cursor.Color = styles.accent.GetForeground()
	input.SetStyles(inputStyles)
	input.Focus()
	m.menu.numberInput = input
	m.menu.editingNumber = true
	m.menu.target = s.id
}

func (m *Model) numberSettingKey(k tea.KeyPressMsg) (tea.Cmd, bool) {
	if !m.menu.editingNumber {
		return nil, false
	}
	switch k.String() {
	case "esc":
		m.closeNumberSetting()
		return nil, true
	case "enter":
		return m.saveNumberSetting(), true
	}
	var cmd tea.Cmd
	m.menu.numberInput, cmd = m.menu.numberInput.Update(k)
	return cmd, true
}

func (m *Model) closeNumberSetting() {
	m.menu.editingNumber = false
	m.menu.numberInput.Blur()
	m.menu.target = ""
}

// numberSettingValue shows the input in place of the row's value while that
// row is being edited.
func (m Model) numberSettingValue(item menuItem) (string, bool) {
	if !m.menu.editingNumber || item.id != m.menu.target {
		return "", false
	}
	input := m.menu.numberInput
	input.SetWidth(max(1, max(len(input.Value()), len(input.Placeholder))))
	value := input.View()
	if s, ok := m.findSetting(item.id); ok && s.number != nil && s.number.unit != "" {
		value += themeStyles().quiet.Render(" " + s.number.unit)
	}
	return value, true
}

func (m *Model) saveNumberSetting() tea.Cmd {
	s, ok := m.findSetting(m.menu.target)
	if !ok || s.number == nil {
		return nil
	}
	field := s.number
	current := field.at(&m.prefs)
	raw := strings.TrimSpace(m.menu.numberInput.Value())
	value, err := strconv.Atoi(raw)
	if raw == "" {
		value, err = *current, nil
	}
	valid := err == nil && (value >= field.min && value <= field.max || field.allowZero && value == 0)
	if !valid {
		rangeText := fmt.Sprintf("%d–%d %s", field.min, field.max, field.unit)
		if field.allowZero && field.min > 0 {
			rangeText = "0 or " + rangeText
		}
		m.setStatus("Enter "+rangeText, true)
		return nil
	}
	before := m.prefs
	*current = value
	cmd := m.persistSettings(before, s)
	if m.failure {
		return cmd
	}
	m.closeNumberSetting()
	m.setStatus("Saved", false)
	return cmd
}

// Text settings are edited in prompt popups.

func (m *Model) openQuietHours() tea.Cmd {
	m.openPrompt(menuEditNotifyHours, "", m.prefs.NotificationQuietStart+"-"+m.prefs.NotificationQuietEnd)
	return nil
}

func quietHoursPrompt() menuSpec {
	return menuSpec{title: "Quiet hours · local time", parent: menuNotifications, save: (*Model).saveQuietHours}
}

func (m *Model) saveQuietHours() tea.Cmd {
	parts := strings.Split(strings.TrimSpace(m.menu.filter.Value()), "-")
	if len(parts) != 2 {
		m.setStatus("Enter quiet hours as HH:MM-HH:MM", true)
		return nil
	}
	for _, part := range parts {
		if _, err := time.Parse("15:04", part); err != nil {
			m.setStatus("Use 24-hour local times: HH:MM-HH:MM", true)
			return nil
		}
	}
	before := m.prefs
	m.prefs.NotificationQuietStart = parts[0]
	m.prefs.NotificationQuietEnd = parts[1]
	s, _ := m.findSetting("notify-hours")
	cmd := m.persistSettings(before, s)
	if !m.failure {
		m.openMenu(menuNotifications)
	}
	return cmd
}

func (m *Model) openDictationModel() {
	m.openPrompt(menuEditDictationModel, "", m.prefs.DictationModel)
	m.menu.filter.Placeholder = "Voxtype model name (empty = daemon config)"
	m.menu.filter.CharLimit = 200
}

func dictationModelPrompt() menuSpec {
	return menuSpec{title: "Voxtype model", parent: menuDictation, save: (*Model).saveDictationModel}
}

func (m *Model) saveDictationModel() tea.Cmd {
	before := m.prefs
	m.prefs.DictationModel = strings.TrimSpace(m.menu.filter.Value())
	s, _ := m.findSetting("dictation-model")
	cmd := m.persistSettings(before, s)
	if m.failure {
		return cmd
	}
	m.openMenu(menuDictation)
	return cmd
}

func (m *Model) openEditorSetting() {
	m.openPrompt(menuEditEditor, "", m.prefs.Editor)
	m.menu.filter.Placeholder = "Editor command, e.g. nvim or code -w (empty = $VISUAL/$EDITOR)"
	m.menu.filter.CharLimit = 200
}

func editorPrompt() menuSpec {
	return menuSpec{title: "Editor", parent: menuComposing, save: (*Model).saveEditorSetting}
}

func (m *Model) saveEditorSetting() tea.Cmd {
	before := m.prefs
	m.prefs.Editor = strings.TrimSpace(m.menu.filter.Value())
	s, _ := m.findSetting("editor")
	cmd := m.persistSettings(before, s)
	if m.failure {
		return cmd
	}
	m.openMenu(menuComposing)
	for i, item := range m.settingItems(menuComposing) {
		if item.id == "editor" {
			m.menu.cursor = i
		}
	}
	return cmd
}
