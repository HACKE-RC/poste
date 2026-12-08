package ui

import (
	"runtime"
	"sync/atomic"

	"github.com/hacke-rc/poste/internal/keyhold"
)

// keyReleases is set when the terminal reports key releases (the Kitty
// keyboard protocol). Hold Space then follows the terminal's own release
// event instead of polling the keyboard device.
var keyReleases atomic.Bool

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
	return m.dictationRuntime != nil && (keyReleases.Load() || (runtime.GOOS == "linux" && !m.dictationRuntime.spaceHoldUnavailable))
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
