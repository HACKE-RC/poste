package ui

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/hacke-rc/poste/internal/terminaltext"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

type readerMatch struct {
	line, start, end int
}

type readerFind struct {
	input         textinput.Model
	editing       bool
	query, source string
	mailboxQuery  string // applied search used by n/N, separate from explicit find
	matches       []readerMatch
	current       int
}

func (m *Model) clearReaderFind() {
	m.readerFind.editing = false
	m.readerFind.input.Blur()
	m.readerFind.input.SetValue("")
	m.readerFind.query = ""
	m.readerFind.mailboxQuery = ""
	m.readerFind.matches = nil
	m.readerFind.current = -1
}

func (m *Model) startReaderFind() tea.Cmd {
	if m.visibleLetter() == nil || m.reading || m.thread.reading {
		return nil
	}
	var render tea.Cmd
	if m.html.original {
		render = m.toggleHTML()
	}
	m.focus = paneReader
	m.readerFind.editing = true
	m.readerFind.input.SetValue(m.readerFind.query)
	m.readerFind.input.CursorEnd()
	m.readerFind.input.Focus()
	m.updateReaderFind(m.readerFind.input.Value(), false)
	return tea.Batch(render, textinput.Blink)
}

func (m *Model) readerFindKey(k tea.KeyPressMsg) tea.Cmd {
	switch k.String() {
	case "ctrl+c":
		return m.quit()
	case "esc":
		m.clearReaderFind()
		m.renderReaderFind()
		m.setStatus("Find cleared", false)
		return nil
	case "enter":
		m.readerFind.editing = false
		m.readerFind.input.Blur()
		m.updateReaderFind(m.readerFind.input.Value(), true)
		return nil
	}
	var cmd tea.Cmd
	m.readerFind.input, cmd = m.readerFind.input.Update(k)
	m.updateReaderFind(m.readerFind.input.Value(), false)
	return cmd
}

func (m *Model) updateReaderFind(query string, settle bool) {
	m.readerFind.query = strings.TrimSpace(query)
	m.readerFind.mailboxQuery = ""
	m.readerFind.current = -1
	m.rebuildReaderFind()
	if len(m.readerFind.matches) > 0 {
		m.readerFind.current = 0
		m.renderReaderFind()
		m.scrollToReaderMatch()
	}
	if !settle {
		return
	}
	if m.readerFind.query == "" {
		m.setStatus("Find closed", false)
	} else {
		m.setStatus(m.readerFindNotice(), false)
	}
}

func (m *Model) rebuildReaderFind() {
	m.readerFind.matches = nil
	if m.readerFind.mailboxQuery != m.query {
		m.readerFind.mailboxQuery = ""
	}
	var re *regexp.Regexp
	if query := m.readerFind.query; query != "" {
		re = regexp.MustCompile("(?i)" + regexp.QuoteMeta(query))
	} else if m.readerFind.mailboxQuery != "" {
		if highlights := searchHighlightsFor(m.query); highlights != nil {
			re = highlights.body
		}
	}
	if re == nil || m.readerFind.source == "" {
		m.renderReaderFind()
		return
	}
	for y, row := range strings.Split(m.readerFind.source, "\n") {
		plain := terminaltext.Plain(row)
		for _, loc := range re.FindAllStringIndex(plain, -1) {
			start, end := readerFindCells(row, loc[0], loc[1])
			if end > start {
				match := readerMatch{line: y, start: start, end: end}
				if len(m.readerFind.matches) == 0 || m.readerFind.matches[len(m.readerFind.matches)-1] != match {
					m.readerFind.matches = append(m.readerFind.matches, match)
				}
			}
		}
	}
	if len(m.readerFind.matches) == 0 {
		m.readerFind.current = -1
	} else if m.readerFind.current >= len(m.readerFind.matches) || (m.readerFind.current < 0 && m.readerFind.mailboxQuery == "") {
		m.readerFind.current = 0
	}
	m.renderReaderFind()
}

// Convert byte offsets in the original text to the physical cells occupied by
// the rendered row. Hits snap to shaped groups so combining scripts are never
// split by a highlight boundary.
func readerFindCells(row string, from, to int) (int, int) {
	plainOffset, cell := 0, 0
	previousCell := 0
	start, end := -1, -1
	for len(row) > 0 {
		seq, width, n, plain := terminaltext.Decode(row)
		if n == 0 {
			break
		}
		if seq == "\t" {
			plain = seq // Plain retains tabs even though they have no measured width.
		}
		if width > 0 || plain != "" {
			nextPlain, nextCell := plainOffset+len(plain), cell+width
			if width > 0 {
				previousCell = cell
			}
			if start < 0 && from < nextPlain {
				// A combining mark belongs to the preceding visible group.
				start = previousCell
			}
			if to > plainOffset && to <= nextPlain {
				end = nextCell
				break
			}
			plainOffset, cell = nextPlain, nextCell
		}
		row = row[n:]
	}
	if start < 0 {
		start = cell
	}
	if end < start {
		end = cell
	}
	return start, end
}

// Use the applied search's parsed terms, not its operators or quote syntax.
func (m *Model) navigateReaderMatch(delta int) tea.Cmd {
	if m.visibleLetter() == nil || m.reading || m.thread.reading {
		return nil
	}
	m.focus = paneReader
	var render tea.Cmd
	if m.html.original {
		render = m.toggleHTML()
	}
	if m.readerFind.query == "" && m.query != "" && m.readerFind.mailboxQuery != m.query {
		m.readerFind.mailboxQuery = m.query
		m.readerFind.current = -1
		m.rebuildReaderFind()
	}
	m.moveReaderFind(delta)
	return render
}

func (m *Model) moveReaderFind(delta int) {
	if len(m.readerFind.matches) == 0 {
		if m.readerFind.mailboxQuery != "" {
			m.setStatus("No visible text matches in this email; check the search-match note", false)
		} else {
			m.setStatus("No matches in this email", false)
		}
		return
	}
	if m.readerFind.current < 0 && delta < 0 {
		m.readerFind.current = 0
	}
	m.readerFind.current = (m.readerFind.current + delta + len(m.readerFind.matches)) % len(m.readerFind.matches)
	m.renderReaderFind()
	m.scrollToReaderMatch()
	m.setStatus(m.readerFindNotice(), false)
}

func (m *Model) scrollToReaderMatch() {
	if m.readerFind.current < 0 || m.readerFind.current >= len(m.readerFind.matches) {
		return
	}
	line := m.readerFind.matches[m.readerFind.current].line
	m.viewport.SetYOffset(max(0, line-2))
}

func (m Model) readerFindNotice() string {
	if m.readerFind.query == "" && m.readerFind.mailboxQuery == "" {
		return "Type to find in this email"
	}
	if len(m.readerFind.matches) == 0 {
		return "No matches in this email"
	}
	if m.readerFind.mailboxQuery != "" {
		return fmt.Sprintf("Search match %d of %d · n next · N previous", m.readerFind.current+1, len(m.readerFind.matches))
	}
	return fmt.Sprintf("Match %d of %d · n next · N previous · Esc clear", m.readerFind.current+1, len(m.readerFind.matches))
}

func (m *Model) setReaderContent(content string) {
	if content == "" {
		m.readerLines = nil
		m.readerLineWidths = nil
	} else {
		lines := strings.Split(content, "\n")
		if strings.Contains(content, "\x1b]8;") {
			propagateHyperlinks(lines)
		}
		widths := make([]int, len(lines))
		for i, line := range lines {
			widths[i] = cellWidth(line)
		}
		m.readerLines = lines
		m.readerLineWidths = widths
	}
	m.viewport.SetContent(content)
}

// propagateHyperlinks closes an open OSC 8 hyperlink at the end of a line and
// reopens it at the start of the next line so scrolling or slicing rows keeps
// every row of a wrapped link clickable.
func propagateHyperlinks(lines []string) {
	active := ""
	for i, line := range lines {
		if active != "" {
			line = active + line
		}
		cur := active
		for pos := 0; pos < len(line); {
			idx := strings.Index(line[pos:], "\x1b]8;")
			if idx < 0 {
				break
			}
			start := pos + idx
			rest := line[start+4:]
			end := strings.IndexAny(rest, "\a\x1b")
			if end < 0 {
				break
			}
			termEnd := start + 4 + end
			var seqEnd int
			if line[termEnd] == '\a' {
				seqEnd = termEnd + 1
			} else if termEnd+1 < len(line) && line[termEnd+1] == '\\' {
				seqEnd = termEnd + 2
			} else {
				pos = termEnd + 1
				continue
			}
			data := line[start+4 : termEnd]
			if _, uri, ok := strings.Cut(data, ";"); ok {
				if uri == "" {
					cur = ""
				} else {
					cur = line[start:seqEnd]
				}
			}
			pos = seqEnd
		}
		if cur != "" {
			line += "\x1b]8;;\x1b\\"
		}
		lines[i] = line
		active = cur
	}
}

func (m *Model) renderReaderFind() {
	source := m.readerFind.source
	if source == "" || len(m.readerFind.matches) == 0 {
		m.setReaderContent(source)
		return
	}
	rows := strings.Split(source, "\n")
	byLine := make(map[int][]int)
	for i, match := range m.readerFind.matches {
		byLine[match.line] = append(byLine[match.line], i)
	}
	p := themeStyles()
	regular := lipgloss.NewStyle().Background(p.selectedBG).Foreground(p.paper)
	active := lipgloss.NewStyle().Background(p.sage).Foreground(p.ink).Bold(true)
	for line, indexes := range byLine {
		highlighted := cellHighlighter{row: rows[line]}
		for _, index := range indexes {
			match := m.readerFind.matches[index]
			style := regular
			if index == m.readerFind.current {
				style = active
			}
			highlighted.write(match.start, match.end, style)
		}
		rows[line] = highlighted.finish()
	}
	m.setReaderContent(strings.Join(rows, "\n"))
}

// cellHighlighter assembles styled rows directly from cell ranges. Callers own
// match selection and overlap handling; no intermediate span slice is needed.
type cellHighlighter struct {
	row    string
	cursor int
	out    strings.Builder
}

func (h *cellHighlighter) write(start, end int, style lipgloss.Style) {
	h.out.WriteString(cutCells(h.row, h.cursor, start))
	h.out.WriteString(style.Render(readerFindText(cutCells(h.row, start, end))))
	h.cursor = end
}

func (h *cellHighlighter) finish() string {
	h.out.WriteString(cutCells(h.row, h.cursor, terminaltext.Width(h.row)))
	return h.out.String()
}

// Drop color escapes inside a hit while retaining OSC 8 hyperlinks and the
// shaping metadata used for Indic scripts. A matched link remains clickable.
func readerFindText(text string) string {
	var out strings.Builder
	for len(text) > 0 {
		seq, width, n, plain := terminaltext.Decode(text)
		if n == 0 {
			break
		}
		if width > 0 || plain != "" || strings.HasPrefix(seq, "\x1b]8;") {
			out.WriteString(seq)
		}
		text = text[n:]
	}
	return out.String()
}

func (m Model) readerFindView(width int) (string, *tea.Cursor) {
	if !m.readerFind.editing && m.readerFind.query == "" {
		return "", nil
	}
	p := themeStyles()
	count := "type to find"
	if m.readerFind.query != "" {
		count = "no matches"
		if len(m.readerFind.matches) > 0 {
			count = fmt.Sprintf("%d/%d", m.readerFind.current+1, len(m.readerFind.matches))
		}
	}
	badge := p.quiet.Render(count)
	input := m.readerFind.input
	input.SetWidth(max(1, width-lipgloss.Width(badge)-2))
	left, cursor := m.inputView(input, false)
	return left + strings.Repeat(" ", max(1, width-lipgloss.Width(left)-lipgloss.Width(badge))) + badge, cursor
}
