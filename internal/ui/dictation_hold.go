package ui

import (
	"fmt"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

type spaceHoldState struct {
	started   time.Time
	cancelled bool
	session   *dictationSession
}

type spaceHoldPoll struct {
	hold    *spaceHoldState
	pressed bool
	err     error
}

const spacePollInterval = 25 * time.Millisecond

func (m *Model) beginSpaceHold() tea.Cmd {
	hold := &spaceHoldState{started: time.Now()}
	m.spaceHold = hold
	m.setStatus("Hold Space to dictate · release to stop", false)
	return m.pollSpaceHold(hold)
}

func (m Model) pollSpaceHold(hold *spaceHoldState) tea.Cmd {
	key := m.physicalSpaceKey()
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
		m.disableSpaceHold()
		if v.hold.session != nil && m.dictation == v.hold.session {
			m.dictationPhase = dictationCancelling
			m.dictation.cancel()
			m.setStatus("Dictation cancelled: "+v.err.Error(), true)
			return m.dictation.next
		}
		m.spaceHold = nil
		m.setStatus("Hold Space unavailable · use Alt+D", false)
		return m.insertTextInput(" ")
	}
	if v.pressed {
		if !v.hold.cancelled && v.hold.session == nil && time.Since(v.hold.started) >= time.Duration(m.prefs.DictationHoldMS)*time.Millisecond {
			cmd := m.startDictation()
			if m.dictation == nil {
				m.spaceHold = nil
				return tea.Batch(cmd, m.insertTextInput(" "))
			}
			v.hold.session = m.dictation
			return tea.Batch(cmd, m.pollSpaceHold(v.hold))
		}
		return m.pollSpaceHold(v.hold)
	}
	if v.hold.session != nil && m.dictation == v.hold.session {
		switch m.dictationPhase {
		case dictationRecording:
			m.dictationPhase = dictationTranscribing
			m.setStatus("Voxtype is transcribing…", false)
			close(m.dictation.stop)
		case dictationStarting:
			m.dictationPhase = dictationCancelling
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

func (m *Model) cancelSpaceHold() tea.Cmd {
	if m.spaceHold == nil {
		return nil
	}
	if m.spaceHold.session != nil && m.dictation == m.spaceHold.session {
		m.dictationPhase = dictationCancelling
		m.setStatus("Cancelling dictation…", false)
		m.dictation.cancel()
		return m.dictation.next
	}
	m.spaceHold.cancelled = true
	m.setStatus("Space dictation cancelled", false)
	return nil
}
