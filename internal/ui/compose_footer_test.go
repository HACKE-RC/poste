package ui

import (
	"fmt"
	"strings"
	"testing"

	"poste/internal/mailbox"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestComposerModeGuidanceFitsBelowActions(t *testing.T) {
	for _, width := range []int{60, 80, 120} {
		for _, height := range []int{18, 24, 36} {
			t.Run(fmt.Sprintf("%dx%d", width, height), func(t *testing.T) {
				m := privacyFixture(t)
				m.width, m.height = width, height
				m.prefs.VimBindings = true
				m.openDraft(mailbox.Draft{To: "friend@example.com", Body: "Draft body"})
				m.setStatus("Draft saved · conflict: draft changed remotely; local changes were kept as a conflict", true)
				firstBodyRow := -1
				for _, normal := range []bool{false, true} {
					m.vim.normal = normal
					frame := ansi.Strip(m.frame())
					rows := strings.Split(frame, "\n")
					if len(rows) != height {
						t.Fatalf("frame height=%d want %d", len(rows), height)
					}
					modeRow, bodyRow := -1, -1
					for i, row := range rows {
						if ansi.StringWidth(row) != width {
							t.Fatalf("row %d width=%d", i, ansi.StringWidth(row))
						}
						if strings.TrimSpace(row) == m.composeMode() {
							modeRow = i
						}
						if strings.Contains(row, "Draft body") {
							bodyRow = i
						}
					}
					if modeRow != height-1 {
						t.Fatalf("mode is not at the terminal bottom: %s", frame)
					}
					if bodyRow < 0 {
						t.Fatal("footer displaced entire message body")
					}
					if firstBodyRow >= 0 && firstBodyRow != bodyRow {
						t.Fatal("mode change moved message body")
					}
					firstBodyRow = bodyRow
				}
			})
		}
	}
}

func TestComposerKeysGiveWayToPromptWithoutMovingBody(t *testing.T) {
	for _, vim := range []bool{false, true} {
		m := privacyFixture(t)
		m.width, m.height = 120, 36
		m.prefs.VimBindings = vim
		m.openDraft(mailbox.Draft{To: "friend@example.com", Body: "Draft body"})
		closeKey := "Esc close"
		if vim {
			closeKey = "^C close"
		}
		editing := ansi.Strip(m.composeBottom(84))
		if !strings.Contains(editing, "^X send") || !strings.Contains(editing, closeKey) {
			t.Fatalf("vim=%v: composer keys missing: %q", vim, editing)
		}
		for confirm, want := range map[confirmKind]string{confirmSend: "Y/Enter send", confirmDraft: "d discard"} {
			m.confirm = confirm
			prompt := ansi.Strip(m.composeBottom(84))
			if !strings.Contains(prompt, want) || strings.Contains(prompt, "^X send") {
				t.Fatalf("vim=%v %s: prompt keys not shown in place of composer keys: %q", vim, confirm, prompt)
			}
			if strings.Count(prompt, "\n") != strings.Count(editing, "\n") {
				t.Fatalf("vim=%v %s: prompt changed the footer height", vim, confirm)
			}
		}
	}
}

// In a terminal that reports keys in full, Shift+Enter sends while Enter
// still breaks the line, and Ctrl+I indents the body while Tab moves on.
func TestFullKeyReportingSendsWithShiftEnter(t *testing.T) {
	press := func(m Model, k tea.KeyPressMsg) Model {
		next, _ := m.Update(k)
		return next.(Model)
	}
	enter := tea.KeyPressMsg{Code: tea.KeyEnter}
	for _, vim := range []bool{false, true} {
		m := privacyFixture(t)
		m.width, m.height = 120, 36
		m.prefs.VimBindings = vim
		m.openDraft(mailbox.Draft{To: "friend@example.com", Subject: "Hi", Body: "Line"})
		next, _ := m.Update(tea.KeyboardEnhancementsMsg{Flags: 1})
		m = next.(Model)
		if !strings.Contains(ansi.Strip(m.composeBottom(84)), "⇧Enter send") {
			t.Fatalf("vim=%v: footer does not offer Shift+Enter: %q", vim, ansi.Strip(m.composeBottom(84)))
		}
		m.composeField = 2
		m.body.Focus()
		m.body.CursorEnd()
		m = press(m, enter)
		m = press(m, tea.KeyPressMsg{Code: 'i', Mod: tea.ModCtrl})
		m = press(m, textKey("x"))
		if got := m.body.Value(); got != "Line\n    x" {
			t.Fatalf("vim=%v: body = %q, want Enter to break the line and Ctrl+I to indent", vim, got)
		}
		if m.confirm != confirmNone {
			t.Fatalf("vim=%v: Enter asked to send", vim)
		}
		m = press(m, tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift})
		if m.confirm != confirmSend {
			t.Fatalf("vim=%v: Shift+Enter did not ask to send", vim)
		}
		m.confirm = confirmNone
		m = press(m, tea.KeyPressMsg{Code: tea.KeyTab})
		if m.composeField == 2 {
			t.Fatalf("vim=%v: Tab stayed in the body", vim)
		}
	}
}
