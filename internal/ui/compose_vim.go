package ui

import (
	"strconv"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
)

type vimSnapshot struct {
	text   string
	cursor int
}
type composerVim struct {
	normal      bool
	visual      string // "", "v" charwise or "V" linewise
	anchor      int    // visual selection start, as a rune offset
	top         int    // first body row drawn by vimBodyView
	pending     string
	count       int
	register    string
	linewise    bool
	undo, redo  [5][]vimSnapshot
	insertStart *vimSnapshot
	insertField int
}

func (m Model) vimText() (string, int) {
	if m.composeField != 2 {
		input := m.compose[m.composeInputIndex()]
		return input.Value(), input.Position()
	}
	return m.body.Value(), m.bodyCursor()
}

func (m *Model) vimSet(text string, pos int) {
	runes := []rune(text)
	pos = max(0, min(pos, len(runes)))
	if m.composeField != 2 {
		input := &m.compose[m.composeInputIndex()]
		if input.Value() != text {
			input.SetValue(text)
		}
		input.SetCursor(pos)
		return
	}
	row, column := 0, 0
	for _, r := range runes[:pos] {
		if r == '\n' {
			row++
			column = 0
		} else {
			column++
		}
	}
	if m.body.Value() != text {
		m.body.SetValue(text)
	}
	for m.body.Line() > row {
		m.body.CursorUp()
	}
	for m.body.Line() < row {
		line, info := m.body.Line(), m.body.LineInfo()
		m.body.CursorDown()
		// Stop only when the cursor did not move at all; adjacent one-row lines
		// have identical LineInfo, so compare the line number too.
		if m.body.Line() == line && m.body.LineInfo() == info {
			break
		}
	}
	m.body.SetCursorColumn(column)
}

func (m *Model) vimRemember(snapshot vimSnapshot) {
	field := m.composeField
	history := &m.vim.undo[field]
	*history = append(*history, snapshot)
	if len(*history) > 100 {
		*history = (*history)[1:]
	}
	m.vim.redo[field] = nil
}
func (m *Model) vimFinishInsert() {
	if start := m.vim.insertStart; start != nil && m.vim.insertField == m.composeField {
		text, _ := m.vimText()
		if text != start.text {
			m.vimRemember(*start)
		}
	}
	m.vim.insertStart = nil
}
func (m *Model) vimBeginInsert() {
	text, pos := m.vimText()
	snapshot := vimSnapshot{text, pos}
	m.vim.insertStart = &snapshot
	m.vim.insertField = m.composeField
	m.vim.normal = false
}
func vimLine(r []rune, pos int) (int, int) {
	start, end := min(pos, len(r)), min(pos, len(r))
	for start > 0 && r[start-1] != '\n' {
		start--
	}
	for end < len(r) && r[end] != '\n' {
		end++
	}
	return start, end
}
func vimWord(r rune) int {
	if unicode.IsSpace(r) {
		return 0
	}
	if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
		return 1
	}
	return 2
}
func vimMotion(r []rune, pos int, key string) int {
	start, end := vimLine(r, pos)
	switch key {
	case "h", "left":
		return max(start, pos-1)
	case "l", "right":
		return min(max(start, end-1), pos+1)
	case "0", "home":
		return start
	case "^":
		for start < end && unicode.IsSpace(r[start]) {
			start++
		}
		return start
	case "$", "end":
		return max(start, end-1)
	case "j", "down":
		if end == len(r) {
			return pos
		}
		nextStart, nextEnd := vimLine(r, end+1)
		return min(nextStart+pos-start, max(nextStart, nextEnd-1))
	case "k", "up":
		if start == 0 {
			return pos
		}
		prevStart, prevEnd := vimLine(r, start-1)
		return min(prevStart+pos-start, max(prevStart, prevEnd-1))
	case "w":
		if pos >= len(r) {
			return pos
		}
		class := vimWord(r[pos])
		for pos < len(r) && vimWord(r[pos]) == class {
			pos++
		}
		for pos < len(r) && vimWord(r[pos]) == 0 {
			pos++
		}
		return pos
	case "b":
		pos = max(0, pos-1)
		for pos > 0 && vimWord(r[pos]) == 0 {
			pos--
		}
		if len(r) > 0 {
			class := vimWord(r[pos])
			for pos > 0 && vimWord(r[pos-1]) == class {
				pos--
			}
		}
		return pos
	case "e":
		if pos < len(r)-1 {
			pos++
		}
		for pos < len(r)-1 && vimWord(r[pos]) == 0 {
			pos++
		}
		if pos < len(r) {
			class := vimWord(r[pos])
			for pos < len(r)-1 && vimWord(r[pos+1]) == class {
				pos++
			}
		}
		return pos
	case "G":
		start, end = vimLine(r, len(r))
		return min(start, max(0, end-1))
	}
	return pos
}

// Vim editing applies to every composer field. Application shortcuts remain
// available; Escape changes mode, while Ctrl+C opens the draft-close prompt.
func (m *Model) vimKey(k tea.KeyPressMsg) (tea.Cmd, bool) {
	// Bubble Tea can deliver keys typed or repeated faster than one read as a
	// single multi-rune event. Vim commands are per key, so replay them one at
	// a time; runes after an insert command are typed as text.
	if runes := []rune(k.Text); len(runes) > 1 && m.vim.normal {
		var cmds []tea.Cmd
		for i, r := range runes {
			if !m.vim.normal {
				rest := textKey(string(runes[i:]))
				m.vimCommand(rest) // records the insert snapshot
				cmds = append(cmds, m.updateComposeField(rest))
				break
			}
			cmd, _ := m.vimKey(textKey(string(r)))
			cmds = append(cmds, cmd)
		}
		return tea.Batch(cmds...), true
	}
	return m.vimCommand(k)
}

func (m *Model) vimCommand(k tea.KeyPressMsg) (tea.Cmd, bool) {
	key := k.String()
	if key == "tab" || key == "shift+tab" {
		m.vimFinishInsert()
		m.vim.pending = ""
		m.vim.count = 0
		m.vim.visual = ""
		return nil, false
	}
	if key == "shift+enter" || key == "ctrl+enter" {
		// Send, from either mode.
		m.vimFinishInsert()
		return nil, false
	}
	if !m.vim.normal {
		if key == "esc" {
			m.vimFinishInsert()
			m.vim.normal = true
			m.vim.pending = ""
			m.vim.count = 0
			text, pos := m.vimText()
			start, _ := vimLine([]rune(text), pos)
			m.vimSet(text, max(start, pos-1))
			return nil, true
		}
		if m.vim.insertStart == nil {
			m.vimBeginInsert()
		}
		return nil, false
	}
	if strings.HasPrefix(key, "ctrl+") && key != "ctrl+r" {
		m.vim.pending = ""
		m.vim.count = 0
		switch key {
		case "ctrl+c", "ctrl+s", "ctrl+x", "ctrl+enter", "ctrl+a", "ctrl+o", "ctrl+d", "ctrl+n":
			return nil, false
		default:
			return nil, true
		}
	}
	if key == "esc" {
		m.vim.pending = ""
		m.vim.count = 0
		m.vim.visual = ""
		return nil, true
	}
	text, pos := m.vimText()
	r := []rune(text)
	pos = min(pos, len(r))
	if len(key) == 1 && key[0] >= '0' && key[0] <= '9' && (key != "0" || m.vim.count > 0) {
		digit, _ := strconv.Atoi(key)
		m.vim.count = min(999, m.vim.count*10+digit)
		return nil, true
	}
	count := max(1, m.vim.count)
	apply := func(begin, finish int, replacement string) {
		begin = max(0, min(begin, len(r)))
		finish = max(begin, min(finish, len(r)))
		m.vimRemember(vimSnapshot{text, pos})
		m.vimSet(string(r[:begin])+replacement+string(r[finish:]), begin)
	}
	if m.vim.visual != "" {
		m.vimVisualKey(k, text, r, pos, count, apply)
		return nil, true
	}
	if key == "u" || key == "ctrl+r" {
		from, to := &m.vim.undo[m.composeField], &m.vim.redo[m.composeField]
		if key == "ctrl+r" {
			from, to = to, from
		}
		for range count {
			if len(*from) == 0 {
				break
			}
			*to = append(*to, vimSnapshot{text, pos})
			snapshot := (*from)[len(*from)-1]
			*from = (*from)[:len(*from)-1]
			text, pos = snapshot.text, snapshot.cursor
			m.vimSet(text, pos)
		}
		m.vim.pending = ""
		m.vim.count = 0
		return nil, true
	}
	if m.vim.pending == "" {
		m.vimNormalKey(key, text, r, pos, count, apply)
		return nil, true
	}
	// Linewise operators move pos before apply records the undo snapshot.
	pending := m.vim.pending
	m.vim.pending = ""
	m.vim.count = 0
	_, end := vimLine(r, pos)
	switch pending {
	case "g":
		if key == "g" {
			m.vimSet(text, 0)
		}
		return nil, true
	case "r":
		if runes := []rune(k.Text); len(runes) == 1 && pos < end {
			apply(pos, min(end, pos+count), strings.Repeat(string(runes[0]), min(count, end-pos)))
		}
		return nil, true
	}
	target := pos
	linewise := key == pending
	if linewise {
		pos, target = vimLineRange(r, pos, count)
	} else if key == "$" {
		target = end
	} else {
		for range count {
			target = vimMotion(r, target, key)
		}
		if key == "e" && target < len(r) {
			target++
		}
	}
	begin, finish := min(pos, target), max(pos, target)
	if finish > begin || (linewise && finish < len(r)) {
		m.vimYank(r[begin:finish], linewise)
		if pending != "y" {
			if linewise {
				if pending == "d" {
					begin, finish = vimLineDeleteRange(r, begin, finish)
				} else if finish < len(r) {
					finish++
				}
			}
			apply(begin, finish, "")
			if linewise && pending == "d" {
				m.vimSnapToLineStart(begin)
			}
		}
	}
	if pending == "c" {
		m.vimBeginInsert()
	}
	return nil, true
}

func (m *Model) vimNormalKey(key, text string, r []rune, pos, count int, apply func(int, int, string)) {
	start, end := vimLine(r, pos)
	switch key {
	case "d", "c", "y", "g", "r":
		m.vim.pending = key
		return
	case "v", "V":
		m.vim.visual = key
		m.vim.anchor = pos
	case "i", "a", "I", "A":
		if key == "a" {
			pos = min(end, pos+1)
		}
		if key == "I" {
			pos = start
		}
		if key == "A" {
			pos = end
		}
		m.vimSet(text, pos)
		m.vimBeginInsert()
	case "o", "O":
		if m.composeField != 2 {
			break
		}
		at := end
		insert := "\n"
		if key == "O" {
			at = start
		}
		apply(at, at, insert)
		if key == "o" {
			m.vimSet(m.body.Value(), at+1)
		}
		m.vimBeginInsert()
	case "x", "s", "D", "C":
		if pos < end {
			finish := end
			if key == "x" || key == "s" {
				finish = min(end, pos+count)
			}
			m.vimYank(r[pos:finish], false)
			apply(pos, finish, "")
		}
		if key == "s" || key == "C" {
			m.vimBeginInsert()
		}
	case "p", "P":
		if m.vim.register != "" {
			at := pos
			insert := strings.Repeat(m.vim.register, count)
			if m.vim.linewise {
				if key == "p" {
					at = end
					if at < len(r) {
						at++
					} else {
						insert = "\n" + strings.TrimSuffix(insert, "\n")
					}
				} else {
					at = start
				}
			} else if key == "p" {
				at = min(end, pos+1)
			}
			apply(at, at, insert)
		}
	default:
		for range count {
			pos = vimMotion(r, pos, key)
		}
		m.vimSet(text, pos)
	}
	m.vim.count = 0
}

func (m *Model) vimYank(r []rune, linewise bool) {
	s := string(r)
	if linewise && !strings.HasSuffix(s, "\n") {
		s += "\n"
	}
	m.vim.register = s
	m.vim.linewise = linewise
}

// vimLineRange returns the rune range [begin, finish) covering count lines
// starting at pos, excluding any trailing newline.
func vimLineRange(r []rune, pos, count int) (int, int) {
	begin, finish := vimLine(r, pos)
	for n := 1; n < count && finish < len(r); n++ {
		_, finish = vimLine(r, finish+1)
	}
	return begin, finish
}

// vimLineDeleteRange expands a linewise [begin, finish) content range
// (excluding any trailing newline) to also remove its line separator: the
// following newline when present, otherwise the preceding newline.
func vimLineDeleteRange(r []rune, begin, finish int) (int, int) {
	if finish < len(r) {
		return begin, finish + 1
	}
	if begin > 0 {
		return begin - 1, finish
	}
	return begin, finish
}

func (m *Model) vimSnapToLineStart(at int) {
	afterText, _ := m.vimText()
	after := []rune(afterText)
	lineStart, _ := vimLine(after, min(at, len(after)))
	m.vimSet(afterText, lineStart)
}

// vimSelection returns the selected rune range. Charwise includes the cursor
// cell; linewise covers whole lines, excluding the final newline.
func (m Model) vimSelection(r []rune, pos int) (int, int, bool) {
	anchor := min(m.vim.anchor, len(r))
	pos = max(0, min(pos, len(r)))
	from, to := min(anchor, pos), max(anchor, pos)
	if m.vim.visual == "V" {
		begin, _ := vimLine(r, from)
		_, finish := vimLine(r, to)
		return begin, finish, true
	}
	return from, min(len(r), to+1), false
}

func vimMapRunes(r []rune, fn func(rune) rune) string {
	out := make([]rune, len(r))
	for i, c := range r {
		out[i] = fn(c)
	}
	return string(out)
}

func (m *Model) vimVisualKey(k tea.KeyPressMsg, text string, r []rune, pos, count int, apply func(int, int, string)) {
	key := k.String()
	pending := m.vim.pending
	m.vim.pending = ""
	begin, finish, linewise := m.vimSelection(r, pos)
	done := func() {
		m.vim.visual = ""
		m.vim.count = 0
	}
	if pending == "g" {
		m.vim.count = 0
		if key == "g" {
			m.vimSet(text, 0)
		}
		return
	}
	if pending == "r" {
		if runes := []rune(k.Text); len(runes) == 1 && finish > begin {
			with := runes[0]
			apply(begin, finish, vimMapRunes(r[begin:finish], func(c rune) rune {
				if c == '\n' {
					return c
				}
				return with
			}))
		}
		done()
		return
	}
	// Uppercase operators always act on whole lines, as in Vim.
	if strings.Contains("DXYCS", key) && len(key) == 1 && !linewise {
		begin, _ = vimLine(r, begin)
		_, finish = vimLine(r, max(begin, finish-1))
		linewise = true
	}
	switch key {
	case "v", "V":
		if m.vim.visual == key {
			done()
		} else {
			m.vim.visual = key
		}
	case "o":
		m.vim.anchor, pos = pos, m.vim.anchor
		m.vimSet(text, pos)
	case "g", "r":
		m.vim.pending = key
	case "y", "Y":
		m.vimYank(r[begin:finish], linewise)
		m.vimSet(text, begin)
		done()
	case "d", "x", "D", "X":
		m.vimYank(r[begin:finish], linewise)
		if linewise {
			// Remove the lines themselves, not only their text.
			begin, finish = vimLineDeleteRange(r, begin, finish)
		}
		apply(begin, finish, "")
		if linewise {
			// Like Vim, land on the first column of the line now at the cut.
			m.vimSnapToLineStart(begin)
		}
		done()
	case "c", "s", "C", "S":
		m.vimYank(r[begin:finish], linewise)
		apply(begin, finish, "") // linewise change keeps an empty line to type on
		done()
		m.vimBeginInsert()
	case "~", "u", "U":
		fn := unicode.ToUpper
		if key == "u" {
			fn = unicode.ToLower
		} else if key == "~" {
			fn = func(c rune) rune {
				if unicode.IsUpper(c) {
					return unicode.ToLower(c)
				}
				return unicode.ToUpper(c)
			}
		}
		apply(begin, finish, vimMapRunes(r[begin:finish], fn))
		done()
	case "p", "P":
		replacement, wasLinewise := m.vim.register, m.vim.linewise
		if linewise || wasLinewise {
			replacement = strings.TrimSuffix(replacement, "\n")
		}
		m.vimYank(r[begin:finish], linewise) // Vim puts the replaced text in the unnamed register
		apply(begin, finish, strings.Repeat(replacement, count))
		done()
	default:
		// Motions extend the selection; insert-mode and other keys are ignored.
		for range count {
			pos = vimMotion(r, pos, key)
		}
		m.vimSet(text, pos)
		m.vim.count = 0
	}
}
