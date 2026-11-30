package ui

import (
	"errors"
	"fmt"
	"net/mail"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
)

type confirmOption struct {
	title       string
	detail      string
	key         string
	destructive bool
}

type confirmDialogSpec struct {
	title    string
	subtitle string
	meta     []string
	warning  string
	options  []confirmOption
	hints    []keyHint
}

// renderConfirmPopup floats a centered modal confirmation dialog over a dimmed
// base screen, matching Poste's popup grammar and returning only the popup's
// clickable zones (hiding any text cursor underneath).
func (m Model) renderConfirmPopup(base string, spec confirmDialogSpec) (string, zones) {
	p := themeStyles()
	choice := max(0, min(m.confirmChoice, max(0, len(spec.options)-1)))
	w := min(56, max(36, m.width-10))

	titleStyle := p.accent.Bold(true)
	borderColor := p.accent.GetForeground()
	if spec.warning != "" {
		titleStyle = p.warning.Bold(true)
		borderColor = p.warning.GetForeground()
	}

	var cardZones zones
	rows := []string{titleStyle.Render(m.clip(spec.title, w))}
	if spec.subtitle != "" {
		for _, line := range strings.Split(m.wrap(spec.subtitle, w), "\n") {
			rows = append(rows, p.quiet.Render(line))
		}
	}
	if len(spec.meta) > 0 {
		for _, line := range spec.meta {
			rows = append(rows, line)
		}
	}
	if spec.warning != "" {
		for _, line := range strings.Split(m.wrap(spec.warning, w), "\n") {
			rows = append(rows, p.warning.Render(line))
		}
	}
	rows = append(rows, "")

	const keyCol = 5
	for i, opt := range spec.options {
		selected := i == choice
		prefix, labelStyle, keyStyle := "  ", p.normal, p.accent
		if opt.destructive {
			keyStyle = p.warning
		}
		if selected {
			prefix, labelStyle = "› ", p.strong
			if opt.destructive {
				labelStyle = p.warning.Bold(true)
			}
		}
		label := labelStyle.Render(m.clip(opt.title, w-keyCol-4))
		badge := strings.Repeat(" ", max(0, keyCol-lipgloss.Width(opt.key))) + opt.key
		line := prefix + label + strings.Repeat(" ", max(1, w-keyCol-lipgloss.Width(prefix+label))) + keyStyle.Render(badge)
		if selected {
			line = fillSurface(line, p.selectedBG, w)
		}
		cardZones.add(fmt.Sprintf("confirmOption:%d", i), 1, 1+len(rows), w+2, 1, zPopupRow)
		rows = append(rows, line)
	}

	rows = append(rows, p.quiet.Render(strings.Repeat("─", w)))
	if len(spec.options) > 0 {
		rows = append(rows, p.normal.Render(m.clip(spec.options[choice].detail, w)))
	}
	if m.failure && m.status != "" {
		rows = append(rows, p.warning.Render(m.clip(m.status, w)))
	}
	if len(spec.hints) > 0 {
		rows = append(rows, m.keyLines(spec.hints, w)...)
	}

	card := lipgloss.NewStyle().
		Width(w+4).
		Padding(0, 1).
		Border(lipgloss.RoundedBorder()).
		BorderForeground(borderColor).
		Render(strings.Join(rows, "\n"))

	cardW, cardH := lipgloss.Width(card), lipgloss.Height(card)
	x := max(0, (m.width-cardW)/2)
	y := max(0, (m.height-cardH)/2)

	var all zones
	all.add("confirmBox", x, y, cardW, cardH, zPane)
	all.place(x, y, cardZones)

	screen := lipgloss.NewCanvas(m.width, m.height).Compose(lipgloss.NewCompositor(
		lipgloss.NewLayer(dimmed(base)),
		lipgloss.NewLayer(card).X(x).Y(y).Z(1),
	)).Render()
	return screen, all
}

func (m Model) confirmMetaRow(label, value string, width int) string {
	p := themeStyles()
	lbl := fmt.Sprintf("%-8s", label)
	return p.quiet.Render(lbl) + p.normal.Render(m.clip(m.privateText(oneLine(value)), max(1, width-8)))
}

// --- Composer: Close / Discard draft ---

func (m Model) composeCloseSpec() confirmDialogSpec {
	if m.draftOriginal != nil {
		return confirmDialogSpec{
			title:    "Keep your changes?",
			subtitle: "Save your edits, or discard them and keep the original.",
			options: []confirmOption{
				{title: "Save changes", detail: "Save your edits to this draft and return to mail", key: "s"},
				{title: "Discard changes", detail: "Drop your edits and keep the previously saved draft", key: "d", destructive: true},
				{title: "Keep writing", detail: "Return to the composer", key: "Esc"},
			},
			hints: []keyHint{{"↑/↓", "choose"}, {"Enter", "confirm"}, {"s", "save"}, {"d", "discard"}, {"Esc", "cancel"}},
		}
	}
	return confirmDialogSpec{
		title:    "Keep this draft?",
		subtitle: "Save this message as a draft, or discard and close.",
		options: []confirmOption{
			{title: "Save draft", detail: "Save this message as a draft and return to mail", key: "s"},
			{title: "Discard & close", detail: "Close the composer without saving", key: "d", destructive: true},
			{title: "Keep writing", detail: "Return to the composer", key: "Esc"},
		},
		hints: []keyHint{{"↑/↓", "choose"}, {"Enter", "confirm"}, {"s", "save"}, {"d", "discard"}, {"Esc", "cancel"}},
	}
}

func (m *Model) confirmCloseKey(key string) tea.Cmd {
	count := len(m.composeCloseSpec().options)
	switch key {
	case "esc":
		m.confirm = confirmNone
		m.confirmChoice = 0
		return nil
	case "up", "k", "shift+tab":
		m.confirmChoice = (m.confirmChoice - 1 + count) % count
		return nil
	case "down", "j", "tab":
		m.confirmChoice = (m.confirmChoice + 1) % count
		return nil
	case "s", "S":
		return m.runComposeCloseOption(0)
	case "d", "D", "ctrl+d":
		return m.runComposeCloseOption(1)
	case "enter", " ":
		return m.runComposeCloseOption(m.confirmChoice)
	}
	return nil
}

func (m *Model) runComposeCloseOption(choice int) tea.Cmd {
	switch choice {
	case 0:
		m.confirmChoice = 0
		return m.saveDraft()
	case 1:
		if err := m.discardDraft(); err != nil {
			m.setStatus(err.Error(), true)
			return nil
		}
		m.confirm = confirmNone
		m.confirmChoice = 0
		m.mode = modeMail
		hadOriginal := m.draftOriginal != nil
		draftID := m.draftID
		m.clearComposeBuffers()
		if hadOriginal {
			m.setStatus("Changes discarded · draft kept as it was", false)
		} else {
			m.setStatus("Unsaved changes discarded", false)
		}
		return m.syncDraftCmd(draftID)
	case 2:
		m.confirm = confirmNone
		m.confirmChoice = 0
	}
	return nil
}

// --- Composer: Send & Send Conflict ---

func (m Model) confirmSendSpec() confirmDialogSpec {
	w := min(56, max(36, m.width-10))
	d := m.draft()
	title := "Send this message?"
	sendTitle := "Send message"
	sendDetail := "Sends immediately"
	if m.prefs.SendDelay > 0 {
		sendDetail = fmt.Sprintf("Queues for %ds so you can still undo", m.prefs.SendDelay)
	}
	if !m.online {
		title = "Queue this message?"
		sendTitle = "Queue until online"
		sendDetail = "Saved in Outbox on this device until you reconnect"
	}
	warning := ""
	if m.confirm == confirmSendConflict {
		title = "Draft changed on server"
		sendTitle = "Send my version"
		sendDetail = "Sends your version as a new message and leaves the server draft intact"
		warning = "The server copy of this draft changed or was removed."
		if !m.online {
			sendTitle = "Queue my version"
			sendDetail = "Queues your version until online and leaves the server draft intact"
		}
	} else if m.mentionsMissingAttachment() {
		warning = "This message mentions an attachment, but no file is attached."
	}

	toSummary := strings.TrimSpace(d.To)
	extra := countAddresses(d.CC) + countAddresses(d.BCC)
	if extra > 0 {
		toSummary = fmt.Sprintf("%s (+%d Cc/Bcc)", toSummary, extra)
	}
	subject := strings.TrimSpace(d.Subject)
	if subject == "" {
		subject = "(no subject)"
	}
	meta := []string{
		m.confirmMetaRow("From", m.accountAddressLabel(), w),
		m.confirmMetaRow("To", toSummary, w),
		m.confirmMetaRow("Subject", subject, w),
	}
	if len(d.Attachments) > 0 {
		noun := "files"
		if len(d.Attachments) == 1 {
			noun = "file"
		}
		meta = append(meta, m.confirmMetaRow("Files", fmt.Sprintf("%d %s attached", len(d.Attachments), noun), w))
	}
	return confirmDialogSpec{
		title:   title,
		meta:    meta,
		warning: warning,
		options: []confirmOption{
			{title: sendTitle, detail: sendDetail, key: "Y"},
			{title: "Keep editing", detail: "Return to the composer without sending", key: "Esc"},
		},
		hints: []keyHint{{"↑/↓", "choose"}, {"Y/Enter", "confirm"}, {"Esc", "cancel"}},
	}
}

func countAddresses(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if list, err := mail.ParseAddressList(raw); err == nil {
		return len(list)
	}
	return 1
}

// confirmSendKey answers "Send?" and, when the provider's copy of the draft
// changed underneath, "Send your version as a new message?".
func (m *Model) confirmSendKey(key string) tea.Cmd {
	switch key {
	case "esc", "n", "N":
		m.confirm = confirmNone
		m.confirmChoice = 0
		return nil
	case "up", "k", "shift+tab", "down", "j", "tab":
		m.confirmChoice = (m.confirmChoice + 1) % 2
		return nil
	// Ctrl+Y covers Ctrl+X, Ctrl+Y typed without releasing Ctrl.
	case "y", "Y", "ctrl+y":
		return m.runConfirmSendOption(0)
	case "enter", " ":
		return m.runConfirmSendOption(m.confirmChoice)
	}
	return nil
}

func (m *Model) runConfirmSendOption(choice int) tea.Cmd {
	if choice != 0 {
		m.confirm = confirmNone
		m.confirmChoice = 0
		return nil
	}
	resolving := m.confirm == confirmSendConflict
	m.confirm = confirmNone
	m.confirmChoice = 0
	if resolving {
		// The local version becomes a new draft; the provider's copy
		// is left exactly as it is.
		if err := account.KeepDraftAsCopy(m.email, m.draftID); err != nil {
			m.setStatus("Cannot send: "+err.Error(), true)
			return nil
		}
	}
	cmd, err := m.queueSend()
	if errors.Is(err, mailbox.ErrDraftConflict) && !resolving {
		m.confirm = confirmSendConflict
		m.confirmChoice = 0
		return nil
	}
	if err != nil {
		m.setStatus("Cannot queue message: "+err.Error(), true)
		return nil
	}
	return cmd
}

// --- Mail: Move to Trash ---

func (m Model) confirmTrashSpec() confirmDialogSpec {
	w := min(56, max(36, m.width-10))
	if n := len(m.batchSelection); n > 0 {
		return confirmDialogSpec{
			title:    fmt.Sprintf("Move %d messages to Trash?", n),
			subtitle: "All selected messages will be moved to Trash.",
			options: []confirmOption{
				{title: fmt.Sprintf("Move %d to Trash", n), detail: "Move every selected message to Trash", key: "y", destructive: true},
				{title: "Cancel", detail: "Keep the selected messages where they are", key: "Esc"},
			},
			hints: []keyHint{{"↑/↓", "choose"}, {"y/Enter", "move"}, {"Esc", "cancel"}},
		}
	}
	var meta []string
	if item, ok := m.selected(); ok {
		from := oneLine(item.From)
		if from == "" {
			from = item.Address
		}
		subject := oneLine(item.Subject)
		if subject == "" {
			subject = "(no subject)"
		}
		meta = []string{
			m.confirmMetaRow("From", from, w),
			m.confirmMetaRow("Subject", subject, w),
		}
	}
	return confirmDialogSpec{
		title: "Move to Trash?",
		meta:  meta,
		options: []confirmOption{
			{title: "Move to Trash", detail: "Move this message to Trash", key: "y", destructive: true},
			{title: "Cancel", detail: "Keep this message where it is", key: "Esc"},
		},
		hints: []keyHint{{"↑/↓", "choose"}, {"y/Enter", "move"}, {"Esc", "cancel"}},
	}
}

func (m *Model) confirmTrashKey(key string) tea.Cmd {
	switch key {
	case "esc", "n", "N":
		m.confirm = confirmNone
		m.confirmChoice = 0
	case "up", "k", "shift+tab", "down", "j", "tab":
		m.confirmChoice = (m.confirmChoice + 1) % 2
	case "y", "Y":
		return m.runConfirmTrashOption(0)
	case "enter", " ":
		return m.runConfirmTrashOption(m.confirmChoice)
	}
	return nil
}

func (m *Model) runConfirmTrashOption(choice int) tea.Cmd {
	m.confirm = confirmNone
	m.confirmChoice = 0
	if choice == 0 {
		return m.move(mailbox.FolderTrash)
	}
	return nil
}

// --- Mail: Quit with pending sends ---

func (m Model) pendingOutboxCount() (queued, sending int) {
	count := func(outbox map[string]account.DraftRecord) {
		for _, r := range outbox {
			switch r.State {
			case account.DraftStateQueued:
				queued++
			case account.DraftStateSending:
				sending++
			}
		}
	}
	count(m.outbox)
	for key, view := range m.accountViews {
		if view == nil || strings.EqualFold(key, m.email) {
			continue
		}
		count(view.outbox)
	}
	return queued, sending
}

// requestQuit quits immediately unless sends are still queued or transmitting,
// in which case it asks the user via a modal popup.
func (m *Model) requestQuit() tea.Cmd {
	queued, sending := m.pendingOutboxCount()
	if queued+sending == 0 {
		return m.quit()
	}
	m.confirm = confirmQuit
	m.confirmChoice = 0
	return nil
}

func (m Model) confirmQuitSpec() confirmDialogSpec {
	queued, sending := m.pendingOutboxCount()
	total := queued + sending
	noun := "messages are"
	if total == 1 {
		noun = "message is"
	}
	warning := fmt.Sprintf("%d %s still queued or sending.", total, noun)
	options := []confirmOption{
		{title: "Stay in Poste", detail: "Keep Poste open while pending sends finish", key: "Esc"},
	}
	if queued > 0 {
		options = append(options, confirmOption{
			title:  "Send now & stay",
			detail: "Skip the undo timer and send queued mail immediately",
			key:    "s",
		})
	}
	options = append(options, confirmOption{
		title:       "Quit anyway",
		detail:      "Close Poste now · queued sends pause for review on next launch",
		key:         "q",
		destructive: true,
	})
	return confirmDialogSpec{
		title:    "Pending sends in outbox",
		subtitle: "Quitting now pauses queued sends until you review them next time.",
		warning:  warning,
		options:  options,
		hints:    []keyHint{{"↑/↓", "choose"}, {"Enter", "confirm"}, {"q", "quit"}, {"Esc", "stay"}},
	}
}

func (m *Model) confirmQuitKey(key string) tea.Cmd {
	options := m.confirmQuitSpec().options
	count := len(options)
	switch key {
	case "esc", "n", "N":
		m.confirm = confirmNone
		m.confirmChoice = 0
		return nil
	case "up", "k", "shift+tab":
		m.confirmChoice = (m.confirmChoice - 1 + count) % count
		return nil
	case "down", "j", "tab":
		m.confirmChoice = (m.confirmChoice + 1) % count
		return nil
	case "s", "S":
		if queued, _ := m.pendingOutboxCount(); queued > 0 {
			return m.runConfirmQuitOption(1)
		}
		return nil
	case "q", "Q", "ctrl+c":
		return m.runConfirmQuitOption(count - 1)
	case "enter", " ":
		return m.runConfirmQuitOption(m.confirmChoice)
	}
	return nil
}

func (m *Model) runConfirmQuitOption(choice int) tea.Cmd {
	queued, _ := m.pendingOutboxCount()
	hasSendNow := queued > 0
	m.confirm = confirmNone
	m.confirmChoice = 0
	if choice == 0 {
		return nil
	}
	if hasSendNow && choice == 1 {
		return m.sendPendingNow()
	}
	return m.quit()
}

// --- Shared mouse & rendering dispatch for modal confirmations ---

func (m Model) hasConfirmPopup() bool {
	switch m.confirm {
	case confirmDraft, confirmSend, confirmSendConflict:
		return m.mode == modeCompose
	case confirmTrash, confirmQuit:
		return m.mode == modeMail
	}
	return false
}

func (m Model) confirmPopup(base string) (string, zones) {
	switch m.confirm {
	case confirmDraft:
		return m.renderConfirmPopup(base, m.composeCloseSpec())
	case confirmSend, confirmSendConflict:
		return m.renderConfirmPopup(base, m.confirmSendSpec())
	case confirmTrash:
		return m.renderConfirmPopup(base, m.confirmTrashSpec())
	case confirmQuit:
		return m.renderConfirmPopup(base, m.confirmQuitSpec())
	}
	return base, nil
}

func (m *Model) confirmMouse(v mouseMsg, t target) tea.Cmd {
	var count int
	switch m.confirm {
	case confirmDraft:
		count = len(m.composeCloseSpec().options)
	case confirmSend, confirmSendConflict:
		count = 2
	case confirmTrash:
		count = 2
	case confirmQuit:
		count = len(m.confirmQuitSpec().options)
	default:
		return nil
	}
	switch {
	case v.Button == tea.MouseWheelDown:
		m.confirmChoice = (m.confirmChoice + 1) % count
	case v.Button == tea.MouseWheelUp:
		m.confirmChoice = (m.confirmChoice - 1 + count) % count
	case v.Button == tea.MouseLeft && t.kind == "confirmOption":
		if t.index >= 0 && t.index < count {
			m.confirmChoice = t.index
			switch m.confirm {
			case confirmDraft:
				return m.runComposeCloseOption(t.index)
			case confirmSend, confirmSendConflict:
				return m.runConfirmSendOption(t.index)
			case confirmTrash:
				return m.runConfirmTrashOption(t.index)
			case confirmQuit:
				return m.runConfirmQuitOption(t.index)
			}
		}
	case v.Button == tea.MouseLeft && t.kind != "confirmBox":
		m.confirm = confirmNone
		m.confirmChoice = 0
	}
	return nil
}
