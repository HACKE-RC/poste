package ui

import (
	"fmt"
	"io"
	"os"
	"sync/atomic"

	"github.com/atotto/clipboard"
	"github.com/aymanbagabas/go-osc52/v2"
	tea "github.com/charmbracelet/bubbletea"
)

type clipboardSink struct{ writer io.Writer }

var terminalClipboard atomic.Pointer[clipboardSink]

// SetClipboardOutput shares the synchronized TUI output writer. Clipboard
// sequences are emitted only for an explicit copy action, never on repaint.
func SetClipboardOutput(writer io.Writer) {
	if writer == nil {
		terminalClipboard.Store(nil)
		return
	}
	terminalClipboard.Store(&clipboardSink{writer})
}

func copyText(text string) tea.Cmd {
	return func() tea.Msg {
		var writer io.Writer
		if sink := terminalClipboard.Load(); sink != nil {
			writer = sink.writer
		}
		remote := os.Getenv("SSH_TTY") != "" || os.Getenv("SSH_CONNECTION") != ""
		action, err := writeClipboard(text, clipboard.WriteAll, writer, remote)
		return readingActionResult{action: action, err: err}
	}
}

func writeClipboard(text string, native func(string) error, terminal io.Writer, remote bool) (string, error) {
	// Over SSH, a working desktop clipboard would belong to the remote host.
	// Always target the connected terminal instead when output is available.
	if !remote || terminal == nil {
		if err := native(text); err == nil {
			return "Copied to clipboard", nil
		} else if terminal == nil {
			return "", fmt.Errorf("copy to clipboard: %w", err)
		}
	}
	if _, err := osc52.New(text).WriteTo(terminal); err != nil {
		return "", fmt.Errorf("copy to terminal clipboard: %w", err)
	}
	// OSC 52 has no success acknowledgement: do not claim the terminal accepted it.
	return "Sent to terminal clipboard", nil
}
