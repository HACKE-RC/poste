package ui

import (
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/hacke-rc/poste/internal/mailbox"
	"strings"
	"testing"
)

func TestSelectionActionsStayVisibleAtEveryWidth(t *testing.T) {
	for _, width := range []int{60, 70, 100, 140, 200} {
		m := fixture(t)
		m.width, m.height = width, 30
		m, _ = key(m, "V")
		m, _ = key(m, "j")
		m.syncing = true
		footer := ansi.Strip(m.footerView())
		// The one footer row keeps the count and Actions at every width,
		// and every button once there is room.
		wants := []string{"2 selected", "Enter Actions"}
		if width >= 100 {
			wants = append(wants, "e Archive", "s Star", "u Read", "# Trash", "m Move")
		}
		for _, want := range wants {
			if !strings.Contains(footer, want) {
				t.Fatalf("width %d missing %q: %s", width, want, footer)
			}
		}
		for _, line := range strings.Split(footer, "\n") {
			if lipgloss.Width(line) != width {
				t.Fatalf("width %d: toolbar overflows or lacks background: %q", width, line)
			}
		}
		if !strings.Contains(ansi.Strip(m.messageList(m.listWidth(), m.contentHeight())), "2 selected · Actions") {
			t.Fatal("missing selection summary above the emails")
		}
		button := m.selectionButtons()[0]
		m.mouseEvent(mouseMsg{X: button.start + 1, Y: m.height - 1, Button: tea.MouseLeft, Action: mousePress})
		if m.menu.kind != menuSelection || m.mailRange.active {
			t.Fatal("clicking All actions did not open the selection menu")
		}
		for _, want := range []string{"Star", "Remove star", "Mark read", "Mark unread", "Move to mailbox", "Apply label"} {
			if !strings.Contains(ansi.Strip(m.menuView()), want) {
				t.Fatalf("missing menu option %q", want)
			}
		}
	}
}

func TestSelectionStarIsExplicitInsteadOfCursorDependent(t *testing.T) {
	m := fixture(t)
	m.messages[0].Starred = true
	m.batchSelection = map[uint32]bool{m.messages[0].UID: true, m.messages[1].UID: true}
	m, cmd := key(m, "s")
	if cmd == nil {
		t.Fatal("selection star action did not run")
	}
	result := batchResultFrom(t, cmd)
	for _, item := range result.results {
		if !item.value || item.flag != mailbox.FlagStarred {
			t.Fatal("selection star depended on the cursor message's previous state")
		}
	}
}

func TestMessageClicksDoNotChangeBatchSelection(t *testing.T) {
	m := fixture(t)
	m.width, m.height = 140, 40
	m.batchSelection = map[uint32]bool{m.messages[0].UID: true}
	click := func(index int) {
		// This is the old checkbox column. It now behaves like the rest of the row.
		x := 23
		m.mouseEvent(mouseMsg{X: x, Y: mailTopPadding + m.listHeaderHeight() + index*m.rowHeight(), Button: tea.MouseLeft, Action: mousePress})
	}
	click(1)
	if len(m.batchSelection) != 1 || m.cursor != 1 {
		t.Fatal("clicking a message should open it without changing selection")
	}
	if !m.batchSelection[m.messages[0].UID] {
		t.Fatal("clicking the old checkbox column changed the selection")
	}
}

func TestMessageListHidesSelectionCheckboxes(t *testing.T) {
	m := fixture(t)
	m.width, m.height = 140, 40
	m.batchSelection = map[uint32]bool{m.messages[0].UID: true}
	list := ansi.Strip(m.messageList(m.listWidth(), m.contentHeight()))
	if strings.ContainsAny(list, "☐☑") {
		t.Fatal("message list rendered selection checkboxes")
	}
}

func TestSelectionMenuActionsApplyToBatchAndTrashConfirms(t *testing.T) {
	m := fixture(t)
	m, _ = key(m, "V")
	m, _ = key(m, "j")
	m, _ = key(m, "enter")
	m, cmd := key(m, "#")
	if cmd != nil || m.confirm != confirmTrash || len(m.batchSelection) != 2 || m.menu.kind != menuNone {
		t.Fatal("trash must preserve selection and ask before changing mail")
	}
	m, _ = key(m, "esc")
	m, _ = key(m, "enter")
	m, cmd = key(m, "u")
	if cmd == nil {
		t.Fatal("read action did not run")
	}
	result := batchResultFrom(t, cmd)
	if len(result.results) != 2 || len(result.failures) != 0 {
		t.Fatal("read action did not apply to both messages")
	}
	for _, item := range result.results {
		if !item.value {
			t.Fatal("mark read toggled an already-read message to unread")
		}
	}
}

func TestSelectionMenuCannotActOnCurrentMailAfterBatchClears(t *testing.T) {
	m := fixture(t)
	m, _ = key(m, " ")
	m, _ = key(m, "enter")
	// An in-flight batch can complete while its action menu is open.
	m.batchSelection = nil
	m, cmd := key(m, "u")
	if cmd != nil || m.busy || m.menu.kind != menuNone {
		t.Fatal("empty selection fell back to changing the current email")
	}
}

func TestMovePickerHidesGmailViews(t *testing.T) {
	m := fixture(t)
	m.openMenu(menuMove)
	for _, item := range m.menuItems() {
		switch item.title {
		case "Starred", "All mail", "Sent", "Drafts", "Important":
			t.Fatalf("move picker offered Gmail view %q as a destination", item.title)
		}
	}
}
