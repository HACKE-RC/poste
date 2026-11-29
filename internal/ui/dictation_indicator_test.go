package ui

import (
	"testing"

	"charm.land/bubbles/v2/spinner"
	"github.com/charmbracelet/x/ansi"
	"github.com/hacke-rc/poste/internal/mailbox"
)

func TestDictationIndicatorMovesAcrossInputSurfaces(t *testing.T) {
	tests := []struct {
		name  string
		setup func(*testing.T) (Model, func(Model) string)
	}{
		{
			name: "composer",
			setup: func(t *testing.T) (Model, func(Model) string) {
				m := privacyFixture(t)
				m.openDraft(mailbox.Draft{Body: "draft"})
				m.focusCompose(2)
				dictationFixture(t, &m)
				m.dictationPhase = dictationRecording
				return m, func(m Model) string { return ansi.Strip(m.composeBottom(84)) }
			},
		},
		{
			name: "footer",
			setup: func(t *testing.T) (Model, func(Model) string) {
				m := fixture(t)
				m.width, m.height = 100, 34
				m.dictation, m.dictationPhase = &dictationSession{}, dictationRecording
				return m, func(m Model) string { return ansi.Strip(m.footerView()) }
			},
		},
		{
			name: "settings menu",
			setup: func(t *testing.T) (Model, func(Model) string) {
				m := fixture(t)
				m.width, m.height = 100, 34
				m.openMenu(menuSettings)
				m.dictation, m.dictationPhase = &dictationSession{}, dictationRecording
				return m, func(m Model) string { return ansi.Strip(m.menuView()) }
			},
		},
		{
			name: "command palette",
			setup: func(t *testing.T) (Model, func(Model) string) {
				m := fixture(t)
				m.width, m.height = 100, 34
				m.openMenu(menuCommands)
				m.dictation, m.dictationPhase = &dictationSession{}, dictationRecording
				return m, func(m Model) string { return ansi.Strip(m.frame()) }
			},
		},
		{
			name: "help filter",
			setup: func(t *testing.T) (Model, func(Model) string) {
				m := fixture(t)
				m.width, m.height = 100, 34
				m.openMenu(menuHelp)
				m.dictation, m.dictationPhase = &dictationSession{}, dictationRecording
				return m, func(m Model) string { return ansi.Strip(m.frame()) }
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			m, render := test.setup(t)
			first := render(m)
			next, _ := m.Update(spinner.TickMsg{})
			second := render(next.(Model))
			if first == second {
				t.Fatal("dictation indicator did not move on a spinner tick")
			}
		})
	}
}
