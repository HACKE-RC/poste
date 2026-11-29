package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hacke-rc/poste/internal/mailbox"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// Resting the pointer on a message in the list shows a card with its first
// lines, read from the local cache only, so a glance never opens the
// message, marks it read or asks the provider for anything.

const (
	peekDelay = 500 * time.Millisecond
	peekWidth = 52
	peekLines = 4
)

type peekState struct {
	token       int
	index       int  // the row under the pointer
	active      bool // the pointer rests on a row
	shown       bool
	loaded      bool
	lines       []string
	attachments int
}

type peekDue struct{ token int }

type peekLoaded struct {
	token       int
	lines       []string
	attachments int
}

// hidePeek drops the card and any wait for one.
func (m *Model) hidePeek() {
	m.peek = peekState{token: m.peek.token + 1}
}

// pointerMoved starts the wait for a card when the pointer comes to rest
// on a message other than the one in the reader, and hides it otherwise.
func (m *Model) pointerMoved() tea.Cmd {
	t := m.targetAt(m.pointer.x, m.pointer.y)
	if t.kind == "message" && m.peek.active && t.index == m.peek.index {
		return nil
	}
	m.hidePeek()
	if !m.prefs.HoverHighlight || m.mode != modeMail || m.searching || m.menu.kind != menuNone ||
		t.kind != "message" || t.index == m.cursor || t.index >= len(m.messages) {
		return nil
	}
	m.peek.index, m.peek.active = t.index, true
	token := m.peek.token
	return tea.Tick(peekDelay, func(time.Time) tea.Msg { return peekDue{token} })
}

// acceptPeekDue shows the card and reads the message's cached body.
func (m *Model) acceptPeekDue(v peekDue) tea.Cmd {
	if v.token != m.peek.token || !m.pointerIn || !m.peek.active || m.peek.index >= len(m.messages) {
		return nil
	}
	m.peek.shown = true
	msg, folder, store, service, demo := m.messages[m.peek.index], m.folderPath(), m.store, m.service, m.demo
	token := v.token
	w := min(peekWidth, max(12, m.width-4))
	return func() tea.Msg {
		var (
			l   mailbox.Letter
			err = errNoPreview
		)
		switch {
		case store != nil:
			l, err = store.Letter(folder, msg)
		case demo && service != nil:
			l, err = service.Read(context.Background(), folder, msg)
		}
		if err != nil {
			return nil
		}
		return peekLoaded{token: token, lines: peekText(&l, w), attachments: len(l.Attachments)}
	}
}

func (m *Model) acceptPeekLoaded(v peekLoaded) {
	if v.token == m.peek.token && m.peek.shown {
		m.peek.loaded = true
		m.peek.lines = v.lines
		m.peek.attachments = v.attachments
	}
}

// peekCard draws the card for the message under the pointer.
func (m Model) peekCard() string {
	p := themeStyles()
	msg := m.messages[m.peek.index]
	w := min(peekWidth, m.width-4)
	from := oneLine(msg.From)
	if from == "" {
		from = m.privateText(oneLine(msg.Address))
	}
	date := msg.Date.Local().Format("Mon 2 Jan 15:04")
	head := p.sender.Bold(true).Render(m.clip(from, w-lipgloss.Width(date)-2))
	head += strings.Repeat(" ", max(1, w-lipgloss.Width(head)-lipgloss.Width(date))) + p.quiet.Render(date)
	rows := []string{head, p.normal.Render(m.clip(oneLine(msg.Subject), w))}
	if address := m.privateText(oneLine(msg.Address)); address != "" && address != from {
		rows = append(rows, p.quiet.Render(m.clip(address, w)))
	}
	rows = append(rows, p.quiet.Render(strings.Repeat("─", w)))
	if !m.peek.loaded {
		rows = append(rows, p.quiet.Render("Not downloaded yet · Enter opens it"))
	} else {
		lines := m.peek.lines
		if len(lines) == 0 {
			lines = []string{"(no text)"}
		}
		for _, line := range lines {
			rows = append(rows, p.paints().quoted.render(m.privateText(line)))
		}
		if n := m.peek.attachments; n > 0 {
			rows = append(rows, p.quiet.Render(fmt.Sprintf("%d attachment%s", n, plural(n))))
		}
	}
	return lipgloss.NewStyle().Width(w+4).Padding(0, 1).Border(lipgloss.RoundedBorder()).
		BorderForeground(p.line).Background(p.barBG).Render(strings.Join(rows, "\n"))
}

// peekText is the start of a message's own words: quoted history, blank
// runs and signatures left out, wrapped to width.
func peekText(l *mailbox.Letter, width int) []string {
	body := l.Body
	if strings.TrimSpace(body) == "" && l.HTML != "" {
		body = plainHTMLBody(l.HTML)
	}
	var words []string
	for line := range strings.SplitSeq(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "--" || line == "-- " || strings.HasSuffix(line, " wrote:") {
			break
		}
		if line == "" || strings.HasPrefix(line, ">") {
			continue
		}
		words = append(words, line)
	}
	var lines []string
	for _, line := range strings.Split(wrap(strings.Join(words, " "), width), "\n") {
		if len(lines) == peekLines {
			lines[peekLines-1] = clip(lines[peekLines-1], width-1) + "…"
			break
		}
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

// peekLayer places the card beside the pointer, below it when it fits.
func (m Model) peekLayer(screen string) string {
	if !m.peek.shown || m.peek.index >= len(m.messages) || m.mode != modeMail || m.searching {
		return screen
	}
	card := m.peekCard()
	w, h := lipgloss.Width(card), lipgloss.Height(card)
	x := min(max(0, m.pointer.x+2), max(0, m.width-w))
	y := m.pointer.y + 1
	if y+h > m.height-footerHeight {
		y = max(0, m.pointer.y-h)
	}
	return lipgloss.NewCanvas(m.width, m.height).Compose(lipgloss.NewCompositor(
		lipgloss.NewLayer(screen),
		lipgloss.NewLayer(card).X(x).Y(y).Z(2),
	)).Render()
}
