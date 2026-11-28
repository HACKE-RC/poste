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
