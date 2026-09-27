package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestSearchEditsInListHeader(t *testing.T) {
	for _, width := range []int{60, 109, 140} {
		m := fixture(t)
		m.width = width
		m.query = "weekly"
		m.requestSearchExcerpts() // as when the results page loaded
		m, cmd := key(m, "/")
		if !m.searching || !m.search.Focused() || cmd == nil {
			t.Fatal("slash did not focus search")
		}
		next, blink := m.Update(cmd())
		m = next.(Model)
		if blink == nil {
			t.Fatal("search cursor blink is not being updated")
		}
		m, _ = key(m, " unique-query")
		next, _ = m.Update(tea.WindowSizeMsg{Width: width, Height: m.height})
		m = next.(Model)
		header := strings.Split(ansi.Strip(m.messageList(m.listWidth(), m.contentHeight())), "\n")[0]
		if !strings.Contains(header, "unique-query") || strings.Contains(ansi.Strip(m.footerView()), "unique-query") {
			t.Fatalf("query must appear in top field only: %q", header)
		}
		for _, row := range strings.Split(ansi.Strip(m.messageList(m.listWidth(), m.contentHeight())), "\n") {
			if ansi.StringWidth(row) > m.listWidth() {
				t.Fatal("search field overflowed list pane")
			}
		}
		m, _ = key(m, "esc")
		if m.searching || m.search.Focused() || m.query != "weekly" {
			t.Fatal("cancel changed the applied search")
		}
		m, _ = key(m, "/")
		if m.search.Value() != "weekly" {
			t.Fatal("canceled edits resurfaced")
		}
		m, _ = key(m, " report")
		m, cmd = key(m, "enter")
		if m.searching || m.query != "weekly report" || cmd == nil {
			t.Fatal("enter did not submit header query")
		}
	}
}
