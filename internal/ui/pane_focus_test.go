package ui

import (
	"strings"
	"testing"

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
