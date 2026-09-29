package ui

import "poste/internal/keyhold"

type dictationRuntime struct {
	spaceKey             *keyhold.SpaceKey
	spaceHoldUnavailable bool
}

func newDictationRuntime() *dictationRuntime {
	return &dictationRuntime{spaceKey: keyhold.New()}
}

func (m Model) physicalSpaceKey() *keyhold.SpaceKey {
	if m.dictationRuntime == nil {
		return nil
	}
	return m.dictationRuntime.spaceKey
}

func (m Model) spaceHoldAvailable() bool {
	return m.dictationRuntime != nil && !m.dictationRuntime.spaceHoldUnavailable
}

func (m *Model) disableSpaceHold() {
	if m.dictationRuntime != nil {
		m.dictationRuntime.spaceHoldUnavailable = true
	}
}

func (m *Model) enableSpaceHold() {
	if m.dictationRuntime != nil {
		m.dictationRuntime.spaceHoldUnavailable = false
	}
}
