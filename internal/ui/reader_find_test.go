package ui

import (
	"strings"
	"testing"

	"github.com/hacke-rc/poste/internal/terminaltext"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestReaderFindSearchesAndNavigatesOpenEmail(t *testing.T) {
	t.Setenv("POSTE_NO_IMAGES", "1")
	m := fixture(t)
	m.focus = paneReader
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
	if m.readerFind.current != 1 || m.viewport.YOffset() == 0 {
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
	m.focus = paneReader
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
	m.focus = paneReader
	m, _ = key(m, "/")
	m, _ = key(m, "sample")
	m, _ = key(m, "enter")
	m.focus = paneList
	m, _ = key(m, "/")
	if !m.searching || m.readerFind.query != "" {
		t.Fatal("mailbox search retained the reader query")
	}
}

func TestReaderFindRowIsClickableAndFits(t *testing.T) {
	for _, width := range []int{60, 109, 140} {
		m := fixture(t)
		m.width = width
		m.focus = paneReader
		m, _ = key(m, "/")
		m, _ = key(m, "sample")
		m, _ = key(m, "enter")
		for _, row := range strings.Split(m.frame(), "\n") {
			if ansi.StringWidth(row) != width {
				t.Fatalf("find frame width = %d, want %d", ansi.StringWidth(row), width)
			}
		}
		reader := m.readerLeft()
		m.mouseEvent(mouseMsg{X: reader + 4, Y: m.readerBodyTop() - 1, Button: tea.MouseLeft, Action: mousePress})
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

func TestReaderFindCellsCountsZeroWidthSourceText(t *testing.T) {
	for _, test := range []struct {
		name, source, query string
		start, end          int
	}{
		{"after accent", "a\u0301X", "X", 1, 2},
		{"after multiple marks", "a\u0301\u0323X", "X", 1, 2},
		{"accented letter", "a\u0301X", "a\u0301", 0, 1},
		{"mark alone", "a\u0301X", "\u0301", 0, 1},
		{"after joiner", "a\u200dX", "X", 1, 2},
		{"after tab", "a\tX", "X", 1, 2},
		{"styled accent", "\x1b[1ma\x1b[0m\u0301X", "X", 1, 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			plain := terminaltext.Plain(test.source)
			from := strings.Index(plain, test.query)
			if from < 0 {
				t.Fatalf("query %q missing from plain source %q", test.query, plain)
			}
			start, end := readerFindCells(test.source, from, from+len(test.query))
			if start != test.start || end != test.end {
				t.Fatalf("cells = [%d,%d), want [%d,%d)", start, end, test.start, test.end)
			}
		})
	}
}

func TestReaderFindTextKeepsMarksWithoutStyleControls(t *testing.T) {
	text := "a\u0301\u0323X\u200d"
	styled := "\x1b[1m" + text + "\x1b[0m\x1b]0;hidden title\a\a"
	if got := readerFindText(styled); got != text {
		t.Fatalf("highlight text = %q, want %q", got, text)
	}
}

func TestReaderFindHighlightPreservesCombiningText(t *testing.T) {
	for _, query := range []string{"X", "a\u0301\u0323", "\u0301", "Y"} {
		t.Run(query, func(t *testing.T) {
			m := fixture(t)
			text := "a\u0301\u0323X\u0301Y"
			m.readerFind.source = "\x1b[1m" + text + "\x1b[0m"
			m.updateReaderFind(query, false)
			if want := strings.Count(text, query); len(m.readerFind.matches) != want {
				t.Fatalf("matches = %d, want %d", len(m.readerFind.matches), want)
			}
			if got := strings.TrimSpace(terminaltext.Plain(m.viewport.View())); got != text {
				t.Fatalf("highlight changed source: got %q, want %q", got, text)
			}
		})
	}
}

func TestReaderFindStylesOnlyCurrentMatchAsActive(t *testing.T) {
	m := fixture(t)
	m.readerFind.source = "Alpha alpha"
	m.updateReaderFind("alpha", false)
	p := themeStyles()
	active := lipgloss.NewStyle().Background(p.sage).Foreground(p.ink).Bold(true)
	regular := lipgloss.NewStyle().Background(p.selectedBG).Foreground(p.paper)
	if view := m.viewport.View(); !strings.Contains(view, active.Render("Alpha")) || !strings.Contains(view, regular.Render("alpha")) {
		t.Fatalf("initial match styling = %q", view)
	}
	m.moveReaderFind(1)
	if view := m.viewport.View(); !strings.Contains(view, regular.Render("Alpha")) || !strings.Contains(view, active.Render("alpha")) {
		t.Fatalf("next match styling = %q", view)
	}
}

// The dots beside an open conversation's sender, and in the attachments
// heading, each open what they stand for.
func TestPageDotsAreClickable(t *testing.T) {
	t.Setenv("POSTE_NO_IMAGES", "1")
	t.Setenv("HOME", t.TempDir())
	click := func(m Model, x, y int) Model {
		n, _ := m.Update(mouseMsg{X: x, Y: y, Button: tea.MouseLeft, Action: mousePress})
		return n.(Model)
	}
	// dot finds the n-th dot (from 0) on the screen's row that has want in it.
	dot := func(m Model, want string, n int) (int, int) {
		for y, line := range strings.Split(ansi.Strip(m.frame()), "\n") {
			at := strings.LastIndex(line, want)
			if at < 0 || !strings.Contains(line[at:], "○") {
				continue // the list's unread marks are ● too
			}
			x, seen := ansi.StringWidth(line[:at]), 0
			for _, r := range line[at:] {
				if r == '●' || r == '○' {
					if seen == n {
						return x, y
					}
					seen++
				}
				x += ansi.StringWidth(string(r))
			}
		}
		t.Fatalf("no dot %d on the %q row:\n%s", n, want, ansi.Strip(m.frame()))
		return 0, 0
	}

	m := fixture(t)
	m.width, m.height = 120, 34
	cmd := m.openThread()
	n, _ := m.Update(cmd())
	m = n.(Model)
	count := len(m.thread.entries)
	if count < 2 || count > maxDots {
		t.Fatalf("fixture conversation has %d replies", count)
	}
	target := 0
	if m.thread.active == 0 {
		target = count - 1
	}
	sender := oneLine(m.thread.entries[m.thread.active].From)
	x, y := dot(m, clip(sender, 12), target)
	m = click(m, x, y)
	if m.thread.active != target {
		t.Fatalf("clicking dot %d opened reply %d", target, m.thread.active)
	}

	m = fixture(t)
	m.width, m.height = 120, 34
	m, _ = key(m, "A")
	if len(m.attachments.parts) < 3 {
		t.Fatalf("fixture has %d attachments", len(m.attachments.parts))
	}
	x, y = dot(m, "Attachments", 2)
	m = click(m, x, y)
	if m.attachments.selected != 2 {
		t.Fatalf("clicking the third dot selected file %d", m.attachments.selected)
	}
}
