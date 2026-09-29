package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

type spaceHoldState struct {
	started   time.Time
	cancelled bool
	recording bool
	session   *composeDictation
}

type spaceHoldPoll struct {
	hold    *spaceHoldState
	pressed bool
	err     error
}

const spacePollInterval = 25 * time.Millisecond

func (m Model) textInputActive() bool {
	if m.mode == "setup" || m.mode == "compose" {
		return true
	}
	if m.searching || m.readerFind.editing {
		return true
	}
	if m.menu.kind == "" {
		return false
	}
	return m.menu.editing || m.menu.editingNumber || strings.HasPrefix(m.menu.kind, "edit-")
}

func (m *Model) beginSpaceHold() tea.Cmd {
	hold := &spaceHoldState{started: time.Now()}
	m.spaceHold = hold
	m.setStatus("Hold Space to dictate · release to stop", false)
	return m.pollSpaceHold(hold)
}

func (m Model) pollSpaceHold(hold *spaceHoldState) tea.Cmd {
	key := m.spaceKey
	return func() tea.Msg {
		time.Sleep(spacePollInterval)
		if key == nil {
			return spaceHoldPoll{hold: hold, err: fmt.Errorf("physical Space polling is unavailable; use Alt+D")}
		}
		pressed, err := key.Pressed()
		return spaceHoldPoll{hold: hold, pressed: pressed, err: err}
	}
}

func (m *Model) acceptSpaceHold(v spaceHoldPoll) tea.Cmd {
	if m.spaceHold != v.hold {
		return nil
	}
	if v.err != nil {
		if v.hold.recording && m.dictation != nil {
			m.dictationPhase = "cancelling"
			m.dictation.cancel()
			m.setStatus("Dictation cancelled: "+v.err.Error(), true)
			return m.dictation.next
		}
		m.spaceHold = nil
		m.setStatus("Hold dictation unavailable: "+v.err.Error(), true)
		return m.insertTextInput(" ")
	}
	if v.pressed {
		if !v.hold.cancelled && !v.hold.recording && time.Since(v.hold.started) >= time.Duration(m.prefs.DictationHoldMS)*time.Millisecond {
			v.hold.recording = true
			cmd := m.startDictation()
			v.hold.session = m.dictation
			return tea.Batch(cmd, m.pollSpaceHold(v.hold))
		}
		return m.pollSpaceHold(v.hold)
	}
	if v.hold.recording && m.dictation != nil {
		if m.dictationPhase == "recording" {
			m.dictationPhase = "transcribing"
			m.setStatus("Voxtype is transcribing…", false)
			close(m.dictation.stop)
		} else if m.dictationPhase == "starting" {
			m.dictationPhase = "cancelling"
			m.setStatus("Cancelling dictation…", false)
			m.dictation.cancel()
		}
		m.spaceHold = nil
		return m.dictation.next
	}
	m.spaceHold = nil
	if !v.hold.cancelled {
		return m.insertTextInput(" ")
	}
	return nil
}

func (m *Model) cancelSpaceHold() {
	if m.spaceHold != nil {
		m.spaceHold.cancelled = true
		m.setStatus("Space dictation cancelled", false)
	}
}

func (m *Model) insertTextInput(text string) tea.Cmd {
	var cmd tea.Cmd
	switch {
	case m.mode == "setup":
		m.inputs[m.field], cmd = insertTextIntoInput(m.inputs[m.field], text)
	case m.mode == "compose":
		cmd = m.updateComposeField(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text), Paste: true})
	case m.searching:
		m.search, cmd = insertTextIntoInput(m.search, text)
	case m.readerFind.editing:
		m.readerFind.input, cmd = insertTextIntoInput(m.readerFind.input, text)
	case m.menu.editingNumber:
		m.menu.numberInput, cmd = insertTextIntoInput(m.menu.numberInput, text)
	case m.menu.editing || strings.HasPrefix(m.menu.kind, "edit-"):
		m.menu.filter, cmd = insertTextIntoInput(m.menu.filter, text)
	}
	return cmd
}

func insertTextIntoInput(input textinput.Model, text string) (textinput.Model, tea.Cmd) {
	return input.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text), Paste: true})
}
