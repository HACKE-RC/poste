package ui

import (
	"fmt"
	"poste/internal/terminaltext"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func clip(s string, w int) string {
	return terminaltext.Truncate(terminaltext.Prepare(s), max(0, w), "…")
}
func wrap(s string, w int) string {
	return terminaltext.Wrap(s, w)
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
	return lipgloss.NewStyle().Foreground(themeStyles().line).Render(strings.Repeat("─", max(0, width)))
}
func (m Model) View() string {
	return paintFrame(m.selectionView(m.viewContent()), m.width, m.height)
}
func (m Model) viewContent() string {
	if m.width < 60 || m.height < 18 {
		return themeStyles().normal.Render("\n  poste\n\n  A little more room, please.\n  Resize to at least 60 × 18.\n\n  Ctrl+C to exit.")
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
	if m.themePicker {
		return m.themeView()
	}
	if m.folderPicker {
		return m.folderView()
	}
	h := m.height - 7
	label := "GMAIL"
	if m.demo {
		label = "DEMO · no mail is sent"
	}
	top := themeStyles().accent.Bold(true).Render("  poste") + themeStyles().quiet.Render("  /  a quieter inbox")
	right := themeStyles().quiet.Render(label + "  ")
	top += strings.Repeat(" ", max(1, m.width-lipgloss.Width(top)-lipgloss.Width(right))) + right
	var content string
	if m.width >= 110 {
		content = lipgloss.JoinHorizontal(lipgloss.Top, m.sidebar(22, h), m.messageList(m.listWidth(), h), m.reader(m.readerWidth(), h))
	} else {
		content = lipgloss.JoinHorizontal(lipgloss.Top, m.messageList(m.listWidth(), h), m.reader(m.readerWidth(), h))
	}
	divider := readerDivider(m.width)
	return m.imageProtocol + lipgloss.NewStyle().Background(themeStyles().ink).Foreground(themeStyles().paper).Width(m.width).Height(m.height).MaxHeight(m.height).Render(top+"\n"+divider+"\n"+content+"\n\n\n"+m.footerView())
}
func (m Model) sidebar(w, h int) string {
	rows := []string{themeStyles().label.Bold(true).Render("  MAILBOXES"), ""}
	icons := map[string]string{"inbox": "▣", "starred": "☆", "sent": "↗", "drafts": "≡", "all": "▤", "trash": "⌫", "spam": "!", "label": "·", "important": "!"}
	// Keep the selected mailbox visible even with a long Gmail label list.
	count := max(1, h-7)
	start := max(0, m.folder-count+1)
	for i := start; i < len(m.folders) && i < start+count; i++ {
		f := m.folders[i]
		text := "  " + icons[f.Role] + "  " + f.Name
		style := lipgloss.NewStyle().Foreground(themeStyles().secondary)
		if i == m.folder {
			style = themeStyles().accent.Bold(true).Background(themeStyles().selectedBG)
			if m.focus == 0 {
				text = "▎ " + icons[f.Role] + "  " + f.Name
			}
		}
		rows = append(rows, style.Width(w-2).Render(clip(text, w-3)))
	}
	for len(rows) < h-4 {
		rows = append(rows, "")
	}
	rows = append(rows, themeStyles().quiet.Render("  c  New message"), themeStyles().quiet.Render("  d  Local draft"), "", themeStyles().quiet.Render("  "+clip(m.email, w-4)))
	return lipgloss.NewStyle().BorderRight(true).BorderStyle(lipgloss.NormalBorder()).BorderForeground(themeStyles().line).Render(panel(strings.Join(rows, "\n"), w-1, h))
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
	rows := []string{themeStyles().accent.Bold(true).Render("  "+clip(title, w-12)) + themeStyles().quiet.Render(fmt.Sprintf("  %d/%d", m.pageIndex+1, max(1, (m.total+pageSize-1)/pageSize))), ""}
	capacity := m.listCapacity()
	start := min(m.offset, max(0, len(m.messages)-capacity))
	if len(m.messages) == 0 {
		text := "Nothing here.\n\n  Enjoy a little quiet."
		if m.busy || m.syncing {
			text = "Fetching 20 messages…"
		} else if m.query != "" {
			text = "No matching messages.\n\n  Esc to clear search."
		}
		rows = append(rows, themeStyles().quiet.Render("  "+text))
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
		p := themeStyles()
		bg := p.ink
		if i == m.cursor {
			bg = p.selectedBG
		}
		base := lipgloss.NewStyle().Background(bg)
		senderStyle := base.Foreground(p.secondary)
		if msg.Unread {
			senderStyle = base.Foreground(p.senderColor).Bold(true)
		}
		prefix := " "
		if i == m.cursor {
			prefix = "▎"
		}
		first := base.Foreground(p.sage).Render(prefix) + base.Foreground(p.labelColor).Render(dot) + " " + senderStyle.Render(who) + strings.Repeat(" ", max(1, w-6-ansi.StringWidth(who)-len(date))) + base.Foreground(p.muted).Render(date)
		second := "   " + base.Foreground(p.paper).Render(clip(oneLine(msg.Subject), w-6-len(star)))
		if msg.Starred {
			second += base.Foreground(p.brass).Render(" ★")
		}
		rows = append(rows, fillSurface(clip(first, w-2), bg, w-1), fillSurface(second, bg, w-1), "")
	}
	return lipgloss.NewStyle().BorderRight(true).BorderStyle(lipgloss.NormalBorder()).BorderForeground(themeStyles().line).Render(panel(strings.Join(rows, "\n"), w-1, h))
}
func (m Model) reader(w, h int) string {
	if m.attachments.open {
		return m.attachmentReader(w, h)
	}
	if m.reading || (m.thread.open && m.thread.reading) {
		return panel(themeStyles().quiet.Render("\n   "+m.spin.View()+" Opening message…"), w, h)
	}
	if m.visibleLetter() == nil {
		return panel(themeStyles().quiet.Render("\n   YOUR READING ROOM\n\n   Select a message to settle in."), w, h)
	}
	l := m.visibleLetter()
	star := ""
	if l.Starred {
		star = lipgloss.NewStyle().Foreground(themeStyles().brass).Render("  ★")
	}
	heading := themeStyles().strong.Render(m.subjectHeading()) + star
	sender := themeStyles().sender.Bold(true).Render(clip(oneLine(l.From), w-7))
	if m.thread.open {
		position := fmt.Sprintf("  %d/%d", m.thread.active+1, len(m.thread.entries))
		sender = themeStyles().sender.Bold(true).Render(clip(oneLine(l.From), w-7-len(position))) + themeStyles().quiet.Render(position)
	}
	meta := themeStyles().quiet.Render(clip(oneLine(l.Address)+"  ·  "+l.Date.Local().Format("Jan 2, 15:04 MST"), w-6))
	recipient := themeStyles().label.Bold(true).Render("To ") + themeStyles().quiet.Render(clip(oneLine(l.To), w-9))
	if m.thread.open {
		recipient += "\n" + themeStyles().accent.Bold(true).Render(clip(m.replySummary(m.thread.active), w-6))
	}
	vp := m.viewport
	vp.Width = w - 6
	vp.Height = m.readerBodyHeight()
	divider := readerDivider(w - 6)
	content := heading + "\n" + divider + "\n\n" + sender + "\n" + meta + "\n" + recipient + "\n" + divider + "\n\n" + themeStyles().normal.Render(vp.View())
	return panel(lipgloss.NewStyle().Padding(0, 3).Render(content), w, h)
}
func (m Model) setupView() string {
	w := min(66, m.width-8)
	check := "[ ]"
	if m.remember {
		check = "[✓]"
	}
	status := themeStyles().quiet.Render("Your password goes directly to Google.")
	if m.status != "" {
		s := themeStyles().quiet
		if m.failure {
			s = themeStyles().warning
		}
		status = s.Render(wrap(m.status, w-4))
	}
	if m.busy {
		status = m.spin.View() + " " + status
	}
	content := themeStyles().accent.Bold(true).Render("poste") + themeStyles().quiet.Render("  /  make room for your mail") + "\n\n" + themeStyles().strong.Render("Your inbox. A little quieter.") + "\n\n" + themeStyles().normal.Render("Connect Gmail in one small step.") + "\n" + themeStyles().quiet.Render("Use your email and a Google app password.") + "\n\n" + themeStyles().quiet.Render("EMAIL ADDRESS") + "\n" + m.inputs[0].View() + "\n\n" + themeStyles().quiet.Render("APP PASSWORD") + "\n" + m.inputs[1].View() + "\n\n" + themeStyles().accent.Render(check+" Remember in system keyring") + themeStyles().quiet.Render("  ctrl+r") + "\n\n" + themeStyles().normal.Render("1. Open myaccount.google.com/apppasswords") + "\n" + themeStyles().normal.Render("2. Name it “poste”, then paste the generated code") + "\n" + themeStyles().quiet.Render("Requires 2-Step Verification. Managed accounts may restrict it.") + "\n\n" + status + "\n\n" + themeStyles().accent.Render("enter connect") + themeStyles().quiet.Render("   tab next   ctrl+o open Google   esc quit")
	card := lipgloss.NewStyle().Padding(1, 2).Width(w).Border(lipgloss.RoundedBorder()).BorderForeground(themeStyles().line).Render(content)
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, card)
}
func (m Model) composeView() string {
	w := min(88, m.width-12)
	title := "New message"
	if m.replyID != "" {
		title = "Reply"
	}
	status := m.status
	style := themeStyles().quiet
	if m.failure {
		style = themeStyles().warning
	}
	if m.busy {
		status = m.spin.View() + " " + status
	}
	if m.confirm == "send" {
		status = "Send to " + oneLine(m.compose[0].Value()) + "?   y / Enter send · Esc cancel"
		style = themeStyles().accent
	}
	if m.confirm == "draft" {
		status = "Keep this draft?   s / Enter save · d discard · Esc keep writing"
		style = themeStyles().accent
	}
	text := themeStyles().accent.Bold(true).Render("poste") + themeStyles().quiet.Render("  /  "+title) + "\n\n" + themeStyles().quiet.Render("From    ") + themeStyles().normal.Render(m.email) + "\n" + themeStyles().quiet.Render("To      ") + m.compose[0].View() + "\n" + themeStyles().quiet.Render("Subject ") + m.compose[1].View() + "\n\n" + themeStyles().quiet.Render(strings.Repeat("─", w-4)) + "\n" + m.body.View() + "\n" + style.Render(wrap(status, w-4)) + "\n\n" + themeStyles().quiet.Render("ctrl+x send   ctrl+s save & close   tab next field   esc close")
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, lipgloss.NewStyle().Width(w).Padding(1, 2).Border(lipgloss.RoundedBorder()).BorderForeground(themeStyles().line).Render(text))
}
func (m Model) helpView() string {
	text := themeStyles().accent.Bold(true).Render("poste  /  at your fingertips") + "\n\n" + themeStyles().normal.Render(`NAVIGATE                         MANAGE
Tab / Shift+Tab  Switch pane      c       Compose
j k / ↑ ↓       Move / scroll    r       Reply
Enter           Read, mark seen  s       Toggle star
/               Search mailbox   u       Toggle read / unread
Esc             Clear search     e       Archive from Inbox
R               Refresh          # / Del Move to Trash (confirm)
n / p           Next / previous  D       Download attachments
g / G           First / last     d       Resume local draft
PgUp / PgDn     Page / scroll    q       Quit
T               Choose theme (live preview; Enter saves)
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
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, lipgloss.NewStyle().Padding(1, 3).Border(lipgloss.RoundedBorder()).BorderForeground(themeStyles().line).Render(text))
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
