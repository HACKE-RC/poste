package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// The footer is one row of keys. A status takes their place for a moment
// and they come back; a failure stays until the next key press.
func TestFooterStatusTakesOverTheKeysForAMoment(t *testing.T) {
	m := fixture(t)
	m.width, m.height = 120, 30
	footer := func() string { return ansi.Strip(m.footerView()) }
	if f := footer(); strings.Count(f, "\n") != 0 || !strings.Contains(f, "j/k move") {
		t.Fatalf("resting footer is not one row of keys: %q", f)
	}

	m.setStatus("Archived", false)
	if f := footer(); !strings.Contains(f, "Archived") || strings.Contains(f, "j/k move") {
		t.Fatalf("a new status did not take the keys' place: %q", f)
	}
	m.statusAt = time.Now().Add(-statusLife)
	if f := footer(); strings.Contains(f, "Archived") || !strings.Contains(f, "j/k move") {
		t.Fatalf("an old status did not give way to the keys: %q", f)
	}

	m.setStatus("Could not archive: offline", true)
	m.statusAt = time.Now().Add(-time.Minute)
	if f := footer(); !strings.Contains(f, "Could not archive") {
		t.Fatalf("a failure cleared before a key press: %q", f)
	}
	m, _ = key(m, "j")
	if f := footer(); strings.Contains(f, "Could not archive") || !strings.Contains(f, "j/k move") {
		t.Fatalf("a key press did not dismiss the failure: %q", f)
	}
}

// A queued change held for review leaves a ⚠ count in the footer, and a
// click on it opens Recent actions, where it is resolved.
func TestFooterMarksHeldChangesAndOpensRecentActions(t *testing.T) {
	m := fixture(t)
	m.width, m.height = 120, 30
	if strings.Contains(ansi.Strip(m.frame()), "⚠") {
		t.Fatal("a ⚠ with nothing held")
	}
	m.heldChanges = 2
	rows := strings.Split(ansi.Strip(m.frame()), "\n")
	last := rows[len(rows)-1]
	i := strings.Index(last, "⚠ 2")
	if i < 0 {
		t.Fatalf("no ⚠ count in the footer: %q", last)
	}
	m = spotlightClickAt(m, ansi.StringWidth(last[:i]), m.height-1)
	if m.menu.kind != menuHistory {
		t.Fatalf("clicking ⚠ opened %q, not Recent actions", m.menu.kind)
	}
}
