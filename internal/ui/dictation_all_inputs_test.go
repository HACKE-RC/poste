package ui

import "testing"

func TestDictationInsertsIntoSettingsTextEditor(t *testing.T) {
	m := privacyFixture(t)
	m.openMenu("edit-dictation-model")
	m.menu.filter.SetValue("base")
	m.menu.filter.CursorEnd()
	target, ok := m.dictationDestination()
	if !ok || target.kind != "menu-filter" {
		t.Fatal("settings model editor was not recognized as a dictation destination")
	}
	s := &composeDictation{dictationTarget: target}
	m.dictation, m.dictationPhase = s, "transcribing"
	m.acceptDictation(dictationEvent{session: s, text: "en"})
	if got := m.menu.filter.Value(); got != "baseen" {
		t.Fatalf("settings dictation value=%q", got)
	}
}
