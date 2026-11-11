package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/mailbox"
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
	m.prefs.DictationMode = "off"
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

	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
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

	next, poll := m.Update(tea.KeyMsg{Type: tea.KeySpace})
	m = next.(Model)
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

	m, _ = key(m, " ")
	if m.body.Value() != "x  " {
		t.Fatalf("subsequent Space did not bypass unavailable hold mode: %q", m.body.Value())
	}
}
