package ui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"poste/internal/mailbox"
)

func TestPageEndHintFitsAndOpensNextPage(t *testing.T) {
	for _, width := range []int{60, 109, 140} {
		for _, height := range []int{18, 36} {
			for _, compact := range []bool{false, true} {
				t.Run(fmt.Sprintf("%d-%d-%t", width, height, compact), func(t *testing.T) {
					m := fixture(t)
					m.width, m.height, m.prefs.Compact = width, height, compact
					m.messages = nil
					for i := 0; i < 20; i++ {
						m.messages = append(m.messages, mailbox.Message{UID: uint32(100 - i), Validity: 7, From: fmt.Sprintf("Sender %d", i), Subject: "Sample email"})
					}
					m.nextBefore, m.pageValidity = 81, 7
					m.cursor, m.offset = 0, 0
					if m.listEndRow() != -1 {
						t.Fatal("hint appears before reaching page end")
					}
					m.cursor = 19
					m.ensureVisible()
					frame := strings.Split(ansi.Strip(m.View()), "\n")
					y := mailTopPadding + m.listEndRow()
					if y >= mailTopPadding+m.contentHeight() || !strings.Contains(frame[y], "n  Move to next page") {
						t.Fatal("next-page hint clipped or missing")
					}
					if width < 110 && !strings.Contains(frame[height-4], m.email) {
						t.Fatal("hint displaced account switcher")
					}
					x := 3
					if width >= 110 {
						x += 22
					}
					next, cmd := m.Update(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
					m = next.(Model)
					if cmd == nil || m.pageIndex != 1 || m.anchor().before != 81 {
						t.Fatal("hint did not open next page")
					}
				})
			}
		}
	}
}

func TestLastAndEmptyPagesDoNotOfferNextPage(t *testing.T) {
	m := fixture(t)
	m.cursor = len(m.messages) - 1
	m.ensureVisible()
	m.nextBefore = 0
	for _, query := range []string{"", "from:someone"} {
		m.query = query
		view := ansi.Strip(m.messageList(m.listWidth(), m.contentHeight()))
		if strings.Contains(view, "Move to next page") || !strings.Contains(view, "End of ") {
			t.Fatal("last page advertised another page")
		}
	}
	m.messages = nil
	if m.listEndRow() != -1 || strings.Contains(ansi.Strip(m.messageList(m.listWidth(), m.contentHeight())), "End of ") {
		t.Fatal("empty mailbox has page-end hint")
	}
}
