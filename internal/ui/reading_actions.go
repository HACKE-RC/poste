package ui

import (
	"context"
	"fmt"
	"github.com/hacke-rc/poste/internal/terminaltext"
	"net/url"
	"os/exec"
	"regexp"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

type screenPoint struct{ x, y int }
type readerSelection struct {
	active, dragged bool
	start, end      screenPoint
	left, right     int
	rows            []string
	link            string
	picture         bool // dragged over the original HTML picture
}

type readingActionResult struct {
	action string
	err    error
}

func (m *Model) acceptReadingAction(v readingActionResult) tea.Cmd {
	if v.err != nil {
		m.setStatus("Could not complete action: "+v.err.Error(), true)
	} else {
		m.setStatus(v.action, false)
	}
	return nil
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
	var b strings.Builder
	x := 0
	previousIncluded := left == 0
	for len(text) > 0 {
		seq, w, n, plain := terminaltext.Decode(text)
		if n == 0 {
			break
		}
		include := x+w > left && x < right
		if w > 0 {
			previousIncluded = include
		} else {
			// Keep formatting controls for every slice, but attach source marks
			// to their preceding visible group so adjacent slices never duplicate
			// them. Leading marks stay with a slice starting at column zero.
			include = plain == "" || previousIncluded
		}
		if include {
			b.WriteString(seq)
		}
		x += w
		text = text[n:]
	}
	return b.String()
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
		body = terminaltext.Plain(styledHTML(l.HTML, 10000, false))
	}
	return copyText(fmt.Sprintf("%s\nFrom: %s <%s>\nTo: %s\n\n%s", l.Subject, l.From, l.Address, l.To, body))
}

// Inspect the rendered cells, including viewport scrolling and wrapped OSC 8
// labels. Wc widths match Kitty's physical positions for Hindi combining marks.
func linkAt(content string, point screenPoint) string {
	x, y := 0, 0
	href := ""
	for len(content) > 0 {
		seq, width, n, _ := terminaltext.Decode(content)
		if n == 0 {
			break
		}
		content = content[n:]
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
	// Snap partial selections to shaped-group boundaries so the highlight never
	// draws the same word twice on opposite sides of a selection edge.
	if y >= 0 && y < len(s.rows) {
		x := 0
		for rest := s.rows[y]; len(rest) > 0; {
			_, w, n, _ := terminaltext.Decode(rest)
			if n == 0 {
				break
			}
			if x < left && left < x+w {
				left = x
			}
			if x < right && right < x+w {
				right = x + w
			}
			x += w
			rest = rest[n:]
		}
	}
	return left, right, true
}

func (s readerSelection) text() string {
	var lines []string
	for y, row := range s.rows {
		if left, right, ok := s.bounds(y); ok {
			lines = append(lines, strings.TrimRight(terminaltext.Plain(cutCells(row, left, right)), " "))
		}
	}
	return strings.Trim(strings.Join(lines, "\n"), "\n")
}

func (m Model) selectionView(content string) string {
	s := m.selection
	if !s.active || !s.dragged || s.picture {
		return content
	}
	rows := strings.Split(content, "\n")
	style := lipgloss.NewStyle().Background(themeStyles().selectedBG).Foreground(themeStyles().paper)
	for y, row := range rows {
		if left, right, ok := s.bounds(y); ok {
			selected := terminaltext.Unstyled(cutCells(row, left, right))
			rows[y] = cutCells(row, 0, left) + style.Render(selected) + cutCells(row, right, terminaltext.Width(row))
		}
	}
	return strings.Join(rows, "\n")
}

func (m *Model) readerMouse(v mouseMsg) (tea.Cmd, bool) {
	s := &m.selection
	preview := m.attachments.open && (m.attachmentSidebarWidth() == 0 || v.X >= m.attachmentLeft())
	if s.active && (v.Action == mouseMotion || v.Action == mouseRelease) {
		preview = m.attachments.open && (m.attachmentSidebarWidth() == 0 || s.left >= m.attachmentLeft())
	}
	reader, width := m.readerLeft(), m.readerWidth()
	if preview {
		reader, width = m.attachmentLeft(), m.attachmentWidth()
		if m.attachmentSidebarWidth() > 0 {
			reader++
		}
	}
	right := reader + width - 3
	// Both physical rows of a large heading select the same logical text.
	if m.largeSubject() && !preview && !m.reading && m.visibleLetter() != nil && v.Y >= mailTopPadding && v.Y < mailTopPadding+m.subjectHeight() {
		v.Y = mailTopPadding + ((v.Y-mailTopPadding)/2)*2 + 1
	}
	if v.Action == mouseMotion && s.active {
		s.end = screenPoint{max(s.left, min(s.right-1, v.X)), max(mailTopPadding, min(m.height-4, v.Y))}
		s.dragged = s.dragged || s.end != s.start
		if s.picture {
			return m.pictureHighlight(), true
		}
		return nil, true
	}
	if v.Action == mouseRelease && s.active {
		s.end = screenPoint{max(s.left, min(s.right-1, v.X)), max(mailTopPadding, min(m.height-4, v.Y))}
		s.dragged = s.dragged || s.end != s.start
		selection := *s
		*s = readerSelection{}
		var cmd tea.Cmd
		if selection.dragged {
			text := selection.text()
			if selection.picture {
				text = m.pictureText(selection.start, selection.end)
			}
			if strings.TrimSpace(text) != "" {
				cmd = copyText(text)
			}
		} else if selection.link != "" && v.X == selection.start.x && v.Y == selection.start.y {
			cmd = openLink(selection.link)
		}
		if selection.picture && kittyEnabled() {
			cmd = tea.Batch(tea.Raw(clearPictureHighlight()), cmd)
		}
		return cmd, true
	}
	if v.Action != mousePress || v.Button != tea.MouseLeft || v.X < reader+3 || v.X >= right || v.Y < mailTopPadding || v.Y > m.height-4 {
		if v.Action == mousePress {
			*s = readerSelection{}
		}
		return nil, false
	}
	if m.html.original && !preview && v.Y >= m.readerBodyTop() {
		if _, ok := m.pictureCell(v.X, v.Y); !ok {
			return nil, true
		}
		m.focus = paneReader
		point := screenPoint{v.X, v.Y}
		*s = readerSelection{active: true, picture: true, start: point, end: point, left: reader + 3, right: right,
			link: m.pictureLinkAt(v.X, v.Y)}
		return nil, true
	}
	m.focus = paneReader
	point := screenPoint{v.X, v.Y}
	content := m.viewContent()
	*s = readerSelection{active: true, start: point, end: point, left: reader + 3, right: right,
		rows: strings.Split(content, "\n"), link: m.html.styledDestinations.target(linkAt(content, point))}
	return nil, true
}
