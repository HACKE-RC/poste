package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"poste/internal/mailbox"
)

func TestSearchCompletionsPreserveQueryAndCursor(t *testing.T) {
	for _, tc := range []struct{ query, prefix, want string }{
		{"is:u", "is:u", "is:unread "},
		{"hello -is:u has:attachment", "hello -is:u", "hello -is:unread has:attachment"},
		{"नमस्ते (is:unread OR is:st)", "नमस्ते (is:unread OR is:st", "नमस्ते (is:unread OR is:starred)"},
		{`label:"Work Pro" from:me`, `label:"Work Pro`, `label:"Work Projects" from:me`},
		{"label:Work", "label:Work", `label:"Work Projects" `},
	} {
		t.Run(tc.query, func(t *testing.T) {
			m := fixture(t)
			m.folders = append(m.folders, mailbox.Folder{Name: "Work Projects", Path: "Work Projects", Role: mailbox.FolderLabel})
			m.startSearch()
			m.search.SetValue(tc.query)
			m.search.SetCursor(len([]rune(tc.prefix)))
			m.refreshSearchCompletions()
			m, _ = key(m, "tab")
			if m.search.Value() != tc.want || !m.searching {
				t.Fatalf("completion = %q; want %q", m.search.Value(), tc.want)
			}
		})
	}
}

func TestSearchSuggestionsValuesAndSubmit(t *testing.T) {
	m := fixture(t)
	m.messages = []mailbox.Message{{Address: "alex@example.com"}}
	m.folders = []mailbox.Folder{{Name: "Design", Path: "Design", Role: mailbox.FolderLabel}}
	m.startSearch()
	for _, tc := range []struct{ prefix, want string }{
		{"from:al", "from:alex@example.com"}, {"has:a", "has:attachment"},
		{"in:se", "in:sent"}, {"label:", "label:Design"},
	} {
		m.search.SetValue(tc.prefix)
		m.search.CursorEnd()
		m.refreshSearchCompletions()
		if len(m.searchChoices) != 1 || m.searchChoices[0].value != tc.want {
			t.Fatalf("%s: %#v", tc.prefix, m.searchChoices)
		}
	}
	m.search.SetValue("is:")
	m.search.CursorEnd()
	m.refreshSearchCompletions()
	m, _ = key(m, "down")
	m, _ = key(m, "tab")
	if m.search.Value() != "is:starred " {
		t.Fatalf("arrow choice = %q", m.search.Value())
	}
	m, cmd := key(m, "enter")
	if cmd == nil || m.searching || m.query != "is:starred" {
		t.Fatal("Enter did not submit completed query")
	}
	m.startSearch()
	m, _ = key(m, " more")
	m, _ = key(m, "esc")
	if m.query != "is:starred" {
		t.Fatal("Escape changed the applied filter")
	}
}

func TestSearchDropdownGeometryAndMouse(t *testing.T) {
	for _, width := range []int{60, 109, 140} {
		m := fixture(t)
		m.width = width
		m.startSearch()
		start, end := m.searchChoiceRange()
		if m.listHeaderHeight() != 3+len(m.searchControlLines())+end-start || end <= start {
			t.Fatal("suggestions did not reserve list space")
		}
		for _, row := range strings.Split(ansi.Strip(m.messageList(m.listWidth(), m.contentHeight())), "\n") {
			if ansi.StringWidth(row) > m.listWidth() {
				t.Fatalf("width %d overflow: %q", width, row)
			}
		}
		left := 0
		if m.mailboxRailVisible() {
			left = 22
		}
		n, _ := m.Update(tea.MouseMsg{X: left + 3, Y: mailTopPadding + 3 + len(m.searchControlLines()), Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
		m = n.(Model)
		if m.search.Value() != "is:starred " {
			t.Fatalf("clicked wrong row: %q", m.search.Value())
		}
		m, _ = key(m, "esc")
		if m.listHeaderHeight() != 3 {
			t.Fatal("dropdown left space after closing search")
		}
	}
}

func TestSearchCompletionPreservesEscapedQuoteAndRuneSpans(t *testing.T) {
	m := fixture(t)
	m.startSearch()
	m.search.SetValue(`नमस्ते {subject:"one \"two" budget}`)
	m.search.SetCursor(len([]rune(`नमस्ते {subject:"one \"two`)))
	m.searchChoices = []searchCompletion{{value: `subject:"replacement words"`}}
	m.completeSearch()
	want := `नमस्ते {subject:"replacement words" budget}`
	if m.search.Value() != want {
		t.Fatalf("completion = %q, want %q", m.search.Value(), want)
	}
	if wantCursor := len([]rune(`नमस्ते {subject:"replacement words"`)); m.search.Position() != wantCursor {
		t.Fatalf("completion cursor = %d, want %d", m.search.Position(), wantCursor)
	}
}
