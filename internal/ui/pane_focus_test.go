package ui

import (
	"strings"
	"testing"

	"charm.land/bubbles/v2/spinner"
	"github.com/charmbracelet/x/ansi"
)

func TestPaneFocusFollowsNavigationWithoutMovingContent(t *testing.T) {
	for _, width := range []int{80, 140} {
		m := fixture(t)
		m.width, m.height = width, 35
		m.updateBody()
		before := ansi.Strip(m.viewContent())
		if !strings.Contains(ansi.Strip(m.messageList(m.listWidth(), m.contentHeight())), "━━━") {
			t.Fatal("list has no focus cue")
		}
		m, _ = key(m, "tab")
		if m.focus != paneReader {
			t.Fatal("tab did not focus reader")
		}
		if strings.Contains(ansi.Strip(m.messageList(m.listWidth(), m.contentHeight())), "━━━") {
			t.Fatal("list retained focus cue")
		}
		reader := ansi.Strip(m.reader(m.readerWidth(), m.contentHeight()))
		if strings.Count(reader, "\n   ━") != 1 {
			t.Fatal("reader must accent only its subject divider")
		}
		// Focus changes the rule, not the pane's text positions or dimensions.
		beforeRows := strings.Split(before, "\n")
		afterRows := strings.Split(ansi.Strip(m.viewContent()), "\n")
		for i := 0; i < m.contentHeight()+mailTopPadding; i++ {
			if strings.ReplaceAll(beforeRows[i], "━", "─") != strings.ReplaceAll(afterRows[i], "━", "─") {
				t.Fatalf("focus moved content at width %d row %d", width, i)
			}
		}
		m.toggleReaderFullscreen()
		if strings.Count(ansi.Strip(m.reader(m.readerWidth(), m.contentHeight())), "\n   ━") != 1 {
			t.Fatal("fullscreen reader lost focus cue")
		}
		m.attachments.focused = true
		if strings.Contains(ansi.Strip(m.reader(m.readerWidth(), m.contentHeight())), "━━━") {
			t.Fatal("reader claims focus while attachments own it")
		}
	}
}

func TestReaderMarkerTracksScrollNotBackgroundWork(t *testing.T) {
	for _, fullscreen := range []bool{false, true} {
		m := fixture(t)
		m.width, m.height, m.focus = 140, 35, paneReader
		m.readerFullscreen = fullscreen
		m.updateBody()
		m.viewport.SetContent(strings.Repeat("A line of mail\n", 200))
		width := m.readerWidth() - 6
		marker := func() int {
			for _, row := range strings.Split(ansi.Strip(m.reader(m.readerWidth(), m.contentHeight())), "\n") {
				if i := strings.Index(row, "━━━"); i >= 0 {
					if ansi.StringWidth(row[:i]) != 3 {
						t.Fatal("reading progress must stay anchored on the left")
					}
					return strings.Count(row, "━")
				}
			}
			t.Fatal("reader marker missing")
			return -1
		}
		m.viewport.GotoTop()
		if marker() != 3 {
			t.Fatal("start should retain the small focus cue")
		}
		m.viewport.SetYOffset((m.viewport.TotalLineCount() - m.readerBodyHeight()) / 2)
		middle := marker()
		if middle <= 3 || middle >= width || middle != int(float64(width)*m.viewport.ScrollPercent()) {
			t.Fatal("fill should match scroll progress", middle)
		}
		m.syncing, m.pendingMoves = true, map[uint32]pendingMove{1: {}}
		next, _ := m.Update(spinner.TickMsg{})
		m = next.(Model)
		if marker() != middle {
			t.Fatal("background work changed reading progress")
		}
		m.viewport.GotoBottom()
		if marker() != width {
			t.Fatal("end should fill the divider", marker(), width)
		}
		m.viewport.SetContent("Short message")
		if marker() != width {
			t.Fatal("a fully visible message should be complete")
		}
		m.viewport.SetContent(strings.Repeat("New message\n", 200))
		m.viewport.GotoTop()
		if marker() != 3 {
			t.Fatal("new long message retained previous progress")
		}
	}
}

func TestReadingDividerPreservesWidth(t *testing.T) {
	m := fixture(t)
	for _, progress := range []float64{-1, 0, .5, 1, 2} {
		for _, width := range []int{0, 1, 2, 10, 80} {
			if got := ansi.StringWidth(m.focusDivider(width, true, progress)); got != width {
				t.Fatalf("width %d became %d", width, got)
			}
		}
	}
}

// The list's focus bar grows as the selection moves down the list.
func TestListFocusBarFollowsTheSelection(t *testing.T) {
	m := fixture(t)
	m.width, m.height = 120, 34
	m.focus = paneList
	bar := func() int {
		for _, row := range strings.Split(ansi.Strip(m.messageList(m.listWidth(), m.contentHeight())), "\n") {
			if n := strings.Count(row, "━"); n > 0 {
				return n
			}
		}
		return 0
	}
	m.cursor = 0
	top := bar()
	m.cursor = len(m.messages) / 2
	middle := bar()
	m.cursor = len(m.messages) - 1
	bottom := bar()
	if !(top < middle && middle < bottom) || bottom != m.listWidth()-5 {
		t.Fatalf("bar cells at top, middle, bottom = %d, %d, %d; full is %d", top, middle, bottom, m.listWidth()-5)
	}
}
