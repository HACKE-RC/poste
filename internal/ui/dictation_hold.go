package ui

import (
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"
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
	if keyReleases.Load() {
		// The terminal reports Space's release; there is nothing to poll.
		// Until the hold is long enough to dictate, Space still counts as held.
		if hold.session != nil {
			return nil
		}
		wait := time.Until(hold.started.Add(time.Duration(m.prefs.DictationHoldMS) * time.Millisecond))
		return tea.Tick(max(wait, 0), func(time.Time) tea.Msg { return spaceHoldPoll{hold: hold, pressed: true} })
	}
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
			m.cancelDictation()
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
		m.stopDictation()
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
		m.cancelDictation()
		return m.dictation.next
	}
	m.spaceHold.cancelled = true
	m.setStatus("Space dictation cancelled", false)
	return nil
}
