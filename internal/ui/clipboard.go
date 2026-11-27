package ui

import (
	"os"

	tea "charm.land/bubbletea/v2"
	"github.com/atotto/clipboard"
)

func copyText(text string) tea.Cmd {
	remote := os.Getenv("SSH_TTY") != "" || os.Getenv("SSH_CONNECTION") != ""
	return func() tea.Msg { return copyResult(text, clipboard.WriteAll, remote) }
}

// copyResult prefers the desktop clipboard and otherwise asks Bubble Tea to
// send OSC 52 to the connected terminal. Over SSH, a working desktop clipboard
// would belong to the remote host, so the terminal is always the target.
func copyResult(text string, native func(string) error, remote bool) tea.Msg {
	if !remote {
		if err := native(text); err == nil {
			return readingActionResult{action: "Copied to clipboard"}
		}
	}
	// OSC 52 has no success acknowledgement: do not claim the terminal accepted it.
	sent := func() tea.Msg { return readingActionResult{action: "Sent to terminal clipboard"} }
	return tea.BatchMsg{tea.SetClipboard(text), sent}
}
