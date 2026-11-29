package ui

import (
	"errors"
	"strings"

	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// Tab order of the composer's fields, as composeField values: To, Cc, Bcc,
// Subject, body.
var composeTabOrder = []int{0, 3, 4, 1, 2}

func (m *Model) resizeCompose() {
	w := max(20, min(88, m.width-12))
	for i := range m.compose {
		m.compose[i].SetWidth(w - 12)
	}
	m.body.SetWidth(w - 4)
	m.body.SetHeight(m.composeBodyHeight(m.composeBottom(w - 4)))
	m.vimScroll()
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
	m.replyID = d.InReplyTo
	m.replyQuote, m.replyQuoteFrom = "", ""
	m.draftReplyTo = d.ReplyTo
	m.vim = composerVim{}
	m.misspelled = nil
	m.composeContacts = m.buildRecipientChoices()
	m.composeChoices = nil
	m.composeChoice = 0
	m.focusCompose(0)
	m.resizeCompose()
	m.setStatus("Autosaves locally", false)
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
	if !hadOriginal && oldDraftID != "" {
		_ = m.draftStoreFor(oldEmail).delete(oldDraftID)
	}
	if oldSig != "" && strings.HasSuffix(draft.Body, oldSig) {
		draft.Body = strings.TrimSuffix(draft.Body, oldSig) + m.signature()
	} else if draft.Body == "" && m.signature() != "" {
		draft.Body = m.signature()
	}
	m.openDraft(draft)
	m.replyQuote, m.replyQuoteFrom = replyQuote, replyQuoteFrom
	m.focusCompose(prevField)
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
		return nil
	case "ctrl+s":
		return m.saveDraft()
	case "ctrl+x", "ctrl+enter", "shift+enter", "alt+enter":
		if err := mailbox.ValidateDraft(m.service, m.mailAddress(), m.draft()); err != nil {
			m.setStatus(err.Error(), true)
			return nil
		}
		m.confirm = confirmSend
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

// confirmSendKey answers "Send?" and, when the provider's copy of the draft
// changed underneath, "Send your version as a new message?".
func (m *Model) confirmSendKey(key string) tea.Cmd {
	if key == "esc" || strings.EqualFold(key, "n") {
		m.confirm = confirmNone
		return nil
	}
	// Ctrl+Y covers Ctrl+X, Ctrl+Y typed without releasing Ctrl.
	if !strings.EqualFold(key, "y") && key != "ctrl+y" && key != "enter" {
		return nil
	}
	resolving := m.confirm == confirmSendConflict
	m.confirm = confirmNone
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
		return nil
	}
	if err != nil {
		m.setStatus("Cannot queue message: "+err.Error(), true)
		return nil
	}
	return cmd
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

// confirmCloseKey answers "Save or discard?" when leaving the composer.
func (m *Model) confirmCloseKey(key string) tea.Cmd {
	switch key {
	case "esc":
		m.confirm = confirmNone
	case "d", "D", "ctrl+d":
		if err := m.discardDraft(); err != nil {
			m.setStatus(err.Error(), true)
			return nil
		}
		m.confirm = confirmNone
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
	case "s", "enter":
		return m.saveDraft()
	}
	return nil
}

func (m *Model) cycleComposeField(step int) {
	at := 0
	for i, field := range composeTabOrder {
		if field == m.composeField {
			at = i
		}
	}
	count := len(composeTabOrder)
	m.focusCompose(composeTabOrder[(at+step+count)%count])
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
}

func (m Model) composeView() string {
	view, _ := m.composeScreen()
	return view
}

// composeScreen is the composer and the terminal cursor of its focused field.
func (m Model) composeScreen() (string, zones) {
	styles := themeStyles()
	w := min(88, m.width-12)
	title := "New message"
	if m.replyID != "" {
		title = "Reply"
	}
	bottom := m.composeBottom(w - 4)
	m.body.SetHeight(m.composeBodyHeight(bottom))
	bodyGap := "\n\n"
	if m.height < 22 {
		bodyGap = "\n"
	}
	// Cursors are recorded in the card's text: header fields follow their
	// 8-cell labels on rows 3 to 6, and the body starts below the rule.
	var cursors zones
	field := func(row, index int, address bool) string {
		view, cursor := m.composeInputView(index, address)
		if address {
			view = m.markAddresses(view, m.compose[index].Value(), m.composeInputIndex() == index && m.composeField != 2)
		}
		cursors.cursor(cursor, 8, row)
		return view
	}
	fromValue := styles.normal.Render(m.privateText(m.mailAddress()))
	if len(m.identities) > 1 {
		fromLabel := styles.normal.Render(m.privateText(m.accountAddressLabel())) + styles.accent.Render(" ▾")
		switchHint := styles.quiet.Render("^A switch")
		gap := strings.Repeat(" ", max(2, w-4-8-lipgloss.Width(fromLabel)-lipgloss.Width(switchHint)))
		fromValue = fromLabel + gap + switchHint
		cursors.add("composeFrom", 0, 2, w-4, 1, zButton)
	}
	bodyView, bodyCursor := m.bodyViewAndCursor()
	suggestionStart := 6 + strings.Count(bodyGap, "\n") + 1
	suggestions := m.composeSuggestionsView(w-4, suggestionStart, &cursors)
	text := wordmark() + styles.quiet.Render("  /  "+title) + "\n\n" +
		styles.quiet.Render("From    ") + fromValue + "\n" +
		styles.quiet.Render("To      ") + field(3, 0, true) + "\n" +
		styles.quiet.Render("Cc      ") + field(4, 2, true) + "\n" +
		styles.quiet.Render("Bcc     ") + field(5, 3, true) + "\n" +
		styles.quiet.Render("Subject ") + field(6, 1, false) + bodyGap +
		styles.quiet.Render(strings.Repeat("─", w-4)) + "\n" +
		suggestions +
		bodyView + "\n"
	// The Files row, first in bottom, opens the attachments list; the
	// Quote row under it on a reply puts the original in or takes it out.
	cursors.add("composeFiles", 0, strings.Count(text, "\n"), w-4, 1, zButton)
	if m.replyQuote != "" {
		cursors.add("composeQuote", 0, strings.Count(text, "\n")+1, w-4, 1, zButton)
	}
	text += bottom
	cursors.cursor(bodyCursor, 0, suggestionStart+m.composeSuggestionRows())
	card := lipgloss.NewStyle().Width(w+2).Padding(m.composePadding(), 2).Border(lipgloss.RoundedBorder()).BorderForeground(styles.line).Render(text)
	var all zones
	all.place((m.width-lipgloss.Width(card))/2+3, (m.height-1-lipgloss.Height(card))/2+1+m.composePadding(), cursors)
	return lipgloss.Place(m.width, m.height-1, lipgloss.Center, lipgloss.Center, card) + "\n" + styles.quiet.Render(m.composeMode()), all
}
