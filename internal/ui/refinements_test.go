package ui

import (
	"fmt"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"poste/internal/mailbox"
	"strings"
	"testing"
	"time"
)

func TestRefreshKeepsSelectionAndListOnFailure(t *testing.T) {
	m := fixture(t)
	m.displayedKey = m.folderPath() + "\x00"
	m.cursor = 3
	original := m.messages[3].UID
	m.viewport.SetContent(strings.Repeat("line\n", 100))
	m.viewport.SetYOffset(8)
	m, cmd := key(m, "R")
	if cmd == nil || len(m.messages) == 0 || m.restoreUID != original {
		t.Fatal("refresh erased current view")
	}
	n, _ := m.Update(loaded{err: fmt.Errorf("offline")})
	m = n.(Model)
	if len(m.messages) == 0 || m.messages[m.cursor].UID != original {
		t.Fatal("network failure lost inbox")
	}
	m, _ = key(m, "R")
	page := append([]mailbox.Message{{UID: 999}}, m.messages...)
	n, _ = m.Update(loaded{page: mailbox.Page{Messages: page, Total: len(page)}})
	m = n.(Model)
	if m.messages[m.cursor].UID != original {
		t.Fatal("new incoming mail changed selected message")
	}
}
func TestFolderChangeCannotUseOldUIDs(t *testing.T) {
	m := fixture(t)
	m.displayedKey = m.folderPath() + "\x00"
	m.folder = 1
	_ = m.load()
	if len(m.messages) != 0 || m.letter != nil {
		t.Fatal("old folder data survived mailbox change")
	}
}
func TestResizeAndImagesPreserveReadingPosition(t *testing.T) {
	m := fixture(t)
	m.letter.Body = strings.Repeat("Some text on a line.\n", 150)
	m.letter.HTML = "" // Exercise a long plain-text message.
	m.updateBody()
	m.viewport.SetYOffset(20)
	m.updateBody()
	if m.viewport.YOffset != 20 {
		t.Fatal("rerender reset scroll")
	}
	m.imageToken = 8
	n, _ := m.Update(imageResult{token: 8, content: "\nimage"})
	m = n.(Model)
	if m.viewport.YOffset != 20 {
		t.Fatal("late image reset scroll")
	}
}
func TestDatesUseViewerTimezone(t *testing.T) {
	zone := time.FixedZone("IST", 19800)
	now := time.Date(2026, 9, 14, 2, 0, 0, 0, zone)
	utc := time.Date(2026, 9, 13, 20, 0, 0, 0, time.UTC)
	if got := localListDate(utc, now); got != "01:30" {
		t.Fatalf("date=%q", got)
	}
}
func TestMousePreviewDoesNotMarkRead(t *testing.T) {
	m := fixture(t)
	n, cmd := m.Update(tea.MouseMsg{X: 25, Y: mailTopPadding + m.listHeaderHeight() + messageRowHeight, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	m = n.(Model)
	if m.cursor != 1 || m.busy || m.letter == nil || m.letter.UID != m.messages[1].UID {
		t.Fatal("mouse should preview, not mutate mail")
	}
	if !m.messages[1].Unread {
		t.Fatal("click marked mail read")
	}
	n, cmd = m.Update(tea.MouseMsg{X: 25, Y: mailTopPadding + m.listHeaderHeight() + messageRowHeight - 1, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if n.(Model).cursor != 1 || cmd != nil {
		t.Fatal("gap click selected another message")
	}
}
func TestFolderPickerAndLongSubjects(t *testing.T) {
	m := fixture(t)
	m, _ = key(m, "b")
	if !m.folderPicker || !strings.Contains(m.View(), "Mailboxes") {
		t.Fatal("missing folder picker")
	}
	m, _ = key(m, "j")
	if m.folderChoice != 1 {
		t.Fatal("picker selection failed")
	}
	m, _ = key(m, "esc")
	if m.folder != 0 {
		t.Fatal("cancel changed folder")
	}
	m.width = 80
	m.updateBody()
	shortHeight := m.viewport.Height
	m.letter.Subject = "This is a long subject that should wrap across multiple lines in the reading pane"
	m.updateBody()
	if !strings.Contains(m.subjectHeading(), "\n") {
		t.Fatal("subject still clipped to one line")
	}
	if m.viewport.Height >= shortHeight {
		t.Fatal("subject overlap with body")
	}
	for _, line := range strings.Split(m.View(), "\n") {
		if ansi.StringWidth(line) > 80 {
			t.Fatal("subject exceeded pane")
		}
	}
}
func TestListViewportDoesNotJumpOnEveryKey(t *testing.T) {
	m := fixture(t)
	m.height = 22
	m.cursor = 7
	m.ensureVisible()
	offset := m.offset
	m, _ = key(m, "k")
	if m.offset != offset {
		t.Fatal("list shifted despite selected row staying visible")
	}
}

func TestFolderPickerDuringSyncCannotMarkMessageRead(t *testing.T) {
	m := fixture(t)
	m.busy = true
	m, _ = key(m, "b")
	if !m.folderPicker {
		t.Fatal("picker unavailable during sync")
	}
	m, cmd := key(m, "enter")
	if !m.folderPicker || cmd != nil {
		t.Fatal("Enter fell through from loading picker")
	}
	if !m.messages[0].Unread {
		t.Fatal("picker changed read flag")
	}
}
func TestNextMessageKeepsReaderFocus(t *testing.T) {
	m := fixture(t)
	m.focus = paneReader
	m, _ = key(m, "]")
	if m.cursor != 1 || m.focus != paneReader || m.letter == nil || m.letter.UID != m.messages[1].UID {
		t.Fatal("next message navigation failed")
	}
	m, _ = key(m, "[")
	if m.cursor != 0 || m.focus != paneReader {
		t.Fatal("previous message navigation failed")
	}
}
