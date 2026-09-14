package ui

import (
	"context"
	"fmt"
	"net/url"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/atotto/clipboard"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type screenPoint struct{ x, y int }
type readerSelection struct {
	active, dragged bool
	start, end      screenPoint
	left, right     int
	rows            []string
	link            string
}

type readingActionResult struct {
	action string
	err    error
}

var plainURL = regexp.MustCompile(`https?://[^\s<>"\x00-\x20\x7f]+`)

func linkifyPlain(text string) string {
	return plainURL.ReplaceAllStringFunc(text, func(match string) string {
		href := strings.TrimRight(match, ".,;:!?")
		for _, pair := range []string{"()", "[]", "{}"} {
			for strings.HasSuffix(href, pair[1:]) && strings.Count(href, pair[1:]) > strings.Count(href, pair[:1]) {
				href = strings.TrimSuffix(href, pair[1:])
			}
		}
		return terminalLink(href, href) + match[len(href):]
	})
}

// x/ansi v0.10.1 CutWc mistakenly truncates the right side twice. Compose the
// explicit left/right operations so selection uses physical terminal columns.
func cutCells(text string, left, right int) string {
	if right <= left {
		return ""
	}
	return ansi.TruncateLeftWc(ansi.TruncateWc(text, right, ""), left, "")
}

func copyText(text string) tea.Cmd {
	return func() tea.Msg {
		return readingActionResult{action: "Copied to clipboard", err: clipboard.WriteAll(text)}
	}
}

func openLink(href string) tea.Cmd {
	return func() tea.Msg {
		u, err := url.Parse(href)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "mailto") {
			return readingActionResult{err: fmt.Errorf("Unsupported link")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		// Pass the complete destination as one argument, never through a shell.
		err = exec.CommandContext(ctx, "xdg-open", href).Run()
		return readingActionResult{action: "Opened link", err: err}
	}
}

func (m *Model) copyMessage() tea.Cmd {
	l := m.visibleLetter()
	if l == nil || m.reading || m.thread.reading {
		return nil
	}
	body := l.Body
	if l.HTML != "" {
		body = ansi.Strip(styledHTML(l.HTML, 10000, false))
	}
	return copyText(fmt.Sprintf("%s\nFrom: %s <%s>\nTo: %s\n\n%s", l.Subject, l.From, l.Address, l.To, body))
}

// Inspect the rendered cells, including viewport scrolling and wrapped OSC 8
// labels. Wc widths match Kitty's physical positions for Hindi combining marks.
func linkAt(content string, point screenPoint) string {
	x, y, state := 0, 0, byte(0)
	href := ""
	for len(content) > 0 {
		seq, width, n, next := ansi.DecodeSequenceWc(content, state, nil)
		if n == 0 {
			break
		}
		content, state = content[n:], next
		if strings.HasPrefix(seq, "\x1b]8;") {
			data := strings.TrimSuffix(strings.TrimSuffix(seq[4:], "\x1b\\"), "\a")
			if _, value, ok := strings.Cut(data, ";"); ok {
				href = value
			}
		} else if seq == "\n" {
			x, y = 0, y+1
		} else if width > 0 {
			if y == point.y && point.x >= x && point.x < x+width {
				return href
			}
			x += width
		}
		if y > point.y {
			break
		}
	}
	return ""
}

func (s readerSelection) bounds(y int) (int, int, bool) {
	a, b := s.start, s.end
	if a.y > b.y || (a.y == b.y && a.x > b.x) {
		a, b = b, a
	}
	if y < a.y || y > b.y {
		return 0, 0, false
	}
	left, right := s.left, s.right
	if y == a.y {
		left = a.x
	}
	if y == b.y {
		right = b.x + 1
	}
	return left, right, true
}

func (s readerSelection) text() string {
	var lines []string
	for y, row := range s.rows {
		if left, right, ok := s.bounds(y); ok {
			lines = append(lines, strings.TrimRight(ansi.Strip(cutCells(row, left, right)), " "))
		}
	}
	return strings.Trim(strings.Join(lines, "\n"), "\n")
}

func (m Model) selectionView(content string) string {
	s := m.selection
	if !s.active || !s.dragged {
		return content
	}
	rows := strings.Split(content, "\n")
	style := lipgloss.NewStyle().Background(selectedBG).Foreground(paper)
	for y, row := range rows {
		if left, right, ok := s.bounds(y); ok {
			selected := ansi.Strip(cutCells(row, left, right))
			rows[y] = cutCells(row, 0, left) + style.Render(selected) + cutCells(row, right, ansi.StringWidthWc(row))
		}
	}
	return strings.Join(rows, "\n")
}

func (m *Model) readerMouse(v tea.MouseMsg) (tea.Cmd, bool) {
	s := &m.selection
	reader := m.width - m.readerWidth()
	if v.Action == tea.MouseActionMotion && s.active {
		s.end = screenPoint{max(s.left, min(s.right-1, v.X)), max(2, min(m.height-6, v.Y))}
		s.dragged = s.dragged || s.end != s.start
		return nil, true
	}
	if v.Action == tea.MouseActionRelease && s.active {
		s.end = screenPoint{max(s.left, min(s.right-1, v.X)), max(2, min(m.height-6, v.Y))}
		s.dragged = s.dragged || s.end != s.start
		selection := *s
		*s = readerSelection{}
		if selection.dragged {
			if text := selection.text(); strings.TrimSpace(text) != "" {
				return copyText(text), true
			}
		} else if selection.link != "" && v.X == selection.start.x && v.Y == selection.start.y {
			return openLink(selection.link), true
		}
		return nil, true
	}
	if v.Action != tea.MouseActionPress || v.Button != tea.MouseButtonLeft || v.X < reader+3 || v.X >= m.width-3 || v.Y < 2 || v.Y > m.height-6 {
		if v.Action == tea.MouseActionPress {
			*s = readerSelection{}
		}
		return nil, false
	}
	if m.html.original && !m.attachments.open && v.Y >= m.readerBodyTop() {
		m.setStatus("H returns to selectable text · y copies the message", false)
		return nil, true
	}
	m.focus = 2
	point := screenPoint{v.X, v.Y}
	content := m.viewContent()
	*s = readerSelection{active: true, start: point, end: point, left: reader + 3, right: m.width - 3,
		rows: strings.Split(content, "\n"), link: linkAt(content, point)}
	return nil, true
}
