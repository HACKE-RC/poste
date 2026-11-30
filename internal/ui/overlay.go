package ui

import (
	"sort"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
)

// menuKind names a popup. Each kind's behavior is its menuSpec.
type menuKind string

const (
	menuNone menuKind = ""

	menuCommands menuKind = "commands"
	menuHelp     menuKind = "help"

	menuAccounts      menuKind = "accounts"
	menuProviders     menuKind = "providers"
	menuRemoveAccount menuKind = "remove"
	menuEditName      menuKind = "edit-name"
	menuEditSignature menuKind = "edit-signature"

	menuSettings           menuKind = "settings"
	menuAppearance         menuKind = "appearance"
	menuReading            menuKind = "reading"
	menuSync               menuKind = "sync"
	menuNotifications      menuKind = "notifications"
	menuComposing          menuKind = "composing"
	menuDictation          menuKind = "dictation"
	menuEditNotifyHours    menuKind = "edit-notify-hours"
	menuEditDictationModel menuKind = "edit-dictation-model"
	menuEditEditor         menuKind = "edit-editor"
	menuRemoveBackground   menuKind = "remove-background"

	menuSelection   menuKind = "selection"
	menuMove        menuKind = "move"
	menuLabels      menuKind = "labels"
	menuEditLabel   menuKind = "edit-label"
	menuDeleteLabel menuKind = "delete-label"
	menuHistory     menuKind = "history"
	menuSearches    menuKind = "searches"
	menuEditSearch  menuKind = "edit-search"

	menuDrafts       menuKind = "drafts"
	menuOutbox       menuKind = "outbox"
	menuDeleteDraft  menuKind = "delete-draft"
	menuFiles        menuKind = "files"
	menuComposeFiles menuKind = "composefiles"
	menuRecipients   menuKind = "recipients"

	menuReminders        menuKind = "reminders"
	menuReminderTimes    menuKind = "reminder-times"
	menuEditReminderTime menuKind = "edit-reminder-time"
	menuReminderActions  menuKind = "reminder-actions"
)

// overlay is the open popup. The zero value means none is open.
type overlay struct {
	kind          menuKind
	cursor        int
	filter        textinput.Model // the row filter, or a prompt's text
	numberInput   textinput.Model
	editing       bool // typing into the filter
	editingNumber bool // typing a number into the row named by target
	target        string
	fromMailbox   bool // delete-draft opened from a Drafts-mailbox row, not the draft list
	allKeys       bool // the keyboard guide lists every key, not only those that apply here
	// statusSeq is Model.statusSeq when the popup opened. Only statuses set
	// after that belong to the popup; earlier ones (e.g. a mail refresh) don't.
	statusSeq int
}

type menuItem struct{ id, group, title, detail, key string }

// menuSpec is everything one kind of popup contributes. The controller below
// and the view own what popups share: the filter, row navigation and layout.
type menuSpec struct {
	title   string
	heading func(Model) string              // a title that depends on state; overrides title
	context func(m Model, width int) string // the rendered line under the title
	hints   func(Model) []keyHint           // nil: the defaults for a list or a prompt
	parent  menuKind                        // where Esc leads; menuNone closes the popup
	width   int                             // 0: the standard width

	// A list popup.
	items    func(Model) []menuItem
	cursor   func(Model) int                // the row selected on opening
	choose   func(*Model, menuItem) tea.Cmd // Enter, or a click on a row
	key      func(*Model, string) tea.Cmd   // the popup's own shortcuts, tried after navigation keys
	sideways func(*Model, string) tea.Cmd   // ←/→ and h/l, where they mean something
	hotkeys  bool                           // a row's key label chooses that row
	catalog  bool                           // rows grouped under headings, no status line
	palette  bool                           // opens typing into its search; matches are ranked

	// A row edited in place takes keys before the list does, and renders its
	// own value cell.
	capture func(*Model, tea.KeyPressMsg) (tea.Cmd, bool)
	value   func(Model, menuItem) (string, bool)

	// A prompt popup takes one line of text instead of listing rows. Enter
	// calls save; Esc returns to parent.
	save func(*Model) tea.Cmd
}

// hints is a fixed set of key hints.
func hints(list ...keyHint) func(Model) []keyHint {
	return func(Model) []keyHint { return list }
}

func (k menuKind) spec() menuSpec {
	switch k {
	case menuCommands:
		return commandsMenu()
	case menuHelp:
		return helpMenu()
	case menuAccounts:
		return accountsMenu()
	case menuProviders:
		return providersMenu()
	case menuRemoveAccount:
		return removeAccountMenu()
	case menuEditName:
		return identityPrompt("Account name")
	case menuEditSignature:
		return identityPrompt("Signature")
	case menuSettings:
		return settingsMenu()
	case menuEditNotifyHours:
		return quietHoursPrompt()
	case menuEditDictationModel:
		return dictationModelPrompt()
	case menuEditEditor:
		return editorPrompt()
	case menuRemoveBackground:
		return removeBackgroundMenu()
	case menuSelection:
		return selectionMenu()
	case menuMove:
		return moveMenu()
	case menuLabels:
		return labelsMenu()
	case menuEditLabel:
		return labelPrompt()
	case menuDeleteLabel:
		return deleteLabelMenu()
	case menuHistory:
		return historyMenu()
	case menuSearches:
		return searchesMenu()
	case menuEditSearch:
		return searchPrompt()
	case menuDrafts:
		return draftsMenu(false)
	case menuOutbox:
		return draftsMenu(true)
	case menuDeleteDraft:
		return deleteDraftMenu()
	case menuFiles:
		return filesMenu()
	case menuComposeFiles:
		return composeFilesMenu()
	case menuRecipients:
		return recipientsMenu()
	case menuReminders:
		return remindersMenu()
	case menuReminderTimes:
		return reminderTimesMenu()
	case menuEditReminderTime:
		return reminderTimePrompt()
	case menuReminderActions:
		return reminderActionsMenu()
	}
	if section, ok := settingsSectionFor(k); ok {
		return settingsSectionMenu(section)
	}
	return menuSpec{}
}

func (m *Model) openMenu(kind menuKind) {
	if kind == menuLabels && !m.hasLabels() {
		// Outlook and plain IMAP file mail in folders; there are no labels.
		kind = menuMove
	}
	spec := kind.spec()
	styles := themeStyles()
	input := textinput.New()
	input.Prompt = "/ "
	input.Placeholder = "Filter…"
	input.CharLimit = 200
	input.SetVirtualCursor(false)
	styleInput(&input, styles)
	if spec.palette {
		input.Prompt = "› "
		input.Placeholder = "Search actions or shortcuts…"
	}
	if spec.palette || spec.save != nil {
		input.Focus()
	}
	m.menu = overlay{kind: kind, filter: input, editing: spec.palette, statusSeq: m.statusSeq}
	if spec.cursor != nil {
		m.menu.cursor = spec.cursor(*m)
	}
	m.imageProtocol = ClearImages()
}

// openPrompt opens a prompt popup about target, with value to edit.
func (m *Model) openPrompt(kind menuKind, target, value string) {
	m.openMenu(kind)
	m.menu.target = target
	m.menu.filter.SetValue(value)
}

// menuItems is the popup's rows, narrowed by what has been typed into its
// filter. The palette ranks its matches; other popups keep their order.
func (m Model) menuItems() []menuItem {
	spec := m.menu.kind.spec()
	if spec.items == nil {
		return nil
	}
	items := spec.items(m)
	query := strings.ToLower(strings.TrimSpace(m.menu.filter.Value()))
	if query == "" {
		return items
	}
	score := func(item menuItem) int {
		if strings.Contains(strings.ToLower(item.title+" "+item.group+" "+item.detail+" "+item.key), query) {
			return 0
		}
		return -1
	}
	if spec.palette {
		score = func(item menuItem) int { return commandMatchScore(item, query) }
	}
	type match struct {
		item  menuItem
		score int
	}
	var matches []match
	for _, item := range items {
		if s := score(item); s >= 0 {
			matches = append(matches, match{item, s})
		}
	}
	sort.SliceStable(matches, func(i, j int) bool { return matches[i].score < matches[j].score })
	var found []menuItem
	for _, hit := range matches {
		found = append(found, hit.item)
	}
	return found
}

// menuSelection is the row under the cursor.
func (m Model) menuSelection() (menuItem, bool) {
	items := m.menuItems()
	if len(items) == 0 {
		return menuItem{}, false
	}
	return items[min(m.menu.cursor, len(items)-1)], true
}

func (m *Model) moveMenuCursor(delta int) {
	last := max(0, len(m.menuItems())-1)
	m.menu.cursor = max(0, min(last, m.menu.cursor+delta))
}

func (m *Model) menuKey(k tea.KeyPressMsg) tea.Cmd {
	key := k.String()
	if key == "ctrl+c" {
		return m.quit()
	}
	spec := m.menu.kind.spec()
	if spec.save != nil {
		return m.promptKey(spec, k)
	}
	if spec.capture != nil {
		if cmd, handled := spec.capture(m, k); handled {
			return cmd
		}
	}
	if m.menu.editing {
		return m.filterKey(spec, k)
	}
	if spec.hotkeys {
		for i, item := range m.menuItems() {
			if item.key != "" && key == item.key {
				m.menu.cursor = i
				return m.chooseMenu()
			}
		}
	}
	switch key {
	case "esc":
		// A popup opened from the sign-in form closes back to the form.
		if spec.parent != menuNone && m.mode != modeSetup {
			m.openMenu(spec.parent)
			return nil
		}
		m.menu = overlay{}
		return m.renderImages()
	case "/":
		m.menu.editing = true
		m.menu.filter.Focus()
		return textinput.Blink
	case "j", "down":
		m.moveMenuCursor(1)
		return nil
	case "k", "up":
		m.menu.cursor = max(0, m.menu.cursor-1)
		return nil
	case "g", "home":
		m.menu.cursor = 0
		return nil
	case "G", "end":
		m.menu.cursor = max(0, len(m.menuItems())-1)
		return nil
	case "left", "right", "h", "l":
		if spec.sideways != nil {
			return spec.sideways(m, key)
		}
		return nil
	case "enter":
		return m.chooseMenu()
	}
	if spec.key != nil {
		return spec.key(m, key)
	}
	return nil
}

func (m *Model) promptKey(spec menuSpec, k tea.KeyPressMsg) tea.Cmd {
	switch k.String() {
	case "esc":
		m.openMenu(spec.parent)
		return nil
	case "enter":
		return spec.save(m)
	}
	var cmd tea.Cmd
	m.menu.filter, cmd = m.menu.filter.Update(k)
	return cmd
}

// filterKey types into the row filter. The palette keeps navigating and
// choosing while it is typed into; other popups leave the filter first.
func (m *Model) filterKey(spec menuSpec, k tea.KeyPressMsg) tea.Cmd {
	key := k.String()
	if spec.palette {
		switch key {
		case "esc":
			m.menu = overlay{}
			return m.renderImages()
		case "enter":
			return m.chooseMenu()
		case "down", "ctrl+n", "tab":
			m.moveMenuCursor(1)
			return nil
		case "up", "ctrl+p", "shift+tab":
			m.menu.cursor = max(0, m.menu.cursor-1)
			return nil
		}
	} else if key == "esc" || key == "enter" {
		m.menu.editing = false
		m.menu.filter.Blur()
		return nil
	}
	var cmd tea.Cmd
	m.menu.filter, cmd = m.menu.filter.Update(k)
	m.menu.cursor = 0
	return cmd
}

func (m *Model) chooseMenu() tea.Cmd {
	item, ok := m.menuSelection()
	spec := m.menu.kind.spec()
	if !ok || spec.choose == nil {
		return nil
	}
	return spec.choose(m, item)
}
