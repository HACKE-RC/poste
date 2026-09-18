package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/spinner"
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
		if m.focus != 2 {
			t.Fatal("tab did not focus reader")
		}
		if strings.Contains(ansi.Strip(m.messageList(m.listWidth(), m.contentHeight())), "━━━") {
			t.Fatal("list retained focus cue")
		}
		reader := ansi.Strip(m.reader(m.readerWidth(), m.contentHeight()))
		if strings.Count(reader, "━━━") != 1 {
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
		if strings.Count(ansi.Strip(m.reader(m.readerWidth(), m.contentHeight())), "━━━") != 1 {
			t.Fatal("fullscreen reader lost focus cue")
		}
		m.attachments.focused = true
		if strings.Contains(ansi.Strip(m.reader(m.readerWidth(), m.contentHeight())), "━━━") {
			t.Fatal("reader claims focus while attachments own it")
		}
	}
}

func TestDividerProgressTracksWorkAndPreservesWidth(t *testing.T) {
	for _, operation := range []string{"refresh", "read", "otp", "fullscreen refresh"} {
		t.Run(operation, func(t *testing.T) {
			m := fixture(t)
			m.width, m.height = 100, 35
			m.focus = 2
			switch operation {
			case "refresh":
				m.syncing = true
			case "fullscreen refresh":
				m.syncing, m.readerFullscreen = true, true
			case "read":
				m.reading = true
			case "otp":
				m.otp.busy = true
			}
			view := func() string {
				if operation == "refresh" {
					return ansi.Strip(m.messageList(m.listWidth(), m.contentHeight()))
				}
				return ansi.Strip(m.reader(m.readerWidth(), m.contentHeight()))
			}
			first := view()
			next, _ := m.Update(spinner.TickMsg{})
			m = next.(Model)
			if first == view() || !strings.Contains(view(), "━━━") {
				t.Fatal("work did not animate the pane divider")
			}
			if strings.Contains(ansi.Strip(m.footerView()), "━━━") {
				t.Fatal("duplicate footer progress")
			}
		})
	}
	m := fixture(t)
	for frame := 0; frame < 40; frame++ {
		m.saveProgressFrame = frame
		for _, width := range []int{0, 1, 2, 10, 80} {
			if got := ansi.StringWidth(m.focusDivider(width, true, true)); got != width {
				t.Fatalf("frame %d: width %d became %d", frame, width, got)
			}
		}
	}
}
