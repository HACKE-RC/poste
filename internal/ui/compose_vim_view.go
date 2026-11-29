package ui

import (
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/rivo/uniseg"
)

// With Vim bindings the composer draws its own body. The Bubbles textarea only
// scrolls to its cursor and restarts the cursor blink inside its own Update,
// which Vim motions bypass, and it cannot paint a visual selection.

type vimRow struct {
	runes []rune
	start int // absolute rune offset of runes[0] in the body text
	line  int // logical line index
}

// vimWrap is the Bubbles v2.2.2 textarea word wrap (MIT License, Charmbracelet).
// Keep it identical: insert-mode arrows move through the textarea's own layout.
// TestVimBodyMatchesTextareaLayout fails if the two diverge.
func vimWrap(runes []rune, width int) [][]rune {
	var (
		lines     = [][]rune{{}}
		word      = []rune{}
		row       int
		rowWidth  int
		wordWidth int
		spaces    int
	)
	appendSpaces := func(dst []rune, n int) []rune {
		for range n {
			dst = append(dst, ' ')
		}
		return dst
	}
	// Word wrap by grapheme so a line never breaks inside a character.
	for g := uniseg.NewGraphemes(string(runes)); g.Next(); {
		r := g.Runes()
		gw := g.Width()
		if len(r) == 1 && unicode.IsSpace(r[0]) {
			spaces++
		} else {
			word = append(word, r...)
			wordWidth += gw
		}
		if spaces > 0 {
			if rowWidth+wordWidth+spaces > width {
				row++
				lines = append(lines, []rune{})
				rowWidth = 0
			}
			lines[row] = append(lines[row], word...)
			lines[row] = appendSpaces(lines[row], spaces)
			rowWidth += wordWidth + spaces
			spaces = 0
			word = word[:0]
			wordWidth = 0
		} else if wordWidth+gw > width {
			if len(lines[row]) > 0 {
				row++
				lines = append(lines, []rune{})
				rowWidth = 0
			}
			lines[row] = append(lines[row], word...)
			rowWidth += wordWidth
			word = word[:0]
			wordWidth = 0
		}
	}
	lineWidth := rowWidth + wordWidth + spaces
	if lineWidth > width {
		lines = append(lines, []rune{})
		lines[row+1] = append(lines[row+1], word...)
		spaces++
		lines[row+1] = appendSpaces(lines[row+1], spaces)
	} else {
		lines[row] = append(lines[row], word...)
		if lineWidth == width {
			row++
			lines = append(lines, []rune{})
		}
		spaces++
		lines[row] = appendSpaces(lines[row], spaces)
	}
	return lines
}

// bodyCursor is the textarea cursor as an absolute rune offset.
func (m Model) bodyCursor() int {
	pos, row := 0, 0
	for _, r := range m.body.Value() {
		if row == m.body.Line() {
			break
		}
		pos++
		if r == '\n' {
			row++
		}
	}
	info := m.body.LineInfo()
	return pos + info.StartColumn + info.ColumnOffset
}

// vimLayout wraps display text exactly like the textarea. Each wrapped row
// covers the same runes as the source, plus one trailing cell per logical line
// where an end-of-line cursor sits.
func vimLayout(display []rune, width, cursor int) ([]vimRow, int) {
	var rows []vimRow
	cursorRow, start := 0, 0
	for line, text := range strings.Split(string(display), "\n") {
		runes := []rune(text)
		offset := start
		for _, wrapped := range vimWrap(runes, max(1, width)) {
			if cursor >= offset && cursor < offset+len(wrapped) {
				cursorRow = len(rows)
			}
			rows = append(rows, vimRow{wrapped, offset, line})
			offset += len(wrapped)
		}
		start += len(runes) + 1
	}
	return rows, cursorRow
}

// vimTop keeps the cursor row visible with the textarea's minimal scrolling.
func vimTop(top, cursorRow, height int) int {
	if cursorRow < top {
		return cursorRow
	}
	if cursorRow >= top+height {
		return cursorRow - height + 1
	}
	return top
}

func (m *Model) vimScroll() {
	if !m.prefs.VimBindings {
		return
	}
	_, cursorRow := vimLayout([]rune(m.body.Value()), m.body.Width(), m.bodyCursor())
	m.vim.top = vimTop(m.vim.top, cursorRow, max(1, m.body.Height()))
}

// maskedRunes hides addresses rune for rune, so display offsets stay equal to
// draft offsets for the cursor and the selection.
func (m Model) maskedRunes(text string) []rune {
	runes := []rune(text)
	if !m.prefs.HideEmailAddresses {
		return runes
	}
	byteToRune := make(map[int]int, len(runes)+1)
	i := 0
	for b := range text {
		byteToRune[b] = i
		i++
	}
	byteToRune[len(text)] = len(runes)
	for _, span := range displayedEmail.FindAllStringIndex(text, -1) {
		for r := byteToRune[span[0]]; r < byteToRune[span[1]]; r++ {
			runes[r] = '*'
		}
	}
	return runes
}

func vimSelectionStyle() lipgloss.Style {
	s := themeStyles()
	return lipgloss.NewStyle().Foreground(s.paper).Background(s.selectedBG).Inline(true)
}

// vimRender paints runes[from:to) with cursor and selection cells. A cursor
// of -1 leaves the cursor to the terminal.
func vimRender(b *strings.Builder, runes []rune, start int, base, cursorStyle lipgloss.Style, cursor, selBegin, selEnd int) {
	selection := vimSelectionStyle()
	run, runStyle := []rune{}, lipgloss.Style{}
	flush := func() {
		if len(run) > 0 {
			b.WriteString(runStyle.Render(string(run)))
			run = run[:0]
		}
	}
	current := -1
	for i, r := range runes {
		at := start + i
		kind := 0
		style := base
		switch {
		case at == cursor:
			kind, style = 2, cursorStyle
		case at >= selBegin && at < selEnd:
			kind, style = 1, selection
		}
		if kind != current {
			flush()
			current, runStyle = kind, style
		}
		run = append(run, r)
	}
	flush()
}

func (m Model) vimBodyView() string {
	view, _ := m.vimBodyViewAndCursor()
	return view
}

func (m Model) vimBodyViewAndCursor() (string, *tea.Cursor) {
	value := m.body.Value()
	if value == "" {
		return m.body.View(), m.body.Cursor()
	}
	focused := m.body.Focused()
	style := m.body.Styles().Blurred
	if focused {
		style = m.body.Styles().Focused
	}
	width, height := m.body.Width(), max(1, m.body.Height())
	rawCursor := m.bodyCursor()
	display := m.maskedRunes(value)
	rows, cursorRow := vimLayout(display, width, rawCursor)
	top := vimTop(m.vim.top, cursorRow, height)
	top = max(0, min(top, len(rows)-1))
	cursor := rawCursor
	if !focused {
		cursor = -1
	}
	selBegin, selEnd := -1, -1
	if m.vim.visual != "" && m.composeField == 2 {
		selBegin, selEnd, _ = m.vimSelection([]rune(value), cursor)
	}
	prompt := style.Prompt.Inherit(style.Base).Inline(true).Render(m.body.Prompt)
	text := style.Text.Inherit(style.Base).Inline(true)
	cursorLine := style.CursorLine.Inherit(style.Base).Inline(true)
	cursorStyle := lipgloss.NewStyle().Inline(true).Reverse(true)
	cursorLogical := -1
	if cursorRow < len(rows) {
		cursorLogical = rows[cursorRow].line
	}
	var b strings.Builder
	for i := top; i < min(len(rows), top+height); i++ {
		row := rows[i]
		base := text
		if row.line == cursorLogical {
			base = cursorLine
		}
		runes := row.runes
		// A space that overflows the width is never drawn, unless it holds the cursor.
		rw := uniseg.StringWidth(string(runes))
		if rw > width && len(runes) > 0 && runes[len(runes)-1] == ' ' && cursor != row.start+len(runes)-1 {
			runes = runes[:len(runes)-1]
			rw--
		}
		b.WriteString(base.Render(prompt))
		vimRender(&b, runes, row.start, base, cursorStyle, -1, selBegin, selEnd)
		b.WriteString(base.Render(spaces(max(0, width-rw))))
		b.WriteByte('\n')
	}
	eob := style.EndOfBuffer.Inherit(style.Base).Inline(true)
	eobLine := eob.Render(string(m.body.EndOfBufferCharacter) + spaces(max(0, width-1)))
	for i := len(rows) - top; i < height; i++ {
		b.WriteString(prompt)
		b.WriteString(eobLine)
		b.WriteByte('\n')
	}
	viewWidth := cellWidth(prompt) + width
	view := lipgloss.NewStyle().Width(viewWidth).Height(height).MaxHeight(height).MaxWidth(viewWidth).Render(strings.TrimSuffix(b.String(), "\n"))
	var termCursor *tea.Cursor
	if focused && cursorRow >= top && cursorRow < min(len(rows), top+height) {
		start := min(rows[cursorRow].start, rawCursor)
		termCursor = tea.NewCursor(uniseg.StringWidth(m.body.Prompt)+uniseg.StringWidth(string(display[start:rawCursor])), cursorRow-top)
	}
	return style.Base.Render(view), termCursor
}

// vimBodyCursor is where the terminal cursor sits in vimBodyView, or nil when
// the body is not focused or its cursor row is scrolled away.
func (m Model) vimBodyCursor() *tea.Cursor {
	if !m.body.Focused() {
		return nil
	}
	width, height := m.body.Width(), max(1, m.body.Height())
	cursor := m.bodyCursor()
	display := m.maskedRunes(m.body.Value())
	rows, cursorRow := vimLayout(display, width, cursor)
	top := max(0, min(vimTop(m.vim.top, cursorRow, height), len(rows)-1))
	if cursorRow < top || cursorRow >= min(len(rows), top+height) {
		return nil
	}
	start := min(rows[cursorRow].start, cursor)
	return tea.NewCursor(uniseg.StringWidth(m.body.Prompt)+uniseg.StringWidth(string(display[start:cursor])), cursorRow-top)
}

// vimInputView draws a header field while it holds a visual selection.
func (m Model) vimInputView(index int, address bool) (string, *tea.Cursor) {
	input := m.compose[index]
	value := input.Value()
	display := m.maskedRunes(value)
	if address && m.prefs.HideEmailAddresses {
		for i := range display {
			display[i] = '*'
		}
	}
	cursor := input.Position()
	selBegin, selEnd, _ := m.vimSelection([]rune(value), cursor)
	// Show the window of the field that contains the cursor.
	start := 0
	width, styles := input.Width(), input.Styles().Focused
	if width > 0 && len(display) > width {
		start = max(0, min(cursor-width+1, len(display)-width))
	}
	end := len(display)
	if width > 0 {
		end = min(end, start+width)
	}
	var b strings.Builder
	b.WriteString(styles.Prompt.Render(input.Prompt))
	visible := display[start:end]
	if cursor == len(display) {
		visible = append(append([]rune(nil), visible...), ' ')
	}
	vimRender(&b, visible, start, styles.Text.Inline(true), lipgloss.NewStyle().Inline(true).Reverse(true), -1, selBegin, selEnd)
	if width > 0 {
		b.WriteString(styles.Text.Render(strings.Repeat(" ", max(0, width-uniseg.StringWidth(string(visible))))))
	}
	x := uniseg.StringWidth(input.Prompt) + uniseg.StringWidth(string(display[start:max(start, min(cursor, len(display)))]))
	return b.String(), tea.NewCursor(x, 0)
}

func (m Model) composeInputView(index int, address bool) (string, *tea.Cursor) {
	if m.prefs.VimBindings && m.vim.visual != "" && m.composeField != 2 && m.composeInputIndex() == index {
		return m.vimInputView(index, address)
	}
	return m.inputView(m.compose[index], address)
}
