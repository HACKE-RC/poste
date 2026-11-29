package ui

import (
	"regexp"
	"strings"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// Deliberately accepts local domains and international addresses too. This is a
// display filter, not an address validator; concealing too much is safer here.
var displayedEmail = regexp.MustCompile("(?:\"(?:[^\"\\\\\r\n]|\\\\.)+\"|[\\pL\\pM\\pN.!#$%&'*+/=?^_`{|}~-]+)@(?:\\[[^\\]\r\n]+\\]|[\\pL\\pM\\pN_.-]+)")

func maskEmailAddresses(text string) string {
	if !strings.ContainsRune(text, '@') && !strings.Contains(text, "\x1b]8;") {
		return text
	}
	if !strings.ContainsRune(text, '\x1b') {
		return displayedEmail.ReplaceAllStringFunc(text, func(address string) string {
			return strings.Repeat("*", ansi.StringWidth(address))
		})
	}
	// Styling and the input cursor can split an address into several runs.
	// Match visible text, then replace its cells without discarding styles.
	plain := ansi.Strip(text)
	matches := displayedEmail.FindAllStringIndex(plain, -1)
	var out strings.Builder
	out.Grow(len(text))
	offset, match := 0, 0
	for len(text) > 0 {
		seq, width, n, _ := ansi.DecodeSequence(text, 0, nil)
		if n == 0 {
			break
		}
		text = text[n:]
		if strings.HasPrefix(seq, "\x1b]8;") {
			// Hovering a terminal hyperlink must not reveal a mailto address.
			continue
		}
		if strings.HasPrefix(seq, "\x1b") {
			out.WriteString(seq)
			continue
		}
		for match < len(matches) && offset >= matches[match][1] {
			match++
		}
		if match < len(matches) && offset+len(seq) > matches[match][0] {
			out.WriteString(strings.Repeat("*", width))
		} else {
			out.WriteString(seq)
		}
		offset += len(seq)
	}
	return out.String()
}

func (m Model) privateText(text string) string {
	if !m.prefs.HideEmailAddresses {
		return text
	}
	return maskEmailAddresses(text)
}

// Mask before layout so even clipped addresses and wrapped bodies stay private.
func (m Model) clip(text string, width int) string { return clip(m.privateText(text), width) }
func (m Model) wrap(text string, width int) string { return wrap(m.privateText(text), width) }

// inputView draws a text input as private mode shows it, with the terminal
// cursor it asks for when focused, relative to the input.
func (m Model) inputView(input textinput.Model, address bool) (string, *tea.Cursor) {
	if m.prefs.HideEmailAddresses {
		input.Placeholder = m.privateText(input.Placeholder)
		if address {
			// Also conceal partially typed addresses, before an @ exists.
			input.EchoMode, input.EchoCharacter = textinput.EchoPassword, '*'
		} else if value := m.privateText(input.Value()); value != input.Value() {
			position := input.Position()
			input.Validate = nil
			input.SetValue(value)
			input.SetCursor(position)
		}
	}
	return input.View(), input.Cursor()
}

func (m Model) bodyView() string {
	view, _ := m.bodyViewAndCursor()
	return view
}

// bodyViewAndCursor renders the body and computes its terminal cursor in one
// layout pass (avoiding double vimLayout or double displayBody work).
func (m Model) bodyViewAndCursor() (string, *tea.Cursor) {
	if m.prefs.VimBindings {
		if m.body.Value() == "" {
			body := m.displayBody()
			return m.markBody(body.View()), body.Cursor()
		}
		view, cursor := m.vimBodyViewAndCursor()
		return m.markBody(view), cursor
	}
	body := m.displayBody()
	return m.markBody(body.View()), body.Cursor()
}

// bodyCursorCell is the terminal cursor of the focused body, relative to it.
func (m Model) bodyCursorCell() *tea.Cursor {
	if m.prefs.VimBindings && m.body.Value() != "" {
		return m.vimBodyCursor()
	}
	return m.displayBody().Cursor()
}

// displayBody is the body as drawn: in private mode, a copy that masks
// addresses.
func (m Model) displayBody() textarea.Model {
	value := m.body.Value()
	masked := value
	if m.prefs.HideEmailAddresses {
		masked = m.privateText(value)
	}
	if value == masked {
		return m.body
	}
	// Build only the display copy. Never put masked text into a draft or send.
	body := m.body
	line, column := body.Line(), body.LineInfo().StartColumn+body.LineInfo().ColumnOffset
	body.SetValue(masked)
	for body.Line() > line {
		body.CursorUp()
	}
	body.SetCursorColumn(column)
	return body
}
