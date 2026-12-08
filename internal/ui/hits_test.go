package ui

import (
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// Every clickable zone must sit on what it names in the drawn frame, at
// every width the footer reflows for.
func TestZonesSitOnTheirDrawnTargets(t *testing.T) {
	t.Setenv("POSTE_NO_IMAGES", "1")
	for _, width := range []int{70, 90, 140} {
		m := fixture(t)
		m.width, m.height = width, 30
		content, all := m.screen()
		rows := strings.Split(content, "\n")
		keys := 0
		for _, z := range all {
			id := z.id
			cell := func(dx int) string {
				return ansi.Strip(ansi.Cut(rows[z.bounds.Min.Y], z.bounds.Min.X+dx, z.bounds.Max.X))
			}
			switch kind, value, _ := strings.Cut(id, ":"); kind {
			case "key":
				keys++
				if !strings.HasPrefix(strings.TrimSpace(cell(0)), value+" ") {
					t.Fatalf("width %d: zone %s covers %q", width, id, cell(0))
				}
			case "message":
				index, _ := strconv.Atoi(value)
				if from := oneLine(m.messages[index].From); !strings.Contains(cell(0), from[:min(4, len(from))]) {
					t.Fatalf("width %d: zone %s covers %q", width, id, cell(0))
				}
			}
		}
		if keys == 0 {
			t.Fatalf("width %d: footer drew no key buttons", width)
		}
	}
}

func TestClickingFooterHintPressesItsKey(t *testing.T) {
	t.Setenv("POSTE_NO_IMAGES", "1")
	m := fixture(t)
	m.width, m.height = 140, 30
	_, all := m.screen()
	for _, z := range all {
		if z.id == "key:#" {
			n, _ := m.Update(mouseMsg{X: z.bounds.Min.X + 1, Y: z.bounds.Min.Y, Button: tea.MouseLeft, Action: mousePress})
			if n.(Model).confirm != confirmTrash {
				t.Fatal("clicking the trash hint did not ask to trash")
			}
			return
		}
	}
	t.Fatal("no trash hint drawn")
}

func TestHitDrawnKeyTracksSetupAndPrivacyFields(t *testing.T) {
	m := blankModel(false, nil)
	base := m.drawnKey()

	m2 := m
	m2.setupReturnToMail = true
	if m2.drawnKey() == base {
		t.Fatal("setupReturnToMail did not change drawnKey")
	}

	m2 = m
	m2.returnAccount = "other@example.com"
	if m2.drawnKey() == base {
		t.Fatal("returnAccount did not change drawnKey")
	}

	m2 = m
	m2.onboarding.returnToFinish = true
	if m2.drawnKey() == base {
		t.Fatal("onboarding.returnToFinish did not change drawnKey")
	}

	m2 = m
	m2.prefs.HideEmailAddresses = true
	if m2.drawnKey() == base {
		t.Fatal("prefs.HideEmailAddresses did not change drawnKey")
	}

	m2 = m
	m2.setupIMAPSecurity = "starttls"
	if m2.drawnKey() == base {
		t.Fatal("setupIMAPSecurity did not change drawnKey")
	}

	m2 = m
	m2.setupSMTPSecurity = "starttls"
	if m2.drawnKey() == base {
		t.Fatal("setupSMTPSecurity did not change drawnKey")
	}
}
