package ui

import (
	"bytes"
	"context"
	"image/color"
	"net/mail"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// The composer marks what may be wrong with a curly underline, as editors
// do: words the system spell checker does not know, recipients that are not
// addresses, and a mention of an attachment when none is attached.

// squiggle underlines cells of a drawn line with a curly line, keeping the
// line's own colours. spans are [start, end) cell ranges in order.
func squiggle(line string, spans []mark) string {
	if len(spans) == 0 {
		return line
	}
	var b strings.Builder
	b.Grow(len(line) + len(spans)*32)
	at := 0
	for _, s := range spans {
		open, end := squiggleOpen(s.color), "\x1b[24m\x1b[59m"
		b.WriteString(ansi.Cut(line, at, s.start))
		// A reset inside the word would end the underline early.
		seg := ansi.Cut(line, s.start, s.end)
		if strings.Contains(seg, "\x1b[") {
			seg = strings.ReplaceAll(seg, "\x1b[0m", "\x1b[0m"+open)
			seg = strings.ReplaceAll(seg, "\x1b[m", "\x1b[m"+open)
		}
		b.WriteString(open)
		b.WriteString(seg)
		b.WriteString(end)
		at = s.end
	}
	b.WriteString(ansi.TruncateLeft(line, at, ""))
	return b.String()
}

func squiggleOpen(c color.Color) string {
	return ansi.Style{}.UnderlineStyle(ansi.UnderlineCurly).UnderlineColor(c).String()
}

// mark is a span of cells to underline in one colour.
type mark struct {
	start, end int
	color      color.Color
}

// words calls fn with each word of plain text and the cells it spans. A word
// is letters and the apostrophes between them.
func words(plain string, fn func(word string, start, end int)) {
	var word []rune
	cell, start, end := 0, 0, 0 // end is where the word's last letter ends
	for _, r := range plain {
		rw := 1
		if r < 0x20 || r == 0x7f {
			rw = 0
		} else if r >= 0x80 {
			rw = ansi.StringWidth(string(r))
		}
		switch {
		case r < 0x80 && ((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')) || r >= 0x80 && unicode.IsLetter(r):
			if len(word) == 0 {
				start = cell
			}
			word = append(word, r)
			end = cell + rw
		case len(word) > 0 && (r == '\'' || r == '’'):
			word = append(word, r)
		default:
			if len(word) > 0 {
				fn(strings.TrimRight(string(word), "'’"), start, end)
				word = word[:0]
			}
		}
		cell += rw
	}
	if len(word) > 0 {
		fn(strings.TrimRight(string(word), "'’"), start, end)
	}
}

// attachmentWords mean the writer believes a file goes with the mail.
var attachmentWords = map[string]bool{"attached": true, "attachment": true, "attachments": true, "attaching": true, "enclosed": true}

// mentionsMissingAttachment reports whether the body speaks of a file that
// is not attached. Quoted lines, from the mail being answered, do not count.
func (m Model) mentionsMissingAttachment() bool {
	if len(m.draftFiles) > 0 {
		return false
	}
	for line := range strings.SplitSeq(m.body.Value(), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), ">") {
			continue
		}
		found := false
		words(line, func(w string, _, _ int) { found = found || attachmentWords[strings.ToLower(w)] })
		if found {
			return true
		}
	}
	return false
}

// markBody underlines the drawn body: unknown words in the warning colour,
// a mention of a missing attachment in brass.
func (m Model) markBody(view string) string {
	attach := m.mentionsMissingAttachment()
	if !attach && len(m.misspelled) == 0 {
		return view
	}
	styles := themeStyles()
	warn := styles.warning.GetForeground()
	prompt := lipgloss.Width(m.body.Prompt)
	lines := strings.Split(view, "\n")
	for i, line := range lines {
		text := ansi.TruncateLeft(ansi.Strip(line), prompt, "")
		if strings.HasPrefix(strings.TrimSpace(text), ">") {
			continue
		}
		var spans []mark
		words(text, func(w string, start, end int) {
			lower := strings.ToLower(w)
			switch {
			case attach && attachmentWords[lower]:
				spans = append(spans, mark{prompt + start, prompt + end, styles.brass})
			case m.misspelled[lower]:
				spans = append(spans, mark{prompt + start, prompt + end, warn})
			}
		})
		lines[i] = squiggle(line, spans)
	}
	return strings.Join(lines, "\n")
}

// markAddresses underlines recipients in a drawn address field that are not
// addresses. The one being typed at the end of the focused field is left
// alone until the writer moves on.
func (m Model) markAddresses(view string, input string, typing bool) string {
	if m.prefs.HideEmailAddresses || strings.TrimSpace(input) == "" {
		return view
	}
	parts := strings.Split(input, ",")
	if typing {
		parts = parts[:len(parts)-1]
	}
	plain := ansi.Strip(view)
	var spans []mark
	from := 0
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		i := strings.Index(plain[from:], part)
		if i < 0 {
			continue // scrolled out of the field
		}
		i += from
		from = i + len(part)
		if _, err := mail.ParseAddress(part); err == nil {
			continue
		}
		start := ansi.StringWidth(plain[:i])
		spans = append(spans, mark{start, start + ansi.StringWidth(part), themeStyles().warning.GetForeground()})
	}
	return squiggle(view, spans)
}

// spellChecked carries the words the spell checker did not know in the body
// as it was when the check started.
type spellChecked struct {
	body    string
	unknown map[string]bool
}

// checkSpelling asks the system spell checker about the body's words.
func (m Model) checkSpelling() tea.Cmd {
	body := m.body.Value()
	if !m.prefs.SpellCheck || strings.TrimSpace(body) == "" {
		return nil
	}
	var list []string
	seen := map[string]bool{}
	for line := range strings.SplitSeq(body, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), ">") {
			continue
		}
		for field := range strings.FieldsSeq(line) {
			if strings.ContainsAny(field, "@/:0123456789") {
				continue // addresses, links and numbers are not words
			}
			words(field, func(w string, _, _ int) {
				if lower := strings.ToLower(w); len([]rune(w)) > 1 && !seen[lower] {
					seen[lower] = true
					list = append(list, w)
				}
			})
		}
	}
	return func() tea.Msg {
		unknown := map[string]bool{}
		for _, w := range misspellings(list) {
			unknown[strings.ToLower(w)] = true
		}
		return spellChecked{body, unknown}
	}
}

func (m *Model) acceptSpelling(v spellChecked) {
	if m.mode == modeCompose && v.body == m.body.Value() {
		m.misspelled = v.unknown
	}
}

// misspellings runs the spell checker on words, one per line, and returns
// those it does not know. Tests replace it.
var misspellings = func(list []string) []string {
	cmd := spellCommand()
	if cmd == nil || len(list) == 0 {
		return nil
	}
	out, err := runSpell(cmd, strings.Join(list, "\n"))
	if err != nil {
		return nil
	}
	return strings.Fields(out)
}

// spellCommand is aspell or hunspell with a dictionary, or nil when neither
// works here. Both list the words they do not know.
var spellCommand = sync.OnceValue(func() []string {
	for _, cmd := range [][]string{{"aspell", "list"}, {"hunspell", "-l"}} {
		if _, err := exec.LookPath(cmd[0]); err != nil {
			continue
		}
		// A checker without a dictionary fails, or knows no word at all.
		if out, err := runSpell(cmd, "the\nhelo"); err == nil && slices.Equal(strings.Fields(out), []string{"helo"}) {
			return cmd
		}
	}
	return nil
})

func runSpell(cmd []string, input string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, cmd[0], cmd[1:]...)
	c.Stdin = strings.NewReader(input)
	var out bytes.Buffer
	c.Stdout = &out
	err := c.Run()
	return out.String(), err
}
