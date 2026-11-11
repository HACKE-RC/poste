package ui

import (
	"strconv"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
	"poste/internal/mailbox"
)

func vimComposer(t *testing.T, body string) Model {
	t.Helper()
	m := privacyFixture(t)
	m.prefs.VimBindings = true
	m.openDraft(mailbox.Draft{To: "friend@example.com", Subject: "hello world", Body: body})
	m.focusCompose(2)
	m.vimSet(body, 0)
	m, _ = key(m, "esc")
	m.vimSet(body, 0)
	return m
}

func pressAll(m Model, keys ...string) Model {
	for _, k := range keys {
		m, _ = key(m, k)
	}
	return m
}

func strippedRows(view string) []string {
	rows := strings.Split(ansi.Strip(view), "\n")
	for i := range rows {
		rows[i] = strings.TrimRight(rows[i], " ")
	}
	return rows
}

// The Vim renderer must lay text out exactly like the textarea: insert-mode
// arrow keys move through the textarea's rows, and a Bubbles upgrade that
// changes wrapping has to fail here rather than misplace the cursor.
func TestVimBodyMatchesTextareaLayout(t *testing.T) {
	for _, body := range []string{
		"short",
		"a line that is long enough to wrap across several rows of the body",
		"exactly-ten\nwrapped\ttabs and  double  spaces   \n\nblank above",
		"日本語のテキストと emoji 🙂 mixed with ASCII words that wrap",
		"trailing space at width     ",
	} {
		for _, width := range []int{10, 23, 40} {
			m := vimComposer(t, body)
			m.body.SetWidth(width)
			m.body, _ = m.body.Update(nil) // settle the textarea viewport at the cursor
			got, want := strippedRows(m.vimBodyView()), strippedRows(m.body.View())
			if strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Fatalf("width %d, body %q:\nvim:\n%s\ntextarea:\n%s", width, body, strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
		}
	}
}

func TestVimHeldMotionKeepsCursorVisible(t *testing.T) {
	var lines []string
	for i := 1; i <= 60; i++ {
		lines = append(lines, "line "+strconv.Itoa(i))
	}
	m := vimComposer(t, strings.Join(lines, "\n"))
	for range 45 {
		m, _ = key(m, "j") // a held key repeats the motion
	}
	if !strings.Contains(ansi.Strip(m.bodyView()), lines[45]) {
		t.Fatalf("cursor row %q scrolled out of the composer:\n%s", lines[45], ansi.Strip(m.bodyView()))
	}
	for range 40 {
		m, _ = key(m, "k")
	}
	if !strings.Contains(ansi.Strip(m.bodyView()), lines[5]) {
		t.Fatal("cursor row scrolled out after moving back up")
	}

	// Header fields keep the textinput cursor: every Vim key must show it.
	m.focusCompose(0)
	m.compose[0].Cursor.Blink = true // the hidden half of a blink
	m, cmd := key(m, "l")
	if m.compose[0].Cursor.Blink || cmd == nil {
		t.Fatal("Vim motion left the header cursor hidden")
	}
}

func TestVimVisualCharwiseOperators(t *testing.T) {
	m := vimComposer(t, "one two three")
	m = pressAll(m, "v")
	if m.composeMode() != "VISUAL" {
		t.Fatalf("mode=%q", m.composeMode())
	}
	m = pressAll(m, "e", "d")
	if got := m.body.Value(); got != " two three" || m.vim.register != "one" || m.composeMode() != "NORMAL" {
		t.Fatalf("v e d: %q register=%q mode=%s", got, m.vim.register, m.composeMode())
	}
	m = pressAll(m, "u")
	if m.body.Value() != "one two three" {
		t.Fatal("visual delete was not undoable")
	}
	m = pressAll(m, "w", "v", "e", "y")
	if m.body.Value() != "one two three" || m.vim.register != "two" || m.bodyCursor() != 4 {
		t.Fatalf("v e y: register=%q cursor=%d", m.vim.register, m.bodyCursor())
	}
	m = pressAll(m, "0", "v", "e", "p")
	if m.body.Value() != "two two three" || m.vim.register != "one" {
		t.Fatalf("v p: %q register=%q", m.body.Value(), m.vim.register)
	}
	m = pressAll(m, "0", "v", "e", "~")
	if m.body.Value() != "TWO two three" {
		t.Fatalf("v ~: %q", m.body.Value())
	}
	m = pressAll(m, "0", "v", "e", "r", "z")
	if m.body.Value() != "zzz two three" {
		t.Fatalf("v r: %q", m.body.Value())
	}
	m = pressAll(m, "0", "v", "l", "l", "o")
	if m.bodyCursor() != 0 || m.vim.anchor != 2 {
		t.Fatalf("o did not swap ends: cursor=%d anchor=%d", m.bodyCursor(), m.vim.anchor)
	}
	m = pressAll(m, "esc")
	if m.vim.visual != "" || m.mode != modeCompose || m.confirm != confirmNone {
		t.Fatal("Esc did not return from visual to normal mode")
	}
	m = pressAll(m, "0", "v", "e", "c", "X", "esc")
	if m.body.Value() != "X two three" {
		t.Fatalf("v c: %q", m.body.Value())
	}
	m = pressAll(m, "0", "v", "2", "w", "d")
	if m.body.Value() != "hree" {
		t.Fatalf("counted visual motion: %q", m.body.Value())
	}
}

func TestVimVisualLineOperators(t *testing.T) {
	m := vimComposer(t, "a\nb\nc\nd")
	m = pressAll(m, "V")
	if m.composeMode() != "VISUAL LINE" {
		t.Fatalf("mode=%q", m.composeMode())
	}
	m = pressAll(m, "j", "d")
	if m.body.Value() != "c\nd" || m.vim.register != "a\nb\n" || !m.vim.linewise || m.bodyCursor() != 0 {
		t.Fatalf("V j d: %q register=%q cursor=%d", m.body.Value(), m.vim.register, m.bodyCursor())
	}
	m = pressAll(m, "P")
	if m.body.Value() != "a\nb\nc\nd" {
		t.Fatalf("linewise put after V d: %q", m.body.Value())
	}
	m = pressAll(m, "G", "V", "d")
	if m.body.Value() != "a\nb\nc" {
		t.Fatalf("deleting the last line left a blank line: %q", m.body.Value())
	}
	m = pressAll(m, "g", "g", "l", "v", "D")
	if m.body.Value() != "b\nc" {
		t.Fatalf("charwise D must delete whole lines: %q", m.body.Value())
	}
	m = pressAll(m, "V", "c", "new", "esc")
	if m.body.Value() != "new\nc" {
		t.Fatalf("V c: %q", m.body.Value())
	}
}

func TestVimVisualSelectionIsPainted(t *testing.T) {
	previous := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(previous) })
	m := vimComposer(t, "one two")
	m = pressAll(m, "v", "e")
	view := m.bodyView()
	selected := vimSelectionStyle().Render("on")
	cursor := m.body.Cursor.Style.Inline(true).Reverse(true).Render("e")
	if !strings.Contains(view, selected) || !strings.Contains(view, cursor) {
		t.Fatalf("selection or cursor not painted: %q", view)
	}
	m = pressAll(m, "esc")
	if strings.Contains(m.bodyView(), selected) {
		t.Fatal("selection stayed painted after leaving visual mode")
	}

	// Header fields: same keys, same painting, and the draft really changes.
	m.focusCompose(1)
	m.compose[1].SetCursor(0)
	m = pressAll(m, "v", "e")
	if header := m.composeInputView(1, false); !strings.Contains(header, vimSelectionStyle().Render("hell")) {
		t.Fatalf("header selection not painted: %q", header)
	}
	m = pressAll(m, "d")
	if m.draft().Subject != " world" {
		t.Fatalf("header visual delete: %q", m.draft().Subject)
	}
}

func TestVimBodyMasksAddressesRuneForRune(t *testing.T) {
	m := vimComposer(t, "mail bob@example.com now")
	m.prefs.HideEmailAddresses = true
	m = pressAll(m, "w", "v", "e")
	view := ansi.Strip(m.bodyView())
	if strings.Contains(view, "bob") || strings.Contains(view, "example") || !strings.Contains(view, "mail "+strings.Repeat("*", len("bob@example.com"))+" now") {
		t.Fatalf("address leaked or offsets shifted: %q", view)
	}
	if m.draft().Body != "mail bob@example.com now" {
		t.Fatal("masking changed the draft")
	}
}

// Terminals deliver fast typing and key repeat as one multi-rune event.
func TestVimReplaysBatchedKeysOneAtATime(t *testing.T) {
	batch := func(m Model, keys string) Model {
		next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(keys)})
		return next.(Model)
	}
	m := batch(vimComposer(t, "a\nb\nc"), "ggVjd")
	if m.body.Value() != "c" || m.composeMode() != "NORMAL" {
		t.Fatalf("batched ggVjd: %q mode=%s", m.body.Value(), m.composeMode())
	}
	m = batch(m, "jjjj") // held j arriving in one read must still move
	m = batch(m, "Ahi there")
	if m.body.Value() != "chi there" || m.composeMode() != "INSERT" {
		t.Fatalf("runes after an insert command were not typed: %q mode=%s", m.body.Value(), m.composeMode())
	}
	m = pressAll(m, "esc", "u")
	if m.body.Value() != "c" {
		t.Fatalf("batched insert was not one undo step: %q", m.body.Value())
	}
}

func TestVimEmptyAndLinewiseOperatorBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name     string
		body     string
		keys     []string
		want     string
		register string
		linewise bool
		mode     string
	}{
		{"empty normal delete", "", []string{"d", "d"}, "", "previous", false, "NORMAL"},
		{"empty visual delete", "", []string{"V", "d"}, "", "\n", true, "NORMAL"},
		{"empty normal change", "", []string{"c", "c"}, "", "previous", false, "INSERT"},
		{"empty visual change", "", []string{"V", "c"}, "", "\n", true, "INSERT"},
		{"trailing normal delete", "a\n", []string{"j", "d", "d"}, "a\n", "previous", false, "NORMAL"},
		{"trailing visual delete", "a\n", []string{"j", "V", "d"}, "a", "\n", true, "NORMAL"},
		{"normal change removes line", "a\nb", []string{"c", "c"}, "b", "a\n", true, "INSERT"},
		{"visual change keeps line", "a\nb", []string{"V", "c"}, "\nb", "a\n", true, "INSERT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := vimComposer(t, tc.body)
			m.vim.register = "previous"
			m = pressAll(m, tc.keys...)
			if m.body.Value() != tc.want || m.vim.register != tc.register || m.vim.linewise != tc.linewise || m.composeMode() != tc.mode {
				t.Fatalf("body=%q register=%q linewise=%v mode=%s", m.body.Value(), m.vim.register, m.vim.linewise, m.composeMode())
			}
		})
	}
}

func TestVimLinewiseUndoRestoresLineStart(t *testing.T) {
	for _, operator := range []string{"d", "c"} {
		t.Run(operator, func(t *testing.T) {
			m := vimComposer(t, "abc\ndef")
			m = pressAll(m, "l", "l", operator, operator, "esc", "u")
			text, cursor := m.vimText()
			if text != "abc\ndef" || cursor != 0 {
				t.Fatalf("linewise undo restored %q at %d", text, cursor)
			}
		})
	}
}
