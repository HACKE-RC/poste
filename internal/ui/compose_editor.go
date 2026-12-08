package ui

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/hacke-rc/poste/internal/mailbox"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// Alt+E hands the message body to your own editor. Bubble Tea gives the
// terminal to the editor and takes it back, screen and mouse included, when
// the editor exits; the body is then read back into the composer.

type editorDone struct {
	id, dir, path string
	err           error
}

// editorCommand is the editor to run: the one set in Settings, else
// $VISUAL, else $EDITOR, else vi. It may carry arguments, as in "code -w".
func (m Model) editorCommand() []string {
	for _, value := range []string{m.prefs.Editor, os.Getenv("VISUAL"), os.Getenv("EDITOR")} {
		if words, ok := shellWords(value); ok && len(words) > 0 {
			return words
		}
		if fields := strings.Fields(value); len(fields) > 0 {
			return fields
		}
	}
	return []string{"vi"}
}

// quoteLetter is a reply's original as mail clients quote it: an
// attribution line, then every line of the message marked with ">".
func (m Model) quoteLetter(l *mailbox.Letter) string {
	body := l.Body
	if strings.TrimSpace(body) == "" && l.HTML != "" {
		body = plainHTMLBody(l.HTML)
	}
	body = strings.TrimSpace(strings.ReplaceAll(body, "\r\n", "\n"))
	if body == "" {
		return ""
	}
	who := oneLine(l.From)
	if who == "" {
		who = l.Address
	} else if l.Address != "" && !m.prefs.HideEmailAddresses {
		who += " <" + l.Address + ">"
	}
	var quoted strings.Builder
	fmt.Fprintf(&quoted, "On %s, %s wrote:\n", l.Date.Local().Format("Mon, 2 Jan 2006 at 15:04"), who)
	for line := range strings.SplitSeq(body, "\n") {
		line = strings.TrimRight(line, " \t")
		if line == "" || strings.HasPrefix(line, ">") {
			quoted.WriteString(">" + line + "\n")
		} else {
			quoted.WriteString("> " + line + "\n")
		}
	}
	return strings.TrimSuffix(quoted.String(), "\n")
}

// editorText is what the editor opens: the body, and below it the quoted
// original of a reply, unless the body already has it.
func (m Model) editorText() string {
	body := m.body.Value()
	if m.replyQuote == "" {
		return body
	}
	attribution, _, _ := strings.Cut(m.replyQuote, "\n")
	if strings.Contains(body, attribution) {
		return body
	}
	return strings.TrimRight(body, "\n") + "\n\n" + m.replyQuote + "\n"
}

func (m *Model) openEditor() tea.Cmd {
	dir, err := os.MkdirTemp("", "poste-editor-")
	if err != nil {
		m.setStatus("Cannot open the editor: "+err.Error(), true)
		return nil
	}
	path := filepath.Join(dir, "message.txt")
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err == nil {
		_, err = file.WriteString(m.editorText())
		err = errors.Join(err, file.Close())
	}
	if err != nil {
		_ = os.RemoveAll(dir)
		m.setStatus("Cannot open the editor: "+err.Error(), true)
		return nil
	}
	args := append(m.editorCommand(), path)
	id := m.draftID
	return tea.ExecProcess(exec.Command(args[0], args[1:]...), func(err error) tea.Msg {
		return editorDone{id: id, dir: dir, path: path, err: err}
	})
}

// acceptEditor reads the edited body back into the draft it was taken from.
func (m *Model) acceptEditor(v editorDone) tea.Cmd {
	if m.graphics != nil {
		m.graphics.sent = ""
	}
	data, err := os.ReadFile(v.path)
	if v.dir != "" {
		_ = os.RemoveAll(v.dir)
	} else if v.path != "" {
		_ = os.Remove(v.path)
	}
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

// quoteIncluded reports whether the reply's body already holds the quoted
// original, found by its attribution line.
func (m Model) quoteIncluded() bool {
	attribution, _, _ := strings.Cut(m.replyQuote, "\n")
	return m.replyQuote != "" && strings.Contains(m.body.Value(), attribution)
}

// composeQuoteRow, under the body of a reply, folds the original to one
// line: who wrote it, how long it is and whether it goes in this message,
// with the key that puts it in or takes it out at the right.
func (m Model) composeQuoteRow(width int) string {
	if m.replyQuote == "" {
		return ""
	}
	p := themeStyles()
	_, rest, _ := strings.Cut(m.replyQuote, "\n")
	lines := strings.Count(rest, "\n") + 1
	state, key := "", p.quiet.Render("Alt+Q add")
	if m.quoteIncluded() {
		state, key = " · in the message", p.quiet.Render("Alt+Q remove")
	}
	summary := fmt.Sprintf(" · %d line%s%s", lines, plural(lines), state)
	who := m.clip(m.replyQuoteFrom, max(1, width-8-2-lipgloss.Width(summary)-lipgloss.Width(key)-2))
	row := p.quiet.Render("Quote   ") + lipgloss.NewStyle().Foreground(p.secondary).Render("▸ "+who) + p.quiet.Render(summary)
	return row + strings.Repeat(" ", max(2, width-lipgloss.Width(row)-lipgloss.Width(key))) + key
}

// toggleQuote puts the quoted original below the body, or takes it out
// again as long as it is still exactly as it was put in.
func (m *Model) toggleQuote() tea.Cmd {
	if m.replyQuote == "" {
		return nil
	}
	body := m.body.Value()
	if m.quoteIncluded() {
		block := "\n\n" + m.replyQuote
		if !strings.Contains(body, block) {
			m.setStatus("The quote was edited · remove it by hand", true)
			return nil
		}
		m.body.SetValue(strings.Replace(body, block, "", 1))
	} else {
		m.body.SetValue(strings.TrimRight(body, "\n") + "\n\n" + m.replyQuote)
	}
	m.focusCompose(2)
	return m.autosaveTimer()
}
