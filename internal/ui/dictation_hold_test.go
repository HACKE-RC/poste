package ui

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
)

func TestSpaceTapPassesThroughEveryTextInput(t *testing.T) {
	m := privacyFixture(t)
	tap := func(prepare func()) {
		t.Helper()
		prepare()
		hold := &spaceHoldState{}
		m.spaceHold = hold
		m.acceptSpaceHold(spaceHoldPoll{hold: hold})
	}

	cases := []struct {
		name    string
		prepare func()
		value   func() string
	}{
		{"setup", func() {
			m.menu = overlay{}
			m.mode, m.field = modeSetup, 0
			m.inputs[0].SetValue("x")
			m.inputs[0].SetCursor(1)
		}, func() string { return m.inputs[0].Value() }},
		{"search", func() {
			m.mode, m.searching = modeMail, true
			m.search = textinput.New()
			m.search.Focus()
			m.search.SetValue("x")
			m.search.CursorEnd()
		}, func() string { return m.search.Value() }},
		{"reader find", func() {
			m.searching, m.readerFind.editing = false, true
			m.readerFind.input = textinput.New()
			m.readerFind.input.Focus()
			m.readerFind.input.SetValue("x")
			m.readerFind.input.CursorEnd()
		}, func() string { return m.readerFind.input.Value() }},
		{"command filter", func() {
			m.readerFind.editing = false
			m.openMenu(menuCommands)
			m.menu.filter.SetValue("x")
			m.menu.filter.CursorEnd()
		}, func() string { return m.menu.filter.Value() }},
		{"settings number", func() {
			m.menu = overlay{kind: "dictation", editingNumber: true, target: "dictation-hold", numberInput: textinput.New()}
			m.menu.numberInput.Focus()
			m.menu.numberInput.SetValue("5")
			m.menu.numberInput.CursorEnd()
		}, func() string { return m.menu.numberInput.Value() }},
		{"settings model", func() {
			m.menu = overlay{}
			m.openMenu(menuEditDictationModel)
			m.menu.filter.SetValue("x")
			m.menu.filter.CursorEnd()
		}, func() string { return m.menu.filter.Value() }},
		{"composer", func() {
			m.menu = overlay{}
			m.mode = modeCompose
			m.openDraft(mailbox.Draft{Body: "x"})
			m.focusCompose(2)
			m.body.CursorEnd()
		}, func() string { return m.body.Value() }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tap(tc.prepare)
			if got := tc.value(); !strings.HasSuffix(got, " ") {
				t.Fatalf("tap Space value=%q", got)
			}
		})
	}
}

func TestDictationOffLeavesSpaceAsOrdinaryInput(t *testing.T) {
	m := privacyFixture(t)
	m.prefs.DictationMode = account.DictationOff
	m.openDraft(mailbox.Draft{Body: "x"})
	m.focusCompose(2)
	m.body.CursorEnd()
	m, _ = key(m, " ")
	if got := m.body.Value(); got != "x " {
		t.Fatalf("dictation off changed Space behavior: %q", got)
	}
	if m.spaceHold != nil || m.dictation != nil {
		t.Fatal("dictation off started a session")
	}
}

func TestEscapeCancelsActiveHeldDictation(t *testing.T) {
	m := privacyFixture(t)
	m.openDraft(mailbox.Draft{Body: "Original"})
	m.focusCompose(2)
	s := dictationFixture(t, &m)
	m.dictationPhase = dictationRecording
	m.spaceHold = &spaceHoldState{session: s}

	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	if m.dictation != s || m.dictationPhase != dictationCancelling {
		t.Fatalf("Esc did not cancel active hold: dictation=%p phase=%v", m.dictation, m.dictationPhase)
	}
	m.acceptDictation(dictationEvent{session: s})
	if m.dictation != nil || m.body.Value() != "Original" {
		t.Fatalf("cancelled hold completed or changed body: dictation=%p body=%q", m.dictation, m.body.Value())
	}
}

func TestHoldSpaceFallsBackToNormalSpaceWithoutPhysicalKeyboard(t *testing.T) {
	m := privacyFixture(t)
	m.openDraft(mailbox.Draft{Body: "x"})
	m.focusCompose(2)
	m.body.CursorEnd()
	m.dictationRuntime.spaceKey = nil

	next, poll := m.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	m = next.(Model)
	if runtime.GOOS == "linux" {
		if m.spaceHold == nil || poll == nil {
			t.Fatal("Space did not start its capability probe")
		}
		next, _ = m.Update(poll())
		m = next.(Model)
		if m.spaceHold != nil || m.dictation != nil || m.body.Value() != "x " {
			t.Fatalf("unavailable Hold Space did not fall back cleanly: hold=%p dictation=%p body=%q", m.spaceHold, m.dictation, m.body.Value())
		}
		if !strings.Contains(m.status, "use Alt+D") {
			t.Fatalf("fallback status=%q", m.status)
		}
	} else {
		if m.spaceHold != nil || m.dictation != nil || m.body.Value() != "x " {
			t.Fatalf("Space on %s without keyReleases should type directly: hold=%p dictation=%p body=%q", runtime.GOOS, m.spaceHold, m.dictation, m.body.Value())
		}
	}

	m, _ = key(m, " ")
	if m.body.Value() != "x  " {
		t.Fatalf("subsequent Space did not bypass unavailable hold mode: %q", m.body.Value())
	}
}

func TestHeldDictationReleasePreservesStopAndCancelPrecedence(t *testing.T) {
	for _, tc := range []struct {
		name       string
		phase      dictationPhase
		wantPhase  dictationPhase
		wantStatus string
		stopped    bool
		cancelled  bool
	}{
		{"starting", dictationStarting, dictationCancelling, "Cancelling dictation…", false, true},
		{"recording", dictationRecording, dictationTranscribing, "Voxtype is transcribing…", true, false},
		{"transcribing", dictationTranscribing, dictationTranscribing, "Keep the existing notice", true, false},
		{"cancelled", dictationCancelling, dictationCancelling, "Keep the existing notice", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := privacyFixture(t)
			m.openDraft(mailbox.Draft{Body: "Original"})
			m.focusCompose(2)
			s := dictationFixture(t, &m)
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			s.cancel = cancel
			m.dictationPhase = tc.phase
			m.setStatus("Keep the existing notice", false)
			if tc.phase == dictationTranscribing {
				close(s.stop)
			}
			if tc.phase == dictationCancelling {
				cancel()
			}
			hold := &spaceHoldState{session: s}
			m.spaceHold = hold
			m.acceptSpaceHold(spaceHoldPoll{hold: hold})
			// Stale release, repeated shortcut, and late readiness must not
			// close stop twice or turn cancellation back into transcription.
			m.acceptSpaceHold(spaceHoldPoll{hold: hold})
			m.dictationKey(tea.KeyPressMsg{Code: 'd', Mod: tea.ModAlt})
			m.acceptDictation(dictationEvent{session: s, ready: true})
			if m.spaceHold != nil || m.dictationPhase != tc.wantPhase || m.status != tc.wantStatus {
				t.Fatalf("release: hold=%p phase=%v status=%q", m.spaceHold, m.dictationPhase, m.status)
			}
			stopped := false
			select {
			case <-s.stop:
				stopped = true
			default:
			}
			if stopped != tc.stopped || (ctx.Err() != nil) != tc.cancelled {
				t.Fatalf("release: stopped=%v cancellation=%v", stopped, ctx.Err())
			}
			if tc.cancelled {
				m.acceptDictation(dictationEvent{session: s, text: "late speech"})
				if m.body.Value() != "Original" {
					t.Fatal("released cancellation inserted a late transcript")
				}
			}
		})
	}
}

// A terminal that reports key releases drives Hold Space without the keyboard
// device: a quick tap types a space, and releasing a held Space stops the
// recording it started.
func TestHoldSpaceFollowsTerminalKeyReleases(t *testing.T) {
	keyReleases.Store(true)
	t.Cleanup(func() { keyReleases.Store(false) })

	m := privacyFixture(t)
	m.openDraft(mailbox.Draft{Body: "x"})
	m.focusCompose(2)
	m.body.CursorEnd()
	m.dictationRuntime.spaceKey = nil
	m.disableSpaceHold() // the device is unreadable

	next, wait := m.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	m = next.(Model)
	if m.spaceHold == nil || wait == nil {
		t.Fatal("Space did not start a hold")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " ", IsRepeat: true})
	m = next.(Model)
	next, _ = m.Update(tea.KeyReleaseMsg{Code: tea.KeySpace, Text: " "})
	m = next.(Model)
	if m.spaceHold != nil || m.body.Value() != "x " {
		t.Fatalf("tap: hold=%p body=%q, want one space typed", m.spaceHold, m.body.Value())
	}

	s := dictationFixture(t, &m)
	m.dictationPhase = dictationRecording
	m.spaceHold = &spaceHoldState{session: s}
	next, _ = m.Update(tea.KeyReleaseMsg{Code: tea.KeySpace, Text: " "})
	m = next.(Model)
	if m.spaceHold != nil || m.dictationPhase != dictationTranscribing {
		t.Fatalf("release did not stop the held recording: hold=%p phase=%v", m.spaceHold, m.dictationPhase)
	}
}

func TestHoldSpaceFastTypingDoesNotDropNextKey(t *testing.T) {
	keyReleases.Store(true)
	t.Cleanup(func() { keyReleases.Store(false) })

	m := privacyFixture(t)
	m.openDraft(mailbox.Draft{Body: "hello"})
	m.focusCompose(2)
	m.body.CursorEnd()

	// Press Space (entering the pending hold window), then immediately press 'w'
	// before releasing Space or hitting the hold threshold.
	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	m = next.(Model)
	if m.spaceHold == nil {
		t.Fatal("Space did not start pending hold")
	}
	next, _ = m.Update(textKey("w"))
	m = next.(Model)
	if m.spaceHold != nil {
		t.Fatal("pending Space hold was not cleared by fast typing")
	}
	if got := m.body.Value(); got != "hello w" {
		t.Fatalf("fast typing after Space = %q, want %q", got, "hello w")
	}
	// Late Space release must not insert a duplicate space.
	next, _ = m.Update(tea.KeyReleaseMsg{Code: tea.KeySpace, Text: " "})
	m = next.(Model)
	if got := m.body.Value(); got != "hello w" {
		t.Fatalf("late Space release changed body to %q, want %q", got, "hello w")
	}

	// Once recording has actually started, other keys must still be ignored.
	s := dictationFixture(t, &m)
	m.dictationPhase = dictationRecording
	m.spaceHold = &spaceHoldState{session: s}
	next, _ = m.Update(textKey("x"))
	m = next.(Model)
	if got := m.body.Value(); got != "hello w" {
		t.Fatalf("key pressed during active held dictation leaked into body: %q", got)
	}
}

func TestHoldSpaceDoesNotReturnDuplicateDictationReader(t *testing.T) {
	t.Run("release", func(t *testing.T) {
		m := privacyFixture(t)
		m.openDraft(mailbox.Draft{Body: "x"})
		m.focusCompose(2)
		s := dictationFixture(t, &m)
		m.dictationPhase = dictationRecording
		hold := &spaceHoldState{session: s}
		m.spaceHold = hold
		if cmd := m.acceptSpaceHold(spaceHoldPoll{hold: hold, pressed: false}); cmd != nil {
			t.Fatal("releasing held Space returned a duplicate reader command")
		}
	})
	t.Run("poll error", func(t *testing.T) {
		m := privacyFixture(t)
		m.openDraft(mailbox.Draft{Body: "x"})
		m.focusCompose(2)
		s := dictationFixture(t, &m)
		m.dictationPhase = dictationRecording
		hold := &spaceHoldState{session: s}
		m.spaceHold = hold
		if cmd := m.acceptSpaceHold(spaceHoldPoll{hold: hold, err: errors.New("device lost")}); cmd != nil {
			t.Fatal("poll error during active hold returned a duplicate reader command")
		}
	})
	t.Run("cancel", func(t *testing.T) {
		m := privacyFixture(t)
		m.openDraft(mailbox.Draft{Body: "x"})
		m.focusCompose(2)
		s := dictationFixture(t, &m)
		m.dictationPhase = dictationRecording
		m.spaceHold = &spaceHoldState{session: s}
		if cmd := m.cancelSpaceHold(); cmd != nil {
			t.Fatal("cancelling active hold returned a duplicate reader command")
		}
	})
}
