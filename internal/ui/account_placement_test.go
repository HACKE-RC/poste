package ui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"poste/internal/account"
	"poste/internal/mailbox"
)

func TestAccountSwitcherPinnedBelowScrollingMailboxes(t *testing.T) {
	for _, width := range []int{60, 109, 110, 140} {
		for _, height := range []int{18, 36} {
			t.Run(fmt.Sprintf("%dx%d", width, height), func(t *testing.T) {
				m := fixture(t)
				m.width, m.height = width, height
				m.email = "a@gmail.com"
				m.identities = []account.Identity{{Email: m.email, Name: "Do not show this alias"}}
				m.total = 24576
				for i := 0; i < 50; i++ {
					m.folders = append(m.folders, mailbox.Folder{Name: fmt.Sprintf("Label %d", i), Path: fmt.Sprintf("label-%d", i), Role: mailbox.FolderLabel})
				}
				m.folder = len(m.folders) - 1
				m.ensureVisible()
				m.updateBody()
				frame := ansi.Strip(m.View())
				rows := strings.Split(frame, "\n")
				if strings.TrimSpace(rows[0]) != "" {
					t.Fatal("mail panes touch the top edge")
				}
				if !strings.Contains(rows[height-4], m.email+" ▾") || strings.Count(frame, m.email) != 1 {
					t.Fatal("account is not pinned exactly once at bottom-left")
				}
				if strings.Contains(frame, "24576 messages") || strings.Contains(frame, "Do not show this alias") {
					t.Fatal("old headline or account alias remains")
				}
				if width >= 110 && !strings.Contains(frame, "Label 49") {
					t.Fatal("selected folder scrolled out of view")
				}
				m.messages = nil
				emptyRows := strings.Split(ansi.Strip(m.View()), "\n")
				if !strings.Contains(emptyRows[height-4], m.email+" ▾") {
					t.Fatal("empty mailbox displaced account control")
				}
				next, _ := m.Update(tea.MouseMsg{X: 3, Y: height - 4, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
				if next.(Model).menu.kind != menuAccounts {
					t.Fatal("visible account control is not clickable")
				}
			})
		}
	}
}

func TestFirstMessageClickAfterHeaderRemoval(t *testing.T) {
	for _, filtered := range []bool{false, true} {
		m := fixture(t)
		if filtered {
			m.query = "example"
		}
		// Locate the list row, not the same sender repeated in the reader.
		m.messages[0].From = "First list sender"
		m.cursor = 1
		point := textPoint(t, m, m.messages[0].From)
		next, _ := m.Update(tea.MouseMsg{X: point.x, Y: point.y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
		if next.(Model).cursor != 0 || next.(Model).menu.kind != menuNone {
			t.Fatal("click did not select the first rendered message")
		}
	}
}
