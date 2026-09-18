package ui

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"poste/internal/terminaltext"
)

func TestClipboardSSHUsesTerminalInsteadOfRemoteDesktop(t *testing.T) {
	var output bytes.Buffer
	writer := terminaltext.NewWriter(&output)
	called := false
	native := func(string) error { called = true; return errors.New("Can't open display") }
	action, err := writeClipboard("004219", native, writer, true)
	if err != nil {
		t.Fatal(err)
	}
	if called {
		t.Fatal("SSH attempted remote desktop clipboard")
	}
	if got := output.String(); got != "\x1b]52;c;MDA0MjE5\a" {
		t.Fatalf("incorrect terminal clipboard payload %q", got)
	}
	if action != "Sent to terminal clipboard" {
		t.Fatalf("misleading status %q", action)
	}
}
func TestClipboardLocalAndFallback(t *testing.T) {
	var output bytes.Buffer
	native := func(text string) error {
		if text != "004219" {
			t.Fatal("changed code")
		}
		return nil
	}
	action, err := writeClipboard("004219", native, &output, false)
	if err != nil || action != "Copied to clipboard" || output.Len() != 0 {
		t.Fatal("local clipboard did not take priority")
	}
	failed := func(string) error { return errors.New("Can't open display") }
	if _, err := writeClipboard("004219", failed, &output, false); err != nil || output.Len() == 0 {
		t.Fatal("terminal fallback failed")
	}
	if _, err := writeClipboard("004219", failed, nil, false); err == nil || !strings.Contains(err.Error(), "Can't open display") {
		t.Fatal("missing transport failure was hidden")
	}
	if _, err := writeClipboard("004219", native, failingClipboardWriter{}, true); err == nil {
		t.Fatal("terminal write failure was hidden")
	}
}

type failingClipboardWriter struct{}

func (failingClipboardWriter) Write([]byte) (int, error) { return 0, errors.New("terminal closed") }
