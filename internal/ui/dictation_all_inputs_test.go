package ui

import "testing"

func TestDictationInsertsIntoSettingsTextEditor(t *testing.T) {
	m := privacyFixture(t)
	m.openMenu(menuEditDictationModel)
	m.menu.filter.SetValue("base")
	m.menu.filter.CursorEnd()
	target, ok := m.activeDictationTarget()
	if !ok || target.kind != dictationTargetMenuFilter {
		t.Fatal("settings model editor was not recognized as a dictation destination")
	}
	s := &dictationSession{dictationTarget: target}
	m.dictation, m.dictationPhase = s, dictationTranscribing
	m.acceptDictation(dictationEvent{session: s, text: "en"})
	if got := m.menu.filter.Value(); got != "baseen" {
		t.Fatalf("settings dictation value=%q", got)
	}
}
