package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"poste/internal/terminaltext"
)

func TestReaderFindSearchesAndNavigatesOpenEmail(t *testing.T) {
	t.Setenv("POSTE_NO_IMAGES", "1")
	m := fixture(t)
	m.focus = 2
	m.letter.HTML = ""
	m.letter.Body = "Alpha at the top.\n" + strings.Repeat("Enough lines to move.\n", 40) + "Alpha at the bottom."
	m.updateBody()

	m, _ = key(m, "/")
	if !m.readerFind.editing || m.searching {
		t.Fatal("reader slash opened mailbox search")
	}
	m, _ = key(m, "alpha")
	if len(m.readerFind.matches) != 2 || m.readerFind.current != 0 {
		t.Fatalf("live find = %d matches at %d", len(m.readerFind.matches), m.readerFind.current)
	}
	m, _ = key(m, "enter")
	if m.readerFind.editing || !strings.Contains(ansi.Strip(m.reader(m.readerWidth(), m.contentHeight())), "/ alpha") {
		t.Fatal("settled query is not visible in the reader")
	}
	m, _ = key(m, "n")
	if m.readerFind.current != 1 || m.viewport.YOffset == 0 {
		t.Fatal("next match did not move through the email")
	}
	m, _ = key(m, "n")
	if m.readerFind.current != 0 {
		t.Fatal("next match did not wrap")
	}
	m, _ = key(m, "N")
	if m.readerFind.current != 1 {
		t.Fatal("previous match did not wrap")
	}
	m, _ = key(m, "esc")
	if m.readerFind.query != "" || len(m.readerFind.matches) != 0 {
		t.Fatal("escape did not clear reader find")
	}
}

func TestReaderFindKeepsShapedTextWidth(t *testing.T) {
	m := fixture(t)
	m.focus = 2
	m.letter.HTML = ""
	m.letter.Body = "कृपया अपना अनुभव साझा करें। कृपया फिर प्रयास करें।"
	m.updateBody()
	source := m.readerFind.source
	m.updateReaderFind("कृपया", false)
	if len(m.readerFind.matches) != 2 {
		t.Fatalf("Hindi matches = %d", len(m.readerFind.matches))
	}
	trimLines := func(text string) string {
		rows := strings.Split(strings.TrimSpace(text), "\n")
		for i := range rows {
			rows[i] = strings.TrimRight(rows[i], " ")
		}
		return strings.Join(rows, "\n")
	}
	want := trimLines(terminaltext.Plain(source))
	got := trimLines(terminaltext.Plain(m.viewport.View()))
	if got != want {
		t.Fatalf("highlight changed shaped text:\nwant %q\n got %q", want, got)
	}
}

func TestReaderFindDoesNotCloseConversation(t *testing.T) {
	m := fixture(t)
	cmd := m.openThread()
	next, _ := m.Update(cmd())
	m = next.(Model)
	m, _ = key(m, "/")
	if !m.thread.open || !m.readerFind.editing {
		t.Fatal("find closed the open conversation")
	}
}

func TestReaderFindAndMailboxSearchStayDistinct(t *testing.T) {
	m := fixture(t)
	m.focus = 2
	m, _ = key(m, "/")
	m, _ = key(m, "sample")
	m, _ = key(m, "enter")
	m.focus = 1
	m, _ = key(m, "/")
	if !m.searching || m.readerFind.query != "" {
		t.Fatal("mailbox search retained the reader query")
	}
}

func TestReaderFindRowIsClickableAndFits(t *testing.T) {
	for _, width := range []int{60, 109, 140} {
		m := fixture(t)
		m.width = width
		m.focus = 2
		m, _ = key(m, "/")
		m, _ = key(m, "sample")
		m, _ = key(m, "enter")
		for _, row := range strings.Split(m.View(), "\n") {
			if ansi.StringWidth(row) != width {
				t.Fatalf("find frame width = %d, want %d", ansi.StringWidth(row), width)
			}
		}
		reader := m.readerLeft()
		m.mouse(tea.MouseMsg{X: reader + 4, Y: m.readerBodyTop() - 1, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
		if !m.readerFind.editing {
			t.Fatal("click did not reopen the reader find field")
		}
	}
}

func TestReaderFindHighlightKeepsLinkClickable(t *testing.T) {
	m := fixture(t)
	m.readerFind.source = terminalLink("https://example.com", "Example")
	m.updateReaderFind("example", false)
	if got := linkAt(m.viewport.View(), screenPoint{0, 0}); got != "https://example.com" {
		t.Fatalf("matched link target = %q", got)
	}
}
