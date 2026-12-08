package ui

import (
	"context"
	"errors"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/dictation"
)

type dictationPhase uint8

const (
	dictationIdle dictationPhase = iota
	dictationStarting
	dictationRecording
	dictationTranscribing
	dictationCancelling
)

type dictationSession struct {
	cancel context.CancelFunc
	stop   chan struct{}
	events chan dictationEvent
	done   chan struct{}
	dictationTarget
}

type dictationEvent struct {
	session *dictationSession
	ready   bool
	text    string
	err     error
}

func (s *dictationSession) next() tea.Msg {
	ev, ok := <-s.events
	if !ok {
		return nil
	}
	return ev
}

func (m *Model) startDictation() tea.Cmd {
	if m.prefs.DictationMode == account.DictationOff {
		m.setStatus("Dictation is disabled in Settings → Dictation", false)
		return nil
	}
	if m.dictation != nil {
		m.setStatus("Previous dictation is still stopping", false)
		return nil
	}
	target, ok := m.activeDictationTarget()
	if !ok {
		return nil
	}
	if target.kind == dictationTargetCompose {
		m.vimFinishInsert()
		m.vim.visual, m.vim.pending, m.vim.count = "", "", 0
		target.before.text, target.before.cursor = m.vimText()
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &dictationSession{
		cancel: cancel, stop: make(chan struct{}), events: make(chan dictationEvent, 2), done: make(chan struct{}),
		dictationTarget: target,
	}
	options := dictation.RecordOptions{Model: m.prefs.DictationModel, TranscriptionTimeout: time.Duration(m.prefs.DictationTimeoutSeconds) * time.Second}
	m.dictation, m.dictationPhase = s, dictationStarting
	m.setStatus("Starting Voxtype…", false)
	// Own the worker before returning a command: terminal shutdown can then
	// cancel it even if Bubble Tea has not yet started waiting for its events.
	go func() {
		defer close(s.done)
		defer close(s.events)
		defer cancel()
		text, err := dictation.Record(ctx, s.stop, func() { s.events <- dictationEvent{session: s, ready: true} }, options)
		s.events <- dictationEvent{session: s, text: text, err: err}
	}()
	return s.next
}

func (m *Model) closeComposerDuringDictation() {
	m.spaceHold = nil
	if m.dictation == nil {
		return
	}
	m.dictationClosing = true
	m.cancelDictation()
}

// dictationKeyPressed gives a pending Space hold or an active dictation first
// claim on a key, and starts either one while a text input has focus.
func (m *Model) dictationKeyPressed(v tea.KeyPressMsg) (tea.Cmd, bool) {
	key := v.String()
	if m.spaceHold != nil {
		if key == "esc" || key == "ctrl+c" {
			return m.cancelSpaceHold(), true
		}
		if key == "space" || m.spaceHold.session != nil {
			return nil, true
		}
		// Another key arrived before the hold threshold: treat the Space as
		// ordinary typing so fast typists do not lose the letter after Space.
		cancelled := m.spaceHold.cancelled
		m.spaceHold = nil
		if !cancelled {
			spaceCmd := m.insertTextInput(" ")
			return tea.Batch(spaceCmd, m.keyPressed(v)), true
		}
		return nil, false
	}
	if m.dictation != nil && !m.dictationClosing {
		return m.dictationKey(v), true
	}
	if key != "space" && key != "alt+d" {
		return nil, false
	}
	if m.confirm != confirmNone || m.busy || !m.textInputActive() {
		return nil, false
	}
	if key == "alt+d" {
		return m.startDictation(), true
	}
	if m.dictation == nil && m.prefs.DictationMode == account.DictationHold && m.spaceHoldAvailable() {
		return m.beginSpaceHold(), true
	}
	return nil, false
}

func (m *Model) dictationKey(k tea.KeyPressMsg) tea.Cmd {
	switch k.String() {
	case "alt+d":
		m.stopDictation()
	case "esc", "ctrl+c":
		m.cancelDictation()
	}
	return nil
}

// Only recording owns an open stop channel. Repeated releases or shortcuts
// leave transcribing/cancelling alone, so stop is closed at most once.
func (m *Model) stopDictation() {
	switch m.dictationPhase {
	case dictationRecording:
		m.dictationPhase = dictationTranscribing
		m.setStatus("Voxtype is transcribing…", false)
		close(m.dictation.stop)
	case dictationStarting:
		m.cancelDictation()
	}
}

func (m *Model) cancelDictation() {
	m.dictationPhase = dictationCancelling
	m.setStatus("Cancelling dictation…", false)
	m.dictation.cancel()
}

func (m *Model) acceptDictation(v dictationEvent) tea.Cmd {
	if v.session == nil || v.session != m.dictation {
		return nil
	}
	if v.ready {
		if m.dictationPhase == dictationStarting {
			m.dictationPhase = dictationRecording
			m.setStatus("Recording · speak now", false)
		}
		return v.session.next
	}
	closing := m.dictationClosing
	cancelled := m.dictationPhase == dictationCancelling || errors.Is(v.err, context.Canceled)
	if m.spaceHold != nil && m.spaceHold.session == v.session {
		m.spaceHold = nil
	}
	m.dictation, m.dictationPhase = nil, dictationIdle
	m.dictationClosing = false
	if cancelled {
		if !closing {
			m.setStatus("Dictation cancelled", false)
		}
		return nil
	}
	if v.err != nil {
		m.setStatus("Dictation: "+v.err.Error(), true)
		return nil
	}
	if strings.TrimSpace(v.text) == "" {
		m.setStatus("No speech detected", false)
		return nil
	}
	s := v.session
	current, ok := m.activeDictationTarget()
	if !ok || current != s.dictationTarget {
		m.setStatus("Dictation discarded: the destination changed", true)
		return nil
	}
	// Paste directly into the active field, never through Vim's command
	// interpreter. Composer insertions also become one undo step.
	cmd := m.insertTextInput(v.text)
	if s.kind == dictationTargetCompose {
		after, pos := m.vimText()
		if m.prefs.VimBindings && after != s.before.text {
			m.vimRemember(s.before)
			if m.vim.normal {
				m.vimSet(after, max(0, pos-1))
			}
		}
		m.vimScroll()
		cmd = tea.Batch(cmd, m.autosaveTimer())
	}
	m.setStatus("Dictation inserted · review before sending", false)
	return cmd
}

func (m Model) dictationStatus() string {
	switch m.dictationPhase {
	case dictationStarting:
		return "Starting Voxtype…"
	case dictationRecording:
		return "Recording · speak now"
	case dictationTranscribing:
		return "Voxtype is transcribing…"
	case dictationCancelling:
		return "Cancelling dictation…"
	}
	return ""
}

// dictationIndicator keeps the active state visible while Bubble Tea's
// spinner ticks. The same indicator is used by every surface that can host a
// text input, including menus and setup.
func (m Model) dictationIndicator() string {
	switch {
	case m.dictation != nil && !m.dictationClosing:
		return m.spin.View() + " " + m.dictationStatus()
	case m.spaceHold != nil:
		return m.spin.View() + " Hold Space to dictate · release to stop"
	default:
		return ""
	}
}

// CloseDictation releases microphone ownership, temporary transcripts, and
// browser sign-in listeners when the terminal exits, including on errors.
func (a App) CloseDictation() {
	a.stopBrowserOAuth()
	a.stopMicrosoft()
	closeSession := func(m Model) {
		if s := m.dictation; s != nil {
			s.cancel()
			<-s.done
		}
	}
	closeSession(a.Model)
	for _, m := range a.accountViews {
		m.stopBrowserOAuth()
		m.stopMicrosoft()
		closeSession(*m)
	}
	if a.dictationRuntime != nil && a.dictationRuntime.spaceKey != nil {
		_ = a.dictationRuntime.spaceKey.Close()
	}
}
