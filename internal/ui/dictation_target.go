package ui

import (
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
)

type dictationTargetKind uint8

const (
	dictationTargetSetup dictationTargetKind = iota + 1
	dictationTargetCompose
	dictationTargetSearch
	dictationTargetReaderFind
	dictationTargetMenuNumber
	dictationTargetMenuFilter
)

type dictationTarget struct {
	kind           dictationTargetKind
	menu           menuKind
	field          int
	draftID, email string
	before         vimSnapshot
}

func (m Model) activeDictationTarget() (dictationTarget, bool) {
	text, cursor := "", 0
	target := dictationTarget{field: m.composeField, draftID: m.draftID, email: m.email}
	switch {
	case m.mode == modeSetup && !m.setupChoosing && !m.microsoftSetup && !m.browserOAuthSetup && m.field >= 0 && m.field < len(m.inputs) && !isSetupPasswordField(m.field):
		target.kind, text, cursor = dictationTargetSetup, m.inputs[m.field].Value(), m.inputs[m.field].Position()
		target.field = m.field
	case m.mode == modeCompose:
		target.kind = dictationTargetCompose
		text, cursor = m.vimText()
	case m.searching:
		target.kind, text, cursor = dictationTargetSearch, m.search.Value(), m.search.Position()
	case m.readerFind.editing:
		target.kind, text, cursor = dictationTargetReaderFind, m.readerFind.input.Value(), m.readerFind.input.Position()
	case m.menu.editingNumber:
		target.kind, target.menu, text, cursor = dictationTargetMenuNumber, m.menu.kind, m.menu.numberInput.Value(), m.menu.numberInput.Position()
	case m.menu.editing || m.menu.kind.spec().save != nil:
		target.kind, target.menu, text, cursor = dictationTargetMenuFilter, m.menu.kind, m.menu.filter.Value(), m.menu.filter.Position()
	default:
		return dictationTarget{}, false
	}
	target.before = vimSnapshot{text, cursor}
	return target, true
}

func (m Model) textInputActive() bool {
	_, ok := m.activeDictationTarget()
	return ok
}

func (m *Model) insertTextInput(text string) tea.Cmd {
	target, ok := m.activeDictationTarget()
	if !ok {
		return nil
	}
	return m.insertTextAt(target.kind, text)
}

func (m *Model) insertTextAt(kind dictationTargetKind, text string) tea.Cmd {
	var cmd tea.Cmd
	switch kind {
	case dictationTargetSetup:
		m.inputs[m.field], cmd = insertTextIntoInput(m.inputs[m.field], text)
	case dictationTargetCompose:
		cmd = m.updateComposeField(tea.PasteMsg{Content: text})
	case dictationTargetSearch:
		m.search, cmd = insertTextIntoInput(m.search, text)
	case dictationTargetReaderFind:
		m.readerFind.input, cmd = insertTextIntoInput(m.readerFind.input, text)
	case dictationTargetMenuNumber:
		m.menu.numberInput, cmd = insertTextIntoInput(m.menu.numberInput, text)
	case dictationTargetMenuFilter:
		m.menu.filter, cmd = insertTextIntoInput(m.menu.filter, text)
	}
	return cmd
}

func insertTextIntoInput(input textinput.Model, text string) (textinput.Model, tea.Cmd) {
	return input.Update(tea.PasteMsg{Content: text})
}
