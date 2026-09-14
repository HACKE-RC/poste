package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// Ink surfaces, paper text, sage actions, brass stars. Color signals mail state.
var (
	ink        = lipgloss.Color("#181B20")
	paper      = lipgloss.Color("#E4E0D8")
	secondary  = lipgloss.Color("#A4AAA5")
	muted      = lipgloss.Color("#727A80")
	line       = lipgloss.Color("#30363B")
	sage       = lipgloss.Color("#B1C9AA")
	brass      = lipgloss.Color("#D7B879")
	selectedBG = lipgloss.Color("#29332F")
	accent     = lipgloss.NewStyle().Foreground(sage)
	quiet      = lipgloss.NewStyle().Foreground(muted)
	normal     = lipgloss.NewStyle().Foreground(paper)
	strong     = normal.Bold(true)
	warning    = lipgloss.NewStyle().Foreground(lipgloss.Color("#E2A394"))
)

func clip(s string, w int) string { return ansi.Truncate(s, max(0, w), "…") }
func wrap(s string, w int) string {
	return ansi.Hardwrap(ansi.Wordwrap(s, max(1, w), ""), max(1, w), true)
}
func (m Model) readerWidth() int {
	if m.width < 110 {
		return m.width - m.listWidth()
	}
	return m.width - 22 - m.listWidth()
}
func panel(s string, w, h int) string {
	return lipgloss.NewStyle().Width(w).Height(h).MaxWidth(w).MaxHeight(h).Render(s)
}
func readerDivider(width int) string {
	return lipgloss.NewStyle().Foreground(line).Render(strings.Repeat("─", max(0, width)))
}
func (m Model) View() string {
	return paintFrame(m.selectionView(m.viewContent()), m.width, m.height)
}
func (m Model) viewContent() string {
	if m.width < 60 || m.height < 18 {
		return normal.Render("\n  poste\n\n  A little more room, please.\n  Resize to at least 60 × 18.\n\n  Ctrl+C to exit.")
	}
	if m.mode == "connecting" {
		return m.connectingView()
	}
	if m.mode == "setup" {
		return m.setupView()
	}
	if m.mode == "compose" {
		return m.composeView()
	}
	if m.help {
		return m.helpView()
	}
	if m.folderPicker {
		return m.folderView()
	}
	h := m.height - 7
	label := "GMAIL"
	if m.demo {
		label = "DEMO · no mail is sent"
	}
	top := accent.Bold(true).Render("  poste") + quiet.Render("  /  a quieter inbox")
	right := quiet.Render(label + "  ")
	top += strings.Repeat(" ", max(1, m.width-lipgloss.Width(top)-lipgloss.Width(right))) + right
	var content string
	if m.width >= 110 {
		content = lipgloss.JoinHorizontal(lipgloss.Top, m.sidebar(22, h), m.messageList(m.listWidth(), h), m.reader(m.readerWidth(), h))
	} else {
		content = lipgloss.JoinHorizontal(lipgloss.Top, m.messageList(m.listWidth(), h), m.reader(m.readerWidth(), h))
	}
	status := m.status
	if m.busy {
		status = m.spin.View() + " " + status
	}
	if m.syncing {
		label := fmt.Sprintf("Refreshing page %d", m.pageIndex+1)
		if m.restoring {
			label = "Connecting to Gmail"
		}
		status = m.syncBar() + " " + label + " · existing mail stays readable"
	}
	style := quiet
	if m.failure {
		style = warning
	}
	if m.confirm == "trash" {
		status = "Move this message to Trash?   y / Enter  move    Esc  cancel"
		style = warning
	}
	footer := "n/p page   j/k move   A files   b folders   / search   ? help   q quit"
	if m.focus == 2 {
		footer = "j/k scroll   t conversation   [/] message   r reply   A files"
	}
	if m.thread.open {
		footer = "{/} replies   P parent   v quotes   o older   A files   t close"
		if m.thread.loading {
			status = m.spin.View() + " Loading conversation…"
		}
	}
	if l := m.visibleLetter(); l != nil && l.HTML != "" {
		footer = "j/k move   H original HTML   A files   t thread   ? help   q quit"
		if m.focus == 2 {
			footer = "Drag to copy · click links · y copy mail · H HTML · ? help"
		}
		if m.thread.open {
			footer = "{/} replies   P parent   H HTML   A files   v quotes   t close"
		}
		if m.html.original {
			footer = "j/k scroll   H styled reader   A files   t thread   q quit"
		}
	}
	if m.html.loading && !m.attachments.open {
		status = m.spin.View() + " Rendering HTML · styled text stays readable"
	}
	if m.searching {
		status = m.search.View()
		footer = "Gmail search: from:name@example.com  is:unread  subject:hello · Enter search · Esc cancel"
		style = normal
	}
	if m.attachments.open {
		footer = "j/k select   Tab scroll   [/] file   n/p PDF page   D save   Esc back"
		if m.attachments.previewFocus {
			footer = "j/k scroll   Tab select   [/] file   n/p PDF page   D save   Esc back"
		}
		if m.width < 80 {
			footer = "j/k file · Tab scroll · n/p page · D save · Esc back"
			if m.attachments.previewFocus {
				footer = "j/k scroll · Tab files · n/p page · D save · Esc back"
			}
		}
	}
	if m.selection.active && m.selection.dragged {
		status = "Release to copy selected text"
	}
	divider := quiet.Render(strings.Repeat("─", m.width))
	return m.imageProtocol + lipgloss.NewStyle().Background(ink).Foreground(paper).Width(m.width).Height(m.height).MaxHeight(m.height).Render(top+"\n"+divider+"\n"+content+"\n"+divider+"\n"+style.Render("  "+clip(status, m.width-4))+"\n"+quiet.Render("  "+clip(footer, m.width-4)))
}
func (m Model) sidebar(w, h int) string {
	rows := []string{quiet.Render("  MAILBOXES"), ""}
	icons := map[string]string{"inbox": "▣", "starred": "☆", "sent": "↗", "drafts": "≡", "all": "▤", "trash": "⌫", "spam": "!", "label": "·", "important": "!"}
	// Keep the selected mailbox visible even with a long Gmail label list.
	count := max(1, h-7)
	start := max(0, m.folder-count+1)
	for i := start; i < len(m.folders) && i < start+count; i++ {
		f := m.folders[i]
		text := "  " + icons[f.Role] + "  " + f.Name
		style := lipgloss.NewStyle().Foreground(secondary)
		if i == m.folder {
			style = accent.Bold(true).Background(selectedBG)
			if m.focus == 0 {
				text = "▎ " + icons[f.Role] + "  " + f.Name
			}
		}
		rows = append(rows, style.Width(w-2).Render(clip(text, w-3)))
	}
	for len(rows) < h-4 {
		rows = append(rows, "")
	}
	rows = append(rows, quiet.Render("  c  New message"), quiet.Render("  d  Local draft"), "", quiet.Render("  "+clip(m.email, w-4)))
	return lipgloss.NewStyle().BorderRight(true).BorderStyle(lipgloss.NormalBorder()).BorderForeground(line).Render(panel(strings.Join(rows, "\n"), w-1, h))
}
func (m Model) messageList(w, h int) string {
	title := "Inbox"
	if m.folder < len(m.folders) {
		title = m.folders[m.folder].Name
	}
	if m.query != "" {
		title = "Search: " + m.query
	}
	if m.focus == 0 {
		title = "‹ " + title + " ›"
	}
	rows := []string{strong.Render("  "+clip(title, w-12)) + quiet.Render(fmt.Sprintf("  %d/%d", m.pageIndex+1, max(1, (m.total+pageSize-1)/pageSize))), ""}
	capacity := m.listCapacity()
	start := min(m.offset, max(0, len(m.messages)-capacity))
	if len(m.messages) == 0 {
		text := "Nothing here.\n\n  Enjoy a little quiet."
		if m.busy || m.syncing {
			text = "Fetching 20 messages…"
		} else if m.query != "" {
			text = "No matching messages.\n\n  Esc to clear search."
		}
		rows = append(rows, quiet.Render("  "+text))
	}
	for i := start; i < len(m.messages) && i < start+capacity; i++ {
		msg := m.messages[i]
		dot := " "
		if msg.Unread {
			dot = "●"
		}
		star := ""
		if msg.Starred {
			star = " ★"
		}
		date := localListDate(msg.Date, time.Now())
		who := clip(oneLine(msg.From), w-14)
		first := " " + dot + " " + who + strings.Repeat(" ", max(1, w-6-ansi.StringWidth(who)-len(date))) + date
		second := "   " + clip(oneLine(msg.Subject)+star, w-6)
		style := lipgloss.NewStyle().Foreground(secondary)
		if msg.Unread {
			style = normal.Bold(true)
		}
		if i == m.cursor {
			style = style.Background(selectedBG).Foreground(paper)
			first = "▎" + strings.TrimPrefix(first, " ")
		}
		cell := style.Width(w - 1)
		rows = append(rows, cell.Render(clip(first, w-2)), cell.Bold(false).Render(second), "")
	}
	return lipgloss.NewStyle().BorderRight(true).BorderStyle(lipgloss.NormalBorder()).BorderForeground(line).Render(panel(strings.Join(rows, "\n"), w-1, h))
}
func (m Model) reader(w, h int) string {
	if m.attachments.open {
		return m.attachmentReader(w, h)
	}
	if m.reading || (m.thread.open && m.thread.reading) {
		return panel(quiet.Render("\n   "+m.spin.View()+" Opening message…"), w, h)
	}
	if m.visibleLetter() == nil {
		return panel(quiet.Render("\n   YOUR READING ROOM\n\n   Select a message to settle in."), w, h)
	}
	l := m.visibleLetter()
	star := ""
	if l.Starred {
		star = lipgloss.NewStyle().Foreground(brass).Render("  ★")
	}
	heading := strong.Render(m.subjectHeading()) + star
	sender := accent.Bold(true).Render(clip(oneLine(l.From), w-7))
	if m.thread.open {
		position := fmt.Sprintf("  %d/%d", m.thread.active+1, len(m.thread.entries))
		sender = accent.Bold(true).Render(clip(oneLine(l.From), w-7-len(position))) + quiet.Render(position)
	}
	meta := quiet.Render(clip(oneLine(l.Address)+"  ·  "+l.Date.Local().Format("Jan 2, 15:04 MST"), w-6))
	recipient := quiet.Bold(true).Render("To ") + quiet.Render(clip(oneLine(l.To), w-9))
	if m.thread.open {
		recipient += "\n" + accent.Bold(true).Render(clip(m.replySummary(m.thread.active), w-6))
	}
	vp := m.viewport
	vp.Width = w - 6
	vp.Height = m.readerBodyHeight()
	divider := readerDivider(w - 6)
	content := heading + "\n" + divider + "\n\n" + sender + "\n" + meta + "\n" + recipient + "\n" + divider + "\n\n" + normal.Render(vp.View())
	return panel(lipgloss.NewStyle().Padding(0, 3).Render(content), w, h)
}
func (m Model) setupView() string {
	w := min(66, m.width-8)
	check := "[ ]"
	if m.remember {
		check = "[✓]"
	}
	status := quiet.Render("Your password goes directly to Google.")
	if m.status != "" {
		s := quiet
		if m.failure {
			s = warning
		}
		status = s.Render(wrap(m.status, w-4))
	}
	if m.busy {
		status = m.spin.View() + " " + status
	}
	content := accent.Bold(true).Render("poste") + quiet.Render("  /  make room for your mail") + "\n\n" + strong.Render("Your inbox. A little quieter.") + "\n\n" + normal.Render("Connect Gmail in one small step.") + "\n" + quiet.Render("Use your email and a Google app password.") + "\n\n" + quiet.Render("EMAIL ADDRESS") + "\n" + m.inputs[0].View() + "\n\n" + quiet.Render("APP PASSWORD") + "\n" + m.inputs[1].View() + "\n\n" + accent.Render(check+" Remember in system keyring") + quiet.Render("  ctrl+r") + "\n\n" + normal.Render("1. Open myaccount.google.com/apppasswords") + "\n" + normal.Render("2. Name it “poste”, then paste the generated code") + "\n" + quiet.Render("Requires 2-Step Verification. Managed accounts may restrict it.") + "\n\n" + status + "\n\n" + accent.Render("enter connect") + quiet.Render("   tab next   ctrl+o open Google   esc quit")
	card := lipgloss.NewStyle().Padding(1, 2).Width(w).Border(lipgloss.RoundedBorder()).BorderForeground(line).Render(content)
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, card)
}
func (m Model) composeView() string {
	w := min(88, m.width-12)
	title := "New message"
	if m.replyID != "" {
		title = "Reply"
	}
	status := m.status
	style := quiet
	if m.failure {
		style = warning
	}
	if m.busy {
		status = m.spin.View() + " " + status
	}
	if m.confirm == "send" {
		status = "Send to " + oneLine(m.compose[0].Value()) + "?   y / Enter send · Esc cancel"
		style = accent
	}
	if m.confirm == "draft" {
		status = "Keep this draft?   s / Enter save · d discard · Esc keep writing"
		style = accent
	}
	text := accent.Bold(true).Render("poste") + quiet.Render("  /  "+title) + "\n\n" + quiet.Render("From    ") + normal.Render(m.email) + "\n" + quiet.Render("To      ") + m.compose[0].View() + "\n" + quiet.Render("Subject ") + m.compose[1].View() + "\n\n" + quiet.Render(strings.Repeat("─", w-4)) + "\n" + m.body.View() + "\n" + style.Render(wrap(status, w-4)) + "\n\n" + quiet.Render("ctrl+x send   ctrl+s save & close   tab next field   esc close")
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, lipgloss.NewStyle().Width(w).Padding(1, 2).Border(lipgloss.RoundedBorder()).BorderForeground(line).Render(text))
}
func (m Model) helpView() string {
	text := accent.Bold(true).Render("poste  /  at your fingertips") + "\n\n" + normal.Render(`NAVIGATE                         MANAGE
Tab / Shift+Tab  Switch pane      c       Compose
j k / ↑ ↓       Move / scroll    r       Reply
Enter           Read, mark seen  s       Toggle star
/               Search mailbox   u       Toggle read / unread
Esc             Clear search     e       Archive from Inbox
R               Refresh          # / Del Move to Trash (confirm)
n / p           Next / previous  D       Download attachments
g / G           First / last     d       Resume local draft
PgUp / PgDn     Page / scroll    q       Quit
[ / ]           Previous / next message (keeps reader focus)

CONVERSATIONS
t               Open / close full Gmail conversation
{ / }           Previous / next reply
P               Open the message this reply answers
g / G           First / last loaded reply
o               Load older replies (20 at a time)
v               Expand / fold quoted history
r / D           Reply to opened message / save its attachments

HTML MAIL
Styled headings, emphasis, lists, tables, and numbered links by default
Drag text       Select and copy on release (no modifier key)
Click a link    Open its full destination in your browser
y               Copy the opened message
H               Original HTML/CSS in Kitty / return to styled reader
                j/k scroll; embedded images work; remote content blocked

ATTACHMENTS
A               Select and preview files in the opened message
j / k           Select file (Tab switches to preview scrolling)
[ / ]           Previous / next file; n / p changes PDF page
D               Save only the selected file; Esc returns to mail

COMPOSE
Tab             Next field       Ctrl+X  Review & send
Ctrl+S          Save locally     Esc     Save / discard / continue

Gmail search supports from:, subject:, is:unread, has:attachment.
b opens the mailbox picker. Search stays in the chosen mailbox.
Previewing does not mark mail read; Enter does.
Archive removes mail from Inbox. Trash never permanently deletes.
HTML has styled text and a Kitty original view; remote content stays blocked.
One local draft per account session; saving replaces the previous draft.

Press ? or Esc to return.`)
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, lipgloss.NewStyle().Padding(1, 3).Border(lipgloss.RoundedBorder()).BorderForeground(line).Render(text))
}

func (m Model) listWidth() int {
	if m.width >= 110 {
		return max(36, min(52, (m.width-22)/3))
	}
	return max(25, min(36, m.width*2/5))
}
func (m Model) subjectHeading() string {
	l := m.visibleLetter()
	if l == nil {
		return ""
	}
	lines := strings.Split(wrap(oneLine(l.Subject), m.readerWidth()-8), "\n")
	if len(lines) > 3 {
		lines = lines[:3]
		lines[2] = clip(lines[2]+"…", m.readerWidth()-8)
	}
	return strings.Join(lines, "\n")
}
func (m Model) readerBodyHeight() int {
	headingLines := strings.Count(m.subjectHeading(), "\n") + 1
	extra := 0
	if m.thread.open {
		extra = 1
	}
	return max(3, m.height-15-(headingLines-1)-extra)
}
func (m Model) readerBodyTop() int {
	extra := 0
	if m.thread.open {
		extra = 1
	}
	return strings.Count(m.subjectHeading(), "\n") + 10 + extra
}
func localListDate(date, now time.Time) string {
	date = date.In(now.Location())
	if date.Year() == now.Year() && date.YearDay() == now.YearDay() {
		return date.Format("15:04")
	}
	return date.Format("Jan 02")
}
