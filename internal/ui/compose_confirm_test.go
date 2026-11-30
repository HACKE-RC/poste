package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/hacke-rc/poste/internal/mailbox"
)

func TestComposerCloseShowsModalPopupWithKeyboardAndMouse(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.width, m.height = 100, 32
	m.openDraft(mailbox.Draft{To: "alice@example.com", Subject: "Hello", Body: "Draft text"})

	// Pressing Esc opens the centered modal popup and hides the input cursor.
	m, _ = key(m, "esc")
	if m.confirm != confirmDraft || m.confirmChoice != 0 {
		t.Fatalf("Esc did not open close popup: confirm=%q choice=%d", m.confirm, m.confirmChoice)
	}
	frame, cur := m.frameAndCursor()
	if cur != nil {
		t.Fatalf("input cursor stayed visible behind close popup: %+v", cur)
	}
	plain := ansi.Strip(frame)
	for _, want := range []string{"Keep this draft?", "Save draft", "Discard & close", "Keep writing"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("close popup missing %q:\n%s", want, plain)
		}
	}

	// Arrow down moves selection to Discard & close; Enter discards without saving.
	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m = next.(Model)
	if m.confirmChoice != 1 {
		t.Fatalf("Down did not select Discard & close: choice=%d", m.confirmChoice)
	}
	m, _ = key(m, "enter")
	if m.mode != modeMail || m.confirm != confirmNone {
		t.Fatalf("Enter on Discard & close did not close composer: mode=%v confirm=%q", m.mode, m.confirm)
	}

	// Re-open composer, open popup, click outside popup -> dismisses back to composer.
	m.openDraft(mailbox.Draft{To: "alice@example.com", Subject: "Second", Body: "Still writing"})
	m, _ = key(m, "esc")
	next, _ = m.Update(mouseMsg{X: 0, Y: 0, Action: mousePress, Button: tea.MouseLeft})
	m = next.(Model)
	if m.mode != modeCompose || m.confirm != confirmNone {
		t.Fatalf("clicking outside close popup did not cancel: mode=%v confirm=%q", m.mode, m.confirm)
	}

	// Open popup again and click Save draft -> saves draft and returns to mail.
	m, _ = key(m, "esc")
	_, zs := m.screen()
	clicked := false
	for _, z := range zs {
		if z.id == "composeClose:0" {
			next, _ = m.Update(mouseMsg{X: z.bounds.Min.X + 2, Y: z.bounds.Min.Y, Action: mousePress, Button: tea.MouseLeft})
			m = next.(Model)
			clicked = true
			break
		}
	}
	if !clicked || m.mode != modeMail || m.confirm != confirmNone {
		t.Fatalf("clicking Save draft did not save and close: clicked=%v mode=%v confirm=%q", clicked, m.mode, m.confirm)
	}
}

func TestComposerClosePopupResumedDraftAndSmallTerminal(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.width, m.height = 60, 18
	orig := mailbox.Draft{To: "alice@example.com", Subject: "Saved", Body: "Original"}
	m.openDraft(orig)
	m.draftOriginal = &orig

	m, _ = key(m, "esc")
	frame := ansi.Strip(m.frame())
	for _, want := range []string{"Keep your changes?", "Save changes", "Discard changes", "Keep writing"} {
		if !strings.Contains(frame, want) {
			t.Fatalf("resumed draft close popup missing %q at 60x18:\n%s", want, frame)
		}
	}
	if lines := strings.Split(frame, "\n"); len(lines) != 18 {
		t.Fatalf("popup overflowed 60x18 terminal: got %d lines", len(lines))
	}
}
