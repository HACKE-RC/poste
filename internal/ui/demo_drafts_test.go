package ui

import (
	"github.com/hacke-rc/poste/internal/mailbox"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/hacke-rc/poste/internal/account"
)

func demoDraftsMailbox(t *testing.T, m Model) Model {
	t.Helper()
	for i, f := range m.folders {
		if f.Role == mailbox.FolderDrafts {
			m.folder = i
			page, err := m.service.List(f.Path, "", 50)
			if err != nil {
				t.Fatal(err)
			}
			m.applyPage(page)
			m.cursor = 0
			return m
		}
	}
	t.Fatal("demo has no Drafts mailbox")
	return m
}

func demoDraftSubjects(t *testing.T, m Model) []string {
	t.Helper()
	page, err := m.service.List("Drafts", "", 50)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, msg := range page.Messages {
		out = append(out, msg.Subject)
	}
	return out
}

func selectSubject(t *testing.T, m Model, subject string) Model {
	t.Helper()
	for i, msg := range m.messages {
		if msg.Subject == subject {
			m.cursor = i
			return m
		}
	}
	t.Fatalf("no row %q in %v", subject, demoDraftSubjects(t, m))
	return m
}

// The demo shows the whole draft lifecycle without an account and without
// writing drafts to the configuration directory.
func TestDemoDraftsEditDiscardDeleteAndSave(t *testing.T) {
	m := demoDraftsMailbox(t, privacyFixture(t))
	m.width = 140
	if got := demoDraftSubjects(t, m); len(got) != 3 {
		t.Fatalf("sample drafts=%v", got)
	}
	m = selectSubject(t, m, "Friday plan")
	if footer := ansi.Strip(m.footerView()); !strings.Contains(footer, "Enter edit draft") || !strings.Contains(footer, "x delete") {
		t.Fatalf("draft row footer: %q", footer)
	}

	m, _ = key(m, "enter")
	if m.mode != modeCompose || !strings.HasPrefix(m.draft().Body, "Plan for Friday") {
		t.Fatalf("Enter did not edit the sample draft: mode=%s %q", m.mode, m.draft().Body)
	}
	m.compose[1].SetValue("Friday plan, final")
	m, _ = key(m, "ctrl+s")
	if got := demoDraftSubjects(t, m); !strings.Contains(strings.Join(got, "|"), "Friday plan, final") || len(got) != 3 {
		t.Fatalf("saved edit not in Drafts mailbox: %v", got)
	}

	m = demoDraftsMailbox(t, m)
	m = selectSubject(t, m, "Friday plan, final")
	m, _ = key(m, "enter")
	m.compose[1].SetValue("Unwanted edit")
	if err := m.persistDraft(account.DraftStateDraft); err != nil { // autosave
		t.Fatal(err)
	}
	m, _ = key(m, "esc")
	m, _ = key(m, "d")
	if got := demoDraftSubjects(t, m); !strings.Contains(strings.Join(got, "|"), "Friday plan, final") || strings.Contains(strings.Join(got, "|"), "Unwanted") {
		t.Fatalf("discard changes did not keep the draft as saved: %v", got)
	}

	m = demoDraftsMailbox(t, m)
	m = selectSubject(t, m, "Ideas for the newsletter")
	m, _ = key(m, "x")
	if m.menu.kind != menuDeleteDraft {
		t.Fatalf("x did not ask to delete: %q", m.menu.kind)
	}
	m, _ = key(m, "j")
	m, _ = key(m, "enter")
	if got := demoDraftSubjects(t, m); len(got) != 2 || strings.Contains(strings.Join(got, "|"), "Ideas") {
		t.Fatalf("deleted sample draft still listed: %v", got)
	}
	m.openDraftList(false)
	if items := m.menuItems(); len(items) != 2 {
		t.Fatalf("draft list and Drafts mailbox disagree: %d items", len(items))
	}
	m.menu = overlay{}

	m, _ = key(m, "c")
	m.compose[1].SetValue("Brand new note")
	m, _ = key(m, "ctrl+s")
	if got := demoDraftSubjects(t, m); len(got) != 3 || !strings.Contains(strings.Join(got, "|"), "Brand new note") {
		t.Fatalf("new saved draft missing from Drafts mailbox: %v", got)
	}

	entries, _ := os.ReadDir(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "poste"))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "compose-") {
			t.Fatalf("demo wrote a draft to the config directory: %s", e.Name())
		}
	}
}
