package ui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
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
	m.openMenu(menuNotifications)
	footer := popupFooter(m)
	if len(footer) != 3 || !strings.HasPrefix(footer[0], "Local alerts for new mail") || footer[1] != "" || !strings.HasPrefix(footer[2], "Enter ←/→ change") {
		t.Fatalf("footer is not description / empty outcome / keys: %q", footer)
	}
	m.setStatus("Saved", false)
	if footer = popupFooter(m); footer[1] != "Saved" {
		t.Fatalf("popup outcome not shown: %q", footer)
	}
	m.openMenu(menuAppearance)
	m.setStatus("Saved", false)
	if footer = popupFooter(m); footer[1] != "Saved" {
		t.Fatalf("repeated outcome hidden in a newly opened popup: %q", footer)
	}
	for _, kind := range []menuKind{menuSettings, menuAppearance, menuReading, menuSync, menuComposing, menuNotifications} {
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
	m.openMenu(menuNotifications)
	layout := m.menuLayout()
	if layout.h >= 30 {
		t.Fatalf("five-item popup still uses the full height: %d", layout.h)
	}
	for i, item := range m.menuItems() {
		m.openMenu(menuNotifications)
		m.menuMouse(mouseMsg{X: layout.x + 5, Y: layout.y + 5 + i, Button: tea.MouseLeft, Action: mousePress})
		// The quiet hours row opens its editor; every other row toggles in place.
		if item.id == "notify-hours" && m.menu.kind != menuEditNotifyHours || item.id != "notify-hours" && m.menu.cursor != i {
			t.Fatalf("click on row %d (%s) landed elsewhere: kind=%s cursor=%d", i, item.id, m.menu.kind, m.menu.cursor)
		}
	}
}

func TestPopupKeysBalanceAcrossLines(t *testing.T) {
	m := privacyFixture(t)
	m.width, m.height = 120, 36
	m.openMenu(menuAccounts)
	lines := m.menuKeyLines(m.menuLayout().w)
	if len(lines) != 2 {
		t.Fatalf("accounts keys: %q", lines)
	}
	a, b := len(ansi.Strip(lines[0])), len(ansi.Strip(lines[1]))
	if a-b > 20 || b-a > 20 {
		t.Fatalf("unbalanced key lines: %q", lines)
	}
}

// A popup floats over the screen it was opened from. The mail stays readable
// around the card, drawn in the theme's faint line colour, and the card
// itself is whole.
func TestPopupFloatsOverDimmedScreen(t *testing.T) {
	m := fixture(t)
	m.width, m.height = 160, 40
	sender := m.messages[0].From
	if i := strings.Index(sender, " <"); i > 0 {
		sender = sender[:i]
	}
	if !strings.Contains(ansi.Strip(m.frame()), sender) {
		t.Fatalf("fixture list does not show %q", sender)
	}
	m.openMenu(menuCommands)
	frame := m.frame()
	plain := ansi.Strip(frame)
	if !strings.Contains(plain, "Command palette") || !strings.Contains(plain, sender) {
		t.Fatalf("popup frame lacks the card or the mail behind it:\n%s", plain)
	}
	r, g, b, _ := themeStyles().line.RGBA()
	faint := fmt.Sprintf("38;2;%d;%d;%d", r>>8, g>>8, b>>8)
	for _, row := range strings.Split(frame, "\n") {
		if strings.Contains(ansi.Strip(row), sender) && !strings.Contains(row, faint) {
			t.Fatalf("mail behind the popup is not dimmed: %q", row)
		}
	}
	card := strings.Split(ansi.Strip(m.menuView()), "\n")
	for y, row := range card {
		row = strings.TrimSpace(row)
		if row != "" && !strings.Contains(plain, row) {
			t.Fatalf("card row %d is not whole in the frame: %q", y, row)
		}
	}
}
