package ui

import (
	"fmt"
	"image/color"
	"strings"
	"time"

	"github.com/hacke-rc/poste/internal/mailbox"
	"github.com/hacke-rc/poste/internal/terminaltext"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// A toast tells of something that just happened, such as a sent message or
// an archived one, in a card that slides in at the bottom right of the mail
// screen and fades out. The footer's status line keeps hints and work in
// progress.

type toastKind int

const (
	toastDone toastKind = iota
	toastUndo
	toastFailed
	toastMail
)

type toast struct {
	id   int
	text string
	kind toastKind
	born time.Time
	// arrival is the one new message a new-mail toast announces; a click
	// opens it.
	arrival *mailbox.Message
}

const (
	toastEnter = 260 * time.Millisecond
	toastLeave = 600 * time.Millisecond
	toastStay  = 3 * time.Second
	toastMax   = 3
	toastFPS   = 30
)

// toastFrame redraws toasts that are moving or fading.
type toastFrame struct{}

// stay is how long a toast stays put; a failure or new mail is read more
// slowly.
func (t toast) stay() time.Duration {
	if t.kind == toastFailed || t.kind == toastMail {
		return 2 * toastStay
	}
	return toastStay
}

func (t toast) gone(now time.Time) bool {
	return now.Sub(t.born) >= toastEnter+t.stay()+toastLeave
}

// shown is how far in a toast has slid (0 to 1) and how visible it is.
func (t toast) shown(now time.Time) (in, visible float64) {
	age := now.Sub(t.born)
	in = min(1, float64(age)/float64(toastEnter))
	in = 1 - (1-in)*(1-in)*(1-in) // ease out
	visible = 1
	if leaving := age - toastEnter - t.stay(); leaving > 0 {
		visible = max(0, 1-float64(leaving)/float64(toastLeave))
	}
	return in, visible
}

// toast shows text in a card; the newest is on top. Update starts the
// frames that move it.
func (m *Model) toast(text string, kind toastKind) {
	m.toastSeq++
	m.toasts = append([]toast{{id: m.toastSeq, text: text, kind: kind, born: time.Now()}}, m.toasts...)
	if len(m.toasts) > toastMax {
		m.toasts = m.toasts[:toastMax]
	}
}

// startToasts is the first frame of toasts that have none coming.
func (m *Model) startToasts() tea.Cmd {
	if len(m.toasts) == 0 || m.toastTicking {
		return nil
	}
	m.toastTicking = true
	return m.toastTick()
}

// toastTick asks for the next frame: soon while a toast moves or fades,
// otherwise when the next one starts to fade.
func (m Model) toastTick() tea.Cmd {
	now := time.Now()
	next := time.Duration(-1)
	for _, t := range m.toasts {
		age := now.Sub(t.born)
		var wait time.Duration
		switch {
		case age < toastEnter || age >= toastEnter+t.stay():
			wait = time.Second / toastFPS
		default:
			wait = toastEnter + t.stay() - age
		}
		if next < 0 || wait < next {
			next = wait
		}
	}
	if next < 0 {
		return nil
	}
	return tea.Tick(next, func(time.Time) tea.Msg { return toastFrame{} })
}

func (m *Model) acceptToastFrame() tea.Cmd {
	now := time.Now()
	kept := m.toasts[:0]
	for _, t := range m.toasts {
		if !t.gone(now) {
			kept = append(kept, t)
		}
	}
	m.toasts = kept
	cmd := m.toastTick()
	m.toastTicking = cmd != nil
	return cmd
}

// clickToast opens the message a new-mail toast announces, when the list
// still shows it, and dismisses the toast.
func (m *Model) clickToast(id int) tea.Cmd {
	var arrival *mailbox.Message
	for _, t := range m.toasts {
		if t.id == id {
			arrival = t.arrival
		}
	}
	m.dismissToast(id)
	if arrival == nil {
		return nil
	}
	for i, msg := range m.messages {
		if arrivalID(msg) == arrivalID(*arrival) {
			var closed tea.Cmd
			if m.thread.open {
				closed = m.closeThread()
			}
			m.mailRange = mailRange{}
			return tea.Batch(closed, m.jumpToMessage(i), m.openSelected())
		}
	}
	m.setStatus("That message is no longer in this list", false)
	return nil
}

func (m *Model) dismissToast(id int) {
	for i, t := range m.toasts {
		if t.id == id {
			m.toasts = append(m.toasts[:i], m.toasts[i+1:]...)
			return
		}
	}
}

// drawToasts lays the cards over the bottom right of a drawn screen, above
// its status bar, and makes each one a target that dismisses it.
func (m Model) drawToasts(screen string, all *zones) string {
	if len(m.toasts) == 0 {
		return screen
	}
	now := time.Now()
	p := themeStyles()
	lines := strings.Split(screen, "\n")
	// Stack at the bottom right, one row above the separator over the
	// status bar, newest (first) on top. When the cards don't fit, the
	// oldest go first.
	type placed struct {
		t    toast
		x, w int
		rows []string
	}
	var cards []placed
	height := 0
	for _, t := range m.toasts {
		in, visible := t.shown(now)
		if visible <= 0 {
			continue
		}
		card := toastCard(t, min(48, m.width/2), visible, p)
		width := lipgloss.Width(card)
		rows := strings.Split(card, "\n")
		if m.height-footerHeight-2-height-len(rows) < mailTopPadding {
			break
		}
		height += len(rows)
		cards = append(cards, placed{t, m.width - width - 2 + int((1-in)*float64(width+2)), width, rows})
	}
	row := m.height - footerHeight - 2 - height
	for _, c := range cards {
		for i, line := range c.rows {
			if y := row + i; y < len(lines) && c.x < m.width {
				lines[y] = overlayCells(lines[y], c.x, ansi.Truncate(line, m.width-c.x, ""))
			}
		}
		all.add(fmt.Sprintf("toast:%d", c.t.id), c.x, row, min(c.w, m.width-c.x), len(c.rows), zPopup)
		row += len(c.rows)
	}
	return strings.Join(lines, "\n")
}

// toastCard draws one toast at the given visibility, fading every colour
// into the screen's background.
func toastCard(t toast, maxWidth int, visible float64, p *paletteStyles) string {
	icon, accent := "✓", p.sage
	switch t.kind {
	case toastUndo:
		icon, accent = "↶", p.brass
	case toastFailed:
		icon, accent = "✗", p.warning.GetForeground()
	case toastMail:
		icon, accent = "●", p.senderColor
	}
	fade := func(c color.Color) color.Color {
		steps := lipgloss.Blend1D(11, p.ink, c)
		return steps[min(10, max(0, int(visible*10+0.5)))]
	}
	text := clip(oneLine(t.text), max(1, maxWidth-6))
	// One surface, the screen's own background, under every cell: the
	// border, its padding, and each styled span (a span's reset would
	// otherwise drop to the terminal's default background).
	bg := lipgloss.NewStyle().Background(p.ink)
	body := bg.Foreground(fade(accent)).Bold(true).Render(icon) + bg.Render(" ") + bg.Foreground(fade(p.paper)).Render(text)
	return bg.Border(lipgloss.RoundedBorder()).BorderForeground(fade(accent)).BorderBackground(p.ink).
		Padding(0, 1).Render(body)
}

// overlayCells writes over cells of a drawn line from cell x on. It walks
// the line in the units the output writer translates, so a Kitty heading or
// shaped Devanagari group is kept whole or replaced by spaces, never cut:
// a cut marker is no longer one the writer can translate. Styles and links
// set under the overlay still apply to the cells after it.
func overlayCells(line string, x int, over string) string {
	end := x + ansi.StringWidth(over)
	var left, hidden, right strings.Builder
	at := 0
	for len(line) > 0 {
		seq, w, n, plain := terminaltext.Decode(line)
		if n == 0 {
			right.WriteString(line)
			break
		}
		line = line[n:]
		switch {
		case w == 0 && at < end && at >= x && plain == "":
			hidden.WriteString(seq) // a style or link the covered cells set
		case w == 0 && at < x || at >= end:
			if at < x {
				left.WriteString(seq)
			} else {
				right.WriteString(seq)
			}
		case at+w <= x:
			left.WriteString(seq)
		case at < x:
			// Straddles the left edge: blanks up to the overlay, and past it
			// when it is wider than the overlay.
			left.WriteString(strings.Repeat(" ", x-at))
			right.WriteString(strings.Repeat(" ", max(0, at+w-end)))
		case at+w > end:
			// Straddles the right edge: blanks after it.
			right.WriteString(strings.Repeat(" ", at+w-end))
		}
		at += w
	}
	return left.String() + "\x1b[m" + over + "\x1b[m" + hidden.String() + right.String()
}

// changeToast describes a mail change for a toast, or "" for one too
// routine to announce: opening a message marks it read.
func (m Model) changeToast(change mailbox.Mutation, count int) string {
	var text string
	switch change.Kind {
	case mailbox.MutationMove:
		text = "Moved to " + change.Destination
		for _, f := range m.folders {
			if f.Path != change.Destination {
				continue
			}
			switch f.Role {
			case mailbox.FolderAll:
				text = "Archived"
			case mailbox.FolderTrash:
				text = "Moved to Trash"
			default:
				text = "Moved to " + f.Name
			}
		}
	case mailbox.MutationLabel:
		text = "Labelled " + change.Label
		if !change.Value {
			text = "Removed label " + change.Label
		}
	case mailbox.MutationFlag:
		switch {
		case change.Flag == mailbox.FlagSeen && change.Value:
			return ""
		case change.Flag == mailbox.FlagSeen:
			text = "Marked unread"
		case change.Value:
			text = "Starred"
		default:
			text = "Unstarred"
		}
	default:
		return ""
	}
	if count > 1 {
		text += fmt.Sprintf(" · %d messages", count)
	}
	return text
}
