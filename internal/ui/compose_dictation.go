package ui

import (
	"context"
	"errors"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/dictation"
)

type composeDictation struct {
	cancel         context.CancelFunc
	stop           chan struct{}
	events         chan dictationEvent
	done           chan struct{}
	draftID, email string
	field          int
	before         vimSnapshot
}

type dictationEvent struct {
	session *composeDictation
	ready   bool
	text    string
	err     error
}

func (s *composeDictation) next() tea.Msg { return <-s.events }

func (m *Model) startDictation() tea.Cmd {
	m.vimFinishInsert()
	m.vim.visual, m.vim.pending, m.vim.count = "", "", 0
	text, cursor := m.vimText()
	ctx, cancel := context.WithCancel(context.Background())
	s := &composeDictation{
		cancel: cancel, stop: make(chan struct{}), events: make(chan dictationEvent, 2), done: make(chan struct{}),
		draftID: m.draftID, email: m.email, field: m.composeField, before: vimSnapshot{text, cursor},
	}
	m.dictation, m.dictationPhase = s, "starting"
	// Own the worker before returning a command: terminal shutdown can then
	// cancel it even if Bubble Tea has not yet started waiting for its events.
	go func() {
		defer close(s.done)
		defer cancel()
		text, err := dictation.Record(ctx, s.stop, func() { s.events <- dictationEvent{session: s, ready: true} })
		s.events <- dictationEvent{session: s, text: text, err: err}
	}()
	return s.next
}

func (m *Model) dictationKey(k tea.KeyMsg) tea.Cmd {
	switch k.String() {
	case "alt+d":
		if m.dictationPhase == "recording" {
			m.dictationPhase = "transcribing"
			close(m.dictation.stop)
		}
	case "esc", "ctrl+c":
		m.dictationPhase = "cancelling"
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
		}
		return v.session.next
	}
	cancelled := m.dictationPhase == "cancelling" || errors.Is(v.err, context.Canceled)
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
	text, cursor := m.vimText()
	if m.mode != "compose" || m.draftID != s.draftID || m.email != s.email || m.composeField != s.field || text != s.before.text || cursor != s.before.cursor {
		m.setStatus("Dictation discarded: the destination changed", true)
		return nil
	}
	// Paste directly into the field, never through Vim's command interpreter.
	cmd := m.updateComposeField(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(v.text), Paste: true})
	after, pos := m.vimText()
	if m.prefs.VimBindings && after != text {
		m.vimRemember(s.before)
		if m.vim.normal {
			m.vimSet(after, max(0, pos-1))
		}
	}
	m.vimScroll()
	m.setStatus("Dictation inserted · review before sending", false)
	return tea.Batch(cmd, m.autosaveTimer())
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
}
