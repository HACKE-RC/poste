package ui

import (
	"context"
	"errors"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/dictation"
)

type dictationTarget struct {
	kind, menuKind string
	field          int
	draftID, email string
	before         vimSnapshot
}

type composeDictation struct {
	cancel context.CancelFunc
	stop   chan struct{}
	events chan dictationEvent
	done   chan struct{}
	dictationTarget
}

type dictationEvent struct {
	session *composeDictation
	ready   bool
	text    string
	err     error
}

func (s *composeDictation) next() tea.Msg { return <-s.events }

func (m Model) dictationDestination() (dictationTarget, bool) {
	text, cursor := "", 0
	target := dictationTarget{field: m.composeField, draftID: m.draftID, email: m.email}
	switch {
	case m.mode == "setup":
		target.kind, text, cursor = "setup", m.inputs[m.field].Value(), m.inputs[m.field].Position()
		target.field = m.field
	case m.mode == "compose":
		target.kind = "compose"
		text, cursor = m.vimText()
	case m.searching:
		target.kind, text, cursor = "search", m.search.Value(), m.search.Position()
	case m.readerFind.editing:
		target.kind, text, cursor = "reader-find", m.readerFind.input.Value(), m.readerFind.input.Position()
	case m.menu.editingNumber:
		target.kind, target.menuKind, text, cursor = "menu-number", m.menu.kind, m.menu.numberInput.Value(), m.menu.numberInput.Position()
	case m.menu.editing || strings.HasPrefix(m.menu.kind, "edit-"):
		target.kind, target.menuKind, text, cursor = "menu-filter", m.menu.kind, m.menu.filter.Value(), m.menu.filter.Position()
	default:
		return dictationTarget{}, false
	}
	target.before = vimSnapshot{text, cursor}
	return target, true
}

func (m *Model) startDictation() tea.Cmd {
	if m.prefs.DictationMode == "off" {
		m.setStatus("Dictation is disabled in Settings → Dictation", false)
		return nil
	}
	target, ok := m.dictationDestination()
	if !ok {
		return nil
	}
	if target.kind == "compose" {
		m.vimFinishInsert()
		m.vim.visual, m.vim.pending, m.vim.count = "", "", 0
		target.before.text, target.before.cursor = m.vimText()
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &composeDictation{
		cancel: cancel, stop: make(chan struct{}), events: make(chan dictationEvent, 2), done: make(chan struct{}),
		dictationTarget: target,
	}
	options := dictation.RecordOptions{Model: m.prefs.DictationModel, TranscriptionTimeout: time.Duration(m.prefs.DictationTimeoutSeconds) * time.Second}
	m.dictation, m.dictationPhase = s, "starting"
	m.setStatus("Starting Voxtype…", false)
	// Own the worker before returning a command: terminal shutdown can then
	// cancel it even if Bubble Tea has not yet started waiting for its events.
	go func() {
		defer close(s.done)
		defer cancel()
		text, err := dictation.RecordWithOptions(ctx, s.stop, func() { s.events <- dictationEvent{session: s, ready: true} }, options)
		s.events <- dictationEvent{session: s, text: text, err: err}
	}()
	return s.next
}

func (m *Model) dictationKey(k tea.KeyMsg) tea.Cmd {
	switch k.String() {
	case "alt+d":
		switch m.dictationPhase {
		case "recording":
			m.dictationPhase = "transcribing"
			m.setStatus("Voxtype is transcribing…", false)
			close(m.dictation.stop)
		case "starting":
			m.dictationPhase = "cancelling"
			m.setStatus("Cancelling dictation…", false)
			m.dictation.cancel()
		}
	case "esc", "ctrl+c":
		m.dictationPhase = "cancelling"
		m.setStatus("Cancelling dictation…", false)
		m.dictation.cancel()
	}
	return nil
}

func (m *Model) acceptDictation(v dictationEvent) tea.Cmd {
	if v.session != m.dictation {
		return nil
	}
	if v.ready {
		if m.dictationPhase == "starting" {
			m.dictationPhase = "recording"
			m.setStatus("Recording · speak now", false)
		}
		return v.session.next
	}
	cancelled := m.dictationPhase == "cancelling" || errors.Is(v.err, context.Canceled)
	if m.spaceHold != nil && m.spaceHold.session == v.session {
		m.spaceHold = nil
	}
	m.dictation, m.dictationPhase = nil, ""
	if cancelled {
		m.setStatus("Dictation cancelled", false)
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
	current, ok := m.dictationDestination()
	if !ok || current != s.dictationTarget {
		m.setStatus("Dictation discarded: the destination changed", true)
		return nil
	}
	// Paste directly into the active field, never through Vim's command
	// interpreter. Composer insertions also become one undo step.
	cmd := m.insertTextInput(v.text)
	if s.kind == "compose" {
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
	case "starting":
		return "Starting Voxtype…"
	case "recording":
		return "Recording · speak now"
	case "transcribing":
		return "Voxtype is transcribing…"
	case "cancelling":
		return "Cancelling dictation…"
	}
	return ""
}

// dictationIndicator keeps the active state visible while Bubble Tea's
// spinner ticks. The same indicator is used by every surface that can host a
// text input, including menus and setup.
func (m Model) dictationIndicator() string {
	switch {
	case m.dictation != nil:
		return m.spin.View() + " " + m.dictationStatus()
	case m.spaceHold != nil:
		return m.spin.View() + " Hold Space to dictate · release to stop"
	default:
		return ""
	}
}

// CloseDictation releases microphone ownership and removes temporary transcripts
// before the terminal process exits, including on signals or terminal errors.
func (a App) CloseDictation() {
	closeSession := func(m Model) {
		if s := m.dictation; s != nil {
			s.cancel()
			<-s.done
		}
	}
	closeSession(a.Model)
	for _, m := range a.accountViews {
		closeSession(*m)
	}
	if a.spaceKey != nil {
		_ = a.spaceKey.Close()
	}
	for _, m := range a.accountViews {
		if m.spaceKey != nil && m.spaceKey != a.spaceKey {
			_ = m.spaceKey.Close()
		}
	}
}
