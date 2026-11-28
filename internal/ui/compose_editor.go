package ui

import (
	"errors"
	"os"
	"os/exec"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// Alt+E hands the message body to your own editor. Bubble Tea gives the
// terminal to the editor and takes it back, screen and mouse included, when
// the editor exits; the body is then read back into the composer.

type editorDone struct {
	id, path string
	err      error
}

// editorCommand is the editor to run: the one set in Settings, else
// $VISUAL, else $EDITOR, else vi. It may carry arguments, as in "code -w".
func (m Model) editorCommand() []string {
	for _, value := range []string{m.prefs.Editor, os.Getenv("VISUAL"), os.Getenv("EDITOR")} {
		if fields := strings.Fields(value); len(fields) > 0 {
			return fields
		}
	}
	return []string{"vi"}
}

func (m *Model) openEditor() tea.Cmd {
	file, err := os.CreateTemp("", "poste-*.txt")
	if err == nil {
		_, err = file.WriteString(m.body.Value())
		err = errors.Join(err, file.Close())
	}
	if err != nil {
		m.setStatus("Cannot open the editor: "+err.Error(), true)
		return nil
	}
	args := append(m.editorCommand(), file.Name())
	id, path := m.draftID, file.Name()
	return tea.ExecProcess(exec.Command(args[0], args[1:]...), func(err error) tea.Msg {
		return editorDone{id, path, err}
	})
}

// acceptEditor reads the edited body back into the draft it was taken from.
func (m *Model) acceptEditor(v editorDone) tea.Cmd {
	data, err := os.ReadFile(v.path)
	os.Remove(v.path)
	if m.mode != modeCompose || v.id != m.draftID {
		return nil
	}
	if err = errors.Join(v.err, err); err != nil {
		m.setStatus("Editor: "+err.Error()+" · the message is unchanged", true)
		return nil
	}
	body := string(data)
	// Editors end the file with a newline; keep the body's own ending.
	if !strings.HasSuffix(m.body.Value(), "\n") {
		body = strings.TrimSuffix(body, "\n")
	}
	if body == m.body.Value() {
		m.focusCompose(2)
		return nil
	}
	m.body.SetValue(body)
	m.focusCompose(2)
	m.vim = composerVim{normal: m.vim.normal}
	m.toast("Message updated from "+m.editorCommand()[0], toastDone)
	return tea.Batch(m.autosaveTimer(), m.checkSpelling())
}
