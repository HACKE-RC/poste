package ui

import (
	"strconv"
	"strings"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
)

type vimSnapshot struct {
	text   string
	cursor int
}
type composerVim struct {
	normal      bool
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
	text := m.body.Value()
	pos, row := 0, 0
	for _, r := range text {
		if row == m.body.Line() {
			break
		}
		pos++
		if r == '\n' {
			row++
		}
	}
	info := m.body.LineInfo()
	return text, pos + info.StartColumn + info.ColumnOffset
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
		before := m.body.LineInfo()
		m.body.CursorDown()
		if m.body.LineInfo() == before && m.body.Line() < row {
			break
		}
	}
	m.body.SetCursor(column)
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
func (m *Model) vimKey(k tea.KeyMsg) (tea.Cmd, bool) {
	key := k.String()
	if key == "tab" || key == "shift+tab" {
		m.vimFinishInsert()
		m.vim.pending = ""
		m.vim.count = 0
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
	start, end := vimLine(r, pos)
	apply := func(begin, finish int, replacement string) {
		begin = max(0, min(begin, len(r)))
		finish = max(begin, min(finish, len(r)))
		m.vimRemember(vimSnapshot{text, pos})
		m.vimSet(string(r[:begin])+replacement+string(r[finish:]), begin)
	}
	if pending := m.vim.pending; pending != "" {
		m.vim.pending = ""
		m.vim.count = 0
		if pending == "g" {
			if key == "g" {
				m.vimSet(text, 0)
			}
			return nil, true
		}
		if pending == "r" {
			if len(k.Runes) == 1 && pos < end {
				apply(pos, min(end, pos+count), strings.Repeat(string(k.Runes[0]), min(count, end-pos)))
			}
			return nil, true
		}
		target := pos
		linewise := key == pending
		if linewise {
			pos = start
			target = end
			for n := 1; n < count && target < len(r); n++ {
				_, target = vimLine(r, target+1)
			}
			if target < len(r) {
				target++
			}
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
		if finish > begin {
			m.vim.register = string(r[begin:finish])
			m.vim.linewise = linewise
			if pending != "y" {
				apply(begin, finish, "")
			}
		}
		if pending == "c" {
			m.vimBeginInsert()
		}
		return nil, true
	}
	switch key {
	case "d", "c", "y", "g", "r":
		m.vim.pending = key
		return nil, true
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
	case "x", "s":
		if pos < end {
			finish := min(end, pos+count)
			m.vim.register = string(r[pos:finish])
			m.vim.linewise = false
			apply(pos, finish, "")
		}
		if key == "s" {
			m.vimBeginInsert()
		}
	case "D", "C":
		if pos < end {
			m.vim.register = string(r[pos:end])
			m.vim.linewise = false
			apply(pos, end, "")
		}
		if key == "C" {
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
	return nil, true
}

func (m Model) vimModeLabel() string {
	if !m.prefs.VimBindings {
		return ""
	}
	mode := "INSERT"
	if m.vim.normal {
		mode = "NORMAL"
	}
	return " · " + mode + " · Esc normal / i insert / Ctrl+C close"
}
