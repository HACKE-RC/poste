package ui

import (
	"context"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/mailbox"
)

func dictationFixture(t *testing.T, m *Model) *dictationSession {
	t.Helper()
	_, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	text, cursor := m.vimText()
	s := &dictationSession{cancel: cancel, stop: make(chan struct{}), dictationTarget: dictationTarget{kind: dictationTargetCompose, draftID: m.draftID, email: m.email, field: m.composeField, before: vimSnapshot{text, cursor}}}
	m.dictation, m.dictationPhase = s, dictationTranscribing
	return s
}

func TestDictationInsertsLiteralTextAtCursorAndVimCanUndo(t *testing.T) {
	for _, field := range []int{1, 2} {
		m := privacyFixture(t)
		m.prefs.VimBindings = true
		m.openDraft(mailbox.Draft{Subject: "αω", Body: "αω"})
		m.focusCompose(field)
		m.vimSet("αω", 1)
		m.vim.normal = true
		s := dictationFixture(t, &m)
		text := "dd :quit α"
		want := "αdd :quit αω"
		if field == 2 {
			text, want = "dd\n:quit α", "αdd\n:quit αω"
		}
		m.acceptDictation(dictationEvent{session: s, text: text})
		if got, _ := m.vimText(); got != want {
			t.Fatalf("field=%d: inserted %q, want %q", field, got, want)
		}
		m, _ = key(m, "u")
		if got, cursor := m.vimText(); got != "αω" || cursor != 1 {
			t.Fatalf("field=%d: undo restored %q at %d", field, got, cursor)
		}
	}
}

func TestDictationCannotEscapeItsDestination(t *testing.T) {
	for _, change := range []string{"cancel", "draft", "field", "account", "cursor", "content", "session"} {
		t.Run(change, func(t *testing.T) {
			m := privacyFixture(t)
			m.openDraft(mailbox.Draft{Body: "Original"})
			m.focusCompose(2)
			s := dictationFixture(t, &m)
			switch change {
			case "cancel":
				m.dictationKey(tea.KeyPressMsg{Code: tea.KeyEscape})
			case "draft":
				m.draftID = "another-draft"
			case "field":
				m.focusCompose(1)
			case "account":
				m.email = "another@example.com"
			case "cursor":
				m.vimSet("Original", 2)
			case "content":
				m.body.SetValue("Changed")
			case "session":
				m.dictation = &dictationSession{}
			}
			before := m.draft()
			m.acceptDictation(dictationEvent{session: s, text: "must not appear"})
			after := m.draft()
			if before.Body != after.Body || before.Subject != after.Subject || before.To != after.To {
				t.Fatal("late transcript changed a different or cancelled destination")
			}
		})
	}
}

func TestDictationLocksEditingUntilCompletion(t *testing.T) {
	m := privacyFixture(t)
	m.openDraft(mailbox.Draft{Body: "Original"})
	m.focusCompose(2)
	s := dictationFixture(t, &m)
	for _, phase := range []dictationPhase{dictationStarting, dictationRecording, dictationTranscribing, dictationCancelling} {
		for _, k := range []tea.KeyPressMsg{{Code: tea.KeyTab}, {Code: 'x', Mod: tea.ModCtrl}, {Code: 's', Mod: tea.ModCtrl}, {Code: 'a', Mod: tea.ModCtrl}, {Code: 'k', Mod: tea.ModCtrl}, textKey("accidental typing")} {
			next, _ := m.Update(k)
			m = next.(Model)
			if m.mode != modeCompose || m.composeField != 2 || m.menu.kind != menuNone || m.confirm != confirmNone || m.body.Value() != "Original" {
				t.Fatalf("%v: %s escaped recording lock", phase, k.String())
			}
		}
	}
	m.dictationPhase = dictationRecording
	stop := tea.KeyPressMsg{Code: 'd', Mod: tea.ModAlt}
	m.dictationKey(stop)
	m.dictationKey(stop) // Repeated keypress must not close the channel twice.
	select {
	case <-s.stop:
	default:
		t.Fatal("stop did not request transcription")
	}
	m.acceptDictation(dictationEvent{session: s})
	m, _ = key(m, "!")
	if m.body.Value() != "Original!" {
		t.Fatalf("editor did not unlock after empty transcription: %q", m.body.Value())
	}
}

func TestDictationSessionClosesEventsAndReaderDoesNotBlock(t *testing.T) {
	m := privacyFixture(t)
	m.openDraft(mailbox.Draft{Body: "Original"})
	m.focusCompose(2)

	cmd := m.startDictation()
	if cmd == nil || m.dictation == nil {
		t.Fatal("startDictation did not start a session")
	}
	s := m.dictation
	m.cancelDictation()

	// Drain until the worker exits and closes s.events.
	select {
	case <-s.done:
	case <-time.After(5 * time.Second):
		t.Fatal("dictation worker did not exit after cancel")
	}
	for {
		msg := s.next()
		if msg == nil {
			break
		}
	}

	// Any subsequent reader must return nil immediately instead of blocking forever.
	returned := make(chan tea.Msg, 1)
	go func() { returned <- s.next() }()
	select {
	case msg := <-returned:
		if msg != nil {
			t.Fatalf("extra s.next() after close = %#v, want nil", msg)
		}
	case <-time.After(time.Second):
		t.Fatal("s.next() blocked after dictation worker exited")
	}

	// Zero-value dictationEvent must be ignored when no session is active.
	m.dictation = nil
	m.setStatus("Keep status", false)
	m.acceptDictation(dictationEvent{})
	if m.status != "Keep status" {
		t.Fatalf("zero dictationEvent changed status to %q", m.status)
	}
}
