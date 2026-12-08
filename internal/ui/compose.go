package ui

import (
	"fmt"
	"strings"

	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// Tab order of the composer's fields, as composeField values: To, Cc, Bcc,
// Subject, body. Cc and Bcc are skipped while their rows are hidden.
var composeTabOrder = []int{0, 3, 4, 1, 2}

// composeCopiesKey waits at the end of the To row while Cc and Bcc are hidden.
const composeCopiesKey = "Alt+C Cc/Bcc"

func (m *Model) resizeCompose() {
	w := max(20, min(88, m.width-12))
	for i := range m.compose {
		m.compose[i].SetWidth(w - 12)
	}
	if !m.composeCopiesShown() {
		// To makes room for the Cc/Bcc key, two cells clear of it.
		m.compose[0].SetWidth(max(1, w-12-lipgloss.Width(composeCopiesKey)-3))
	}
	m.body.SetWidth(w - 4)
	m.body.SetHeight(m.composeBodyHeight(m.composeBottom(w - 4)))
	m.vimScroll()
}

// composeCopiesShown reports whether the Cc and Bcc rows show: once asked
// for, or while either has an address.
func (m Model) composeCopiesShown() bool {
	return m.composeCopies || m.compose[2].Value() != "" || m.compose[3].Value() != ""
}

// showComposeCopies brings in the Cc and Bcc rows and moves to Cc.
func (m *Model) showComposeCopies() tea.Cmd {
	m.focusCompose(3)
	return textinput.Blink
}

func (m *Model) openDraft(d mailbox.Draft) {
	m.mode = modeCompose
	m.draftID = account.NewDraftID()
	m.draftBaseGeneration = 0
	m.draftFiles = append([]mailbox.Attachment(nil), d.Attachments...)
	m.draftOriginal = nil
	m.compose[0].SetValue(d.To)
	m.compose[1].SetValue(d.Subject)
	m.compose[2].SetValue(d.CC)
	m.compose[3].SetValue(d.BCC)
	m.body.SetValue(d.Body)
	if sig := m.signature(); (sig != "" && d.Body == sig) || strings.HasPrefix(d.Body, "\n\n--") {
		m.body.MoveToBegin()
	}
	m.replyID = d.InReplyTo
	m.replyQuote, m.replyQuoteFrom = "", ""
	m.draftReplyTo = d.ReplyTo
	m.vim = composerVim{}
	m.misspelled = nil
	m.composeContacts = m.buildRecipientChoices()
	m.composeChoices = nil
	m.composeChoice = 0
	m.composeCopies = d.CC != "" || d.BCC != ""
	m.focusCompose(0)
	m.resizeCompose()
	m.setStatus("", false)
}

// switchComposeSender moves the message being composed to another logged-in
// account so the user can change From without losing recipients, text, or files.
func (m *Model) switchComposeSender(targetKey string) tea.Cmd {
	if strings.EqualFold(targetKey, m.email) {
		m.menu = overlay{}
		return nil
	}
	if m.busy && !m.restoring {
		m.setStatus("Wait for the current operation to finish", true)
		return nil
	}
	draft := m.draft()
	replyQuote, replyQuoteFrom := m.replyQuote, m.replyQuoteFrom
	oldSig := m.signature()
	prevField := m.composeField
	oldEmail, oldDraftID := m.email, m.draftID
	hadOriginal := m.draftOriginal != nil
	origDraft := m.draftOriginal
	// Leave the old account's cached snapshot in mail view so switching back
	// later does not show a duplicate copy of this moved draft.
	m.clearComposeBuffers()
	m.body.SetValue("")
	m.mode = modeMail
	m.menu = overlay{}

	switchCmd := m.switchAccount(targetKey)
	if !strings.EqualFold(m.email, targetKey) {
		errStatus, isErr := m.status, m.failure
		m.openDraft(draft)
		m.draftID = oldDraftID
		m.draftOriginal = origDraft
		m.replyQuote, m.replyQuoteFrom = replyQuote, replyQuoteFrom
		m.focusCompose(prevField)
		m.status, m.failure = errStatus, isErr
		return nil
	}
	if oldSig != "" && strings.HasSuffix(draft.Body, oldSig) {
		draft.Body = strings.TrimSuffix(draft.Body, oldSig) + m.signature()
	} else if draft.Body == "" && m.signature() != "" {
		draft.Body = m.signature()
	}
	m.openDraft(draft)
	m.busy = false
	m.replyQuote, m.replyQuoteFrom = replyQuote, replyQuoteFrom
	m.focusCompose(prevField)
	if err := m.persistDraft(account.DraftStateDraft); err == nil && !hadOriginal && oldDraftID != "" {
		_ = m.draftStoreFor(oldEmail).delete(oldDraftID)
	}
	m.setStatus("Sending from "+m.accountAddressLabel(), false)
	return tea.Batch(switchCmd, textarea.Blink, m.autosaveTimer())
}

func (m *Model) startCompose(reply bool) tea.Cmd {
	switchCmd := m.leaveUnifiedForCompose(reply)
	if !reply && !m.demo {
		r, _ := account.Accounts()
		if r.Default != "" && !strings.EqualFold(r.Default, m.email) {
			switchCmd = m.switchAccount(r.Default)
		}
	}
	d := mailbox.Draft{}
	d.Body = m.signature()
	quote, quoteFrom := "", ""
	if reply {
		item, ok := m.selected()
		if m.thread.open {
			l := m.visibleLetter()
			if l == nil {
				return nil
			}
			item, ok = l.Message, true
		}
		if !ok {
			return nil
		}
		d.To = item.ReplyTo
		if d.To == "" {
			d.To = item.Address
		}
		if strings.EqualFold(item.Address, m.mailAddress()) && item.To != "" {
			d.To = item.To
		}
		d.Subject = item.Subject
		if !strings.HasPrefix(strings.ToLower(d.Subject), "re:") {
			d.Subject = "Re: " + d.Subject
		}
		d.InReplyTo = item.MessageID
		if l := m.visibleLetter(); l != nil && l.MessageID == item.MessageID && l.UID == item.UID {
			quote = m.quoteLetter(l)
			from := oneLine(l.From)
			if from == "" {
				from = m.privateText(l.Address)
			}
			quoteFrom = from + " · " + l.Date.Local().Format("Mon 2 Jan 15:04")
		}
	}
	m.openDraft(d)
	if reply {
		m.replyQuote, m.replyQuoteFrom = quote, quoteFrom
		m.compose[0].Blur()
		m.composeField = 2
		m.body.Focus()
	}
	return tea.Batch(switchCmd, textarea.Blink, m.autosaveTimer())
}

func (m Model) draft() mailbox.Draft {
	return mailbox.Draft{
		To:          m.compose[0].Value(),
		Subject:     m.compose[1].Value(),
		CC:          m.compose[2].Value(),
		BCC:         m.compose[3].Value(),
		Body:        m.body.Value(),
		InReplyTo:   m.replyID,
		ReplyTo:     m.draftReplyTo,
		Attachments: append([]mailbox.Attachment(nil), m.draftFiles...),
	}
}

// composeKey handles a key in the composer: an open question takes it first,
// then Vim bindings when enabled, then the composer's own shortcuts, and
// finally the focused field.
func (m *Model) composeKey(k tea.KeyPressMsg) tea.Cmd {
	key := k.String()
	// Account restoration may still be running behind the composer. Closing
	// and its save/discard answers only touch local state, not that network job.
	if m.busy && key != "ctrl+c" && m.confirm != confirmDraft {
		return nil
	}
	switch m.confirm {
	case confirmSend, confirmSendConflict:
		return m.confirmSendKey(key)
	case confirmDraft:
		return m.confirmCloseKey(key)
	}
	switch key {
	case "alt+e":
		return m.openEditor()
	case "alt+q":
		return m.toggleQuote()
	case "alt+c":
		return m.showComposeCopies()
	}
	if m.isRecipientField() && len(m.composeChoices) > 0 && (!m.prefs.VimBindings || !m.vim.normal) {
		switch key {
		case "down":
			m.composeChoice = (m.composeChoice + 1) % len(m.composeChoices)
			return nil
		case "up":
			m.composeChoice = (m.composeChoice + len(m.composeChoices) - 1) % len(m.composeChoices)
			return nil
		case "tab", "enter":
			if m.acceptComposeCompletion() {
				return tea.Batch(textinput.Blink, m.autosaveTimer())
			}
		case "esc":
			m.composeChoices = nil
			m.composeChoice = 0
			return nil
		}
	}
	if m.prefs.VimBindings {
		if cmd, handled := m.vimKey(k); handled {
			return cmd
		}
	}
	switch key {
	case "esc", "ctrl+c":
		m.confirm = confirmDraft
		m.confirmChoice = 0
		return nil
	case "ctrl+s":
		return m.saveDraft()
	case "ctrl+x", "ctrl+enter", "shift+enter", "alt+enter":
		if err := mailbox.ValidateDraft(m.service, m.mailAddress(), m.draft()); err != nil {
			m.setStatus(err.Error(), true)
			return nil
		}
		m.confirm = confirmSend
		m.confirmChoice = 0
		return nil
	case "ctrl+a":
		if err := m.persistDraft(account.DraftStateDraft); err != nil {
			m.setStatus(err.Error(), true)
			return nil
		}
		m.openMenu(menuAccounts)
		return nil
	case "ctrl+o":
		m.openFilePicker()
		return nil
	case "ctrl+d":
		m.openMenu(menuComposeFiles)
		return nil
	case "ctrl+n":
		m.openMenu(menuRecipients)
		return nil
	case "ctrl+i":
		// Terminals that report keys in full tell Ctrl+I from Tab: Tab
		// still moves on, and Ctrl+I indents the line in the message.
		if m.composeField == 2 {
			m.body.InsertString("    ")
			return nil
		}
		m.cycleComposeField(1)
		return textinput.Blink
	case "tab":
		m.cycleComposeField(1)
		return textinput.Blink
	case "shift+tab":
		m.cycleComposeField(-1)
		return textinput.Blink
	}
	return m.updateComposeField(k)
}

// clearComposeBuffers releases heavy compose buffers (attachments, original
// draft copy, reply quote, spellcheck map, and Vim undo history) once the
// composer is no longer active.
func (m *Model) clearComposeBuffers() {
	m.draftFiles = nil
	m.draftOriginal = nil
	m.replyQuote = ""
	m.replyQuoteFrom = ""
	m.misspelled = nil
	m.composeContacts = nil
	m.composeChoices = nil
	m.composeChoice = 0
	clear(m.vim.undo[:])
	clear(m.vim.redo[:])
	m.draftRecords = nil
}

func (m *Model) cycleComposeField(step int) {
	order := composeTabOrder
	if !m.composeCopiesShown() {
		order = []int{0, 1, 2}
	}
	at := 0
	for i, field := range order {
		if field == m.composeField {
			at = i
		}
	}
	count := len(order)
	m.focusCompose(order[(at+step+count)%count])
}

// updateComposeField passes a message to the focused composer field.
func (m *Model) updateComposeField(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	if m.composeField == 2 {
		m.body, cmd = m.body.Update(msg)
	} else {
		index := m.composeInputIndex()
		m.compose[index], cmd = m.compose[index].Update(msg)
		if m.isRecipientField() {
			m.refreshComposeCompletions()
		}
	}
	return cmd
}

func (m *Model) saveDraft() tea.Cmd {
	if err := m.persistDraft(account.DraftStateDraft); err != nil {
		m.setStatus("Could not save draft: "+err.Error(), true)
		return nil
	}
	draftID := m.draftID
	m.clearComposeBuffers()
	m.setStatus("", false)
	m.confirm = confirmNone
	m.mode = modeMail
	m.toast("Draft saved · d resumes it", toastDone)
	return m.syncDraftCmd(draftID)
}

// composeInputIndex maps the focused field to its text input: the body sits
// between Subject and Cc in field order but is not one of the inputs.
func (m Model) composeInputIndex() int {
	if m.composeField >= 3 {
		return m.composeField - 1
	}
	return m.composeField
}

func (m *Model) focusCompose(field int) {
	for i := range m.compose {
		m.compose[i].Blur()
	}
	m.body.Blur()
	m.composeField = field
	m.composeChoices = nil
	m.composeChoice = 0
	if field == 2 {
		m.body.Focus()
	} else {
		m.compose[m.composeInputIndex()].Focus()
	}
	if (field == 3 || field == 4) && !m.composeCopiesShown() {
		m.composeCopies = true
		m.resizeCompose()
	}
}

func (m Model) composeView() string {
	view, _ := m.composeScreen()
	return view
}

// composeScreen is the composer and the terminal cursor of its focused field.
func (m Model) composeScreen() (string, zones) {
	styles := themeStyles()
	w := min(88, m.width-12)
	inner := w - 4
	title := "New message"
	if m.replyID != "" {
		title = "Reply"
	}
	bottom, bottomZones := m.composeBottomZones(inner)
	m.body.SetHeight(m.composeBodyHeight(bottom))
	// Cursors and zones are recorded in the card's text, row by row; header
	// fields follow their 8-cell labels, and the body starts below the rule.
	var cursors zones
	rows := []string{wordmark() + styles.quiet.Render("  /  "+title), ""}
	fromValue := styles.normal.Render(m.privateText(m.mailAddress()))
	if len(m.identities) > 1 {
		fromLabel := styles.normal.Render(m.privateText(m.accountAddressLabel())) + styles.accent.Render(" ▾")
		switchHint := styles.quiet.Render("^A switch")
		gap := strings.Repeat(" ", max(2, inner-8-lipgloss.Width(fromLabel)-lipgloss.Width(switchHint)))
		fromValue = fromLabel + gap + switchHint
		cursors.add("composeFrom", 0, len(rows), inner, 1, zButton)
	}
	rows = append(rows, styles.quiet.Render("From    ")+fromValue)
	field := func(label string, field, index int, address bool) {
		view, cursor := m.composeInputView(index, address)
		if address {
			view = m.markAddresses(view, m.compose[index].Value(), m.composeInputIndex() == index && m.composeField != 2)
		}
		style := styles.quiet
		if m.composeField == field {
			style = styles.accent
		}
		cursors.cursor(cursor, 8, len(rows))
		rows = append(rows, style.Render(fmt.Sprintf("%-8s", label))+view)
	}
	field("To", 0, 0, true)
	if m.composeCopiesShown() {
		field("Cc", 3, 2, true)
		field("Bcc", 4, 3, true)
	} else {
		// Cc and Bcc wait at the end of the To row until they are wanted.
		key := styles.quiet.Render(composeCopiesKey)
		x, to := inner-lipgloss.Width(key), len(rows)-1
		rows[to] = ansi.Truncate(rows[to], x-2, "")
		rows[to] += strings.Repeat(" ", max(2, x-lipgloss.Width(rows[to]))) + key
		cursors.add("composeCopies", x, to, lipgloss.Width(key), 1, zButton)
	}
	field("Subject", 1, 1, false)
	if m.height >= 22 {
		rows = append(rows, "")
	}
	rows = append(rows, lipgloss.NewStyle().Foreground(styles.line).Render(strings.Repeat("─", inner)))
	suggestions := m.composeSuggestionsView(inner, len(rows), &cursors)
	bodyView, bodyCursor := m.bodyViewAndCursor()
	cursors.cursor(bodyCursor, 0, len(rows)+m.composeSuggestionRows())
	text := strings.Join(rows, "\n") + "\n" + suggestions + bodyView + "\n"
	cursors.place(0, strings.Count(text, "\n"), bottomZones)
	text += bottom
	card := lipgloss.NewStyle().Width(w+2).Padding(m.composePadding(), 2).Border(lipgloss.RoundedBorder()).BorderForeground(styles.line).Render(text)
	var all zones
	all.place((m.width-lipgloss.Width(card))/2+3, (m.height-1-lipgloss.Height(card))/2+1+m.composePadding(), cursors)
	base := lipgloss.Place(m.width, m.height-1, lipgloss.Center, lipgloss.Center, card) + "\n" + styles.quiet.Render(m.composeMode())
	if m.themePicker {
		return m.themePopup(base)
	}
	if m.hasConfirmPopup() {
		return m.confirmPopup(base)
	}
	return base, all
}
