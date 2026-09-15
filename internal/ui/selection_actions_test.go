package ui

import (
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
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
		for _, want := range []string{"2 selected", "↑/↓ extend", "Esc clear", "Enter Actions", "e Archive", "s Star", "u Read", "# Trash"} {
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
		m.mouse(tea.MouseMsg{X: button.start + 1, Y: m.height - 1, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
		if m.menu.kind != "selection" || m.mailRange.active {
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
	result := cmd().(batchResult)
	for _, item := range result.results {
		if !item.value || item.flag != `\Flagged` {
			t.Fatal("selection star depended on the cursor message's previous state")
		}
	}
}

func TestCheckboxClicksToggleWithoutExtendingRange(t *testing.T) {
	m := fixture(t)
	m.width, m.height = 140, 40
	click := func(index, x int) {
		m.mouse(tea.MouseMsg{X: x, Y: mailTopPadding + m.listHeaderHeight() + index*m.rowHeight(), Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	}
	click(0, 23)
	click(2, 23)
	if len(m.batchSelection) != 2 || !m.batchSelection[m.messages[0].UID] || !m.batchSelection[m.messages[2].UID] {
		t.Fatal("checkboxes did not select independent messages")
	}
	click(0, 23)
	if len(m.batchSelection) != 1 || m.batchSelection[m.messages[0].UID] {
		t.Fatal("second click did not deselect")
	}
	click(1, 30)
	if len(m.batchSelection) != 1 || m.cursor != 1 {
		t.Fatal("clicking message text should open it without changing selection")
	}
}

func TestSelectionMenuActionsApplyToBatchAndTrashConfirms(t *testing.T) {
	m := fixture(t)
	m, _ = key(m, "V")
	m, _ = key(m, "j")
	m, _ = key(m, "enter")
	m, cmd := key(m, "#")
	if cmd != nil || m.confirm != "trash" || len(m.batchSelection) != 2 || m.menu.kind != "" {
		t.Fatal("trash must preserve selection and ask before changing mail")
	}
	m, _ = key(m, "esc")
	m, _ = key(m, "enter")
	m, cmd = key(m, "u")
	if cmd == nil {
		t.Fatal("read action did not run")
	}
	result := cmd().(batchResult)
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
	if cmd != nil || m.busy || m.menu.kind != "" {
		t.Fatal("empty selection fell back to changing the current email")
	}
}
