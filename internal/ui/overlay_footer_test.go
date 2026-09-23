package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func popupFooter(m Model) []string {
	lines := strings.Split(ansi.Strip(m.menuView()), "\n")
	var inner []string
	for _, line := range lines {
		if i := strings.Index(line, "│"); i >= 0 {
			if j := strings.LastIndex(line, "│"); j > i {
				inner = append(inner, strings.TrimSpace(line[i+len("│"):j]))
			}
		}
	}
	for i := len(inner) - 1; i >= 0; i-- {
		if strings.HasPrefix(inner[i], "───") {
			return inner[i+1:]
		}
	}
	return nil
}

func TestPopupFooterKeepsDescriptionOutcomeAndKeysApart(t *testing.T) {
	m := privacyFixture(t)
	m.width, m.height = 120, 36
	m.setStatus("Refreshed 08:34", false)
	m.openMenu("notifications")
	footer := popupFooter(m)
	if len(footer) != 3 || !strings.HasPrefix(footer[0], "Local alerts for new mail") || footer[1] != "" || !strings.HasPrefix(footer[2], "Enter ←/→ change") {
		t.Fatalf("footer is not description / empty outcome / keys: %q", footer)
	}
	m.setStatus("Saved", false)
	if footer = popupFooter(m); footer[1] != "Saved" {
		t.Fatalf("popup outcome not shown: %q", footer)
	}
	m.openMenu("appearance")
	m.setStatus("Saved", false)
	if footer = popupFooter(m); footer[1] != "Saved" {
		t.Fatalf("repeated outcome hidden in a newly opened popup: %q", footer)
	}
	for _, kind := range []string{"settings", "appearance", "reading", "sync", "composing", "notifications"} {
		m.openMenu(kind)
		for _, item := range m.menuItems() {
			if strings.Contains(item.detail, "Enter") || strings.Contains(item.detail, "Left/Right") {
				t.Errorf("%s/%s description gives key instructions: %q", kind, item.id, item.detail)
			}
		}
	}
}

func TestContentSizedPopupRowsStayClickable(t *testing.T) {
	m := privacyFixture(t)
	m.width, m.height = 120, 36
	m.openMenu("notifications")
	x, y, _, h := m.menuGeometry()
	if h >= 30 {
		t.Fatalf("five-item popup still uses the full height: %d", h)
	}
	for i, item := range m.menuItems() {
		m.openMenu("notifications")
		m.menuMouse(tea.MouseMsg{X: x + 5, Y: y + 5 + i, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
		// The quiet hours row opens its editor; every other row toggles in place.
		if item.id == "notify-hours" && m.menu.kind != "edit-notify-hours" || item.id != "notify-hours" && m.menu.cursor != i {
			t.Fatalf("click on row %d (%s) landed elsewhere: kind=%s cursor=%d", i, item.id, m.menu.kind, m.menu.cursor)
		}
	}
}

func TestPopupKeysBalanceAcrossLines(t *testing.T) {
	m := privacyFixture(t)
	m.width, m.height = 120, 36
	m.openMenu("accounts")
	lines := m.menuKeyLines(m.menuLayout().w)
	if len(lines) != 2 {
		t.Fatalf("accounts keys: %q", lines)
	}
	a, b := len(ansi.Strip(lines[0])), len(ansi.Strip(lines[1]))
	if a-b > 20 || b-a > 20 {
		t.Fatalf("unbalanced key lines: %q", lines)
	}
}
