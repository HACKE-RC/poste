package ui

import (
	"errors"
	"fmt"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// terminalCopy returns the text a copy sends over OSC 52 and the status it
// reports, or ok=false when the copy did not target the terminal.
func terminalCopy(t *testing.T, msg tea.Msg) (text, status string, ok bool) {
	t.Helper()
	batch, ok := msg.(tea.BatchMsg)
	if !ok {
		return "", "", false
	}
	if len(batch) != 2 {
		t.Fatalf("terminal copy has %d commands", len(batch))
	}
	set := batch[0]()
	if want := fmt.Sprintf("%T", tea.SetClipboard("")()); fmt.Sprintf("%T", set) != want {
		t.Fatalf("first command is %T, not a clipboard write", set)
	}
	return fmt.Sprint(set), batch[1]().(readingActionResult).action, true
}

func TestClipboardSSHUsesTerminalInsteadOfRemoteDesktop(t *testing.T) {
	called := false
	native := func(string) error { called = true; return nil }
	text, status, ok := terminalCopy(t, copyResult("004219", native, true))
	if called {
		t.Fatal("SSH attempted remote desktop clipboard")
	}
	if !ok || text != "004219" {
		t.Fatalf("terminal clipboard got %q", text)
	}
	if status != "Sent to terminal clipboard" {
		t.Fatalf("misleading status %q", status)
	}
}

func TestScopedTerminalCopyReachesProgram(t *testing.T) {
	copy := func() tea.Msg { return copyResult("004219", nil, true) }
	batch, ok := scopeCommand(3, copy)().(tea.BatchMsg)
	if !ok || len(batch) != 2 {
		t.Fatal("scoping changed the terminal copy")
	}
	set, want := batch[0](), tea.SetClipboard("004219")()
	if fmt.Sprintf("%T %v", set, set) != fmt.Sprintf("%T %v", want, want) {
		t.Fatalf("Bubble Tea receives %#v instead of the clipboard write", set)
	}
	if status, ok := batch[1]().(scopedMessage); !ok || status.generation != 3 {
		t.Fatal("copy status escaped account scoping")
	}
}

func TestClipboardLocalAndFallback(t *testing.T) {
	native := func(text string) error {
		if text != "004219" {
			t.Fatal("changed code")
		}
		return nil
	}
	msg := copyResult("004219", native, false)
	if got, ok := msg.(readingActionResult); !ok || got.action != "Copied to clipboard" {
		t.Fatalf("local clipboard did not take priority: %#v", msg)
	}
	failed := func(string) error { return errors.New("Can't open display") }
	if text, _, ok := terminalCopy(t, copyResult("004219", failed, false)); !ok || text != "004219" {
		t.Fatal("terminal fallback failed")
	}
}
