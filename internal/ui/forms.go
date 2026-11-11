package ui

import (
	"errors"
	"fmt"
	"net/mail"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/account"
	"poste/internal/mailbox"
)

func (m Model) setupKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	if k.String() == "esc" || k.String() == "ctrl+c" {
		if m.cancelMicrosoft != nil {
			m.cancelMicrosoft()
			m.cancelMicrosoft = nil
			m.microsoftAttempt++
			m.microsoftLogin = nil
			m.busy = false
			m.setStatus("Sign-in cancelled", false)
			if k.String() == "esc" {
				return m, nil
			}
		}
	}
	if k.String() == "esc" && m.returnAccount != "" {
		m.busy = false
		return m.with(m.switchAccount(m.returnAccount))
	}
	if k.String() == "ctrl+c" || k.String() == "esc" {
		return m, tea.Quit
	}
	if m.busy {
		if m.microsoftLogin != nil && k.String() == "ctrl+o" {
			return m, openMicrosoftSignIn
		}
		return m, nil
	}
	if k.String() == "ctrl+p" {
		m.microsoftSetup = !m.microsoftSetup
		m.setStatus("", false)
		return m, nil
	}
	if m.microsoftSetup {
		switch k.String() {
		case "enter":
			return m.with(m.startMicrosoft())
		case "ctrl+r":
			m.remember = !m.remember
		}
		return m, nil
	}
	switch k.String() {
	case "ctrl+o":
		return m, func() tea.Msg {
			_ = exec.Command("xdg-open", "https://myaccount.google.com/apppasswords").Run()
			return nil
		}
	case "ctrl+r":
		m.remember = !m.remember
		return m, nil
	case "tab", "shift+tab":
		m.inputs[m.field].Blur()
		m.field = 1 - m.field
		m.inputs[m.field].Focus()
		return m, textinput.Blink
	case "enter":
		if m.field == 0 {
			m.inputs[0].Blur()
			m.field = 1
			m.inputs[1].Focus()
			return m, textinput.Blink
		}
		email := strings.TrimSpace(m.inputs[0].Value())
		a, err := mail.ParseAddress(email)
		if err != nil || a.Address != email {
			m.setStatus("Enter your full Gmail or Google Workspace email address", true)
			return m, nil
		}
		password := account.NormalizePassword(m.inputs[1].Value())
		if len(password) != 16 {
			m.setStatus("Paste the 16-letter app password from Google. Spaces are okay.", true)
			return m, nil
		}
		m.busy = true
		m.setStatus("Connecting securely to Gmail…", false)
		remember := m.remember
		return m, func() tea.Msg {
			g := &mailbox.Gmail{Email: email, Password: password}
			f, e := g.Folders()
			if e != nil {
				return connected{email: email, err: e}
			}
			notice := ""
			if remember {
				if err := account.Save(account.Config{Email: email}, password); err != nil {
					notice = err.Error()
				}
			}
			return connected{service: g, email: email, folders: f, notice: notice}
		}
	}
	var cmd tea.Cmd
	m.inputs[m.field], cmd = m.inputs[m.field].Update(k)
	return m, cmd
}
func (m *Model) resizeCompose() {
	w := max(20, min(88, m.width-12))
	for i := range m.compose {
		m.compose[i].Width = w - 12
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
	m.compose[2].SetValue(d.CC)
	m.compose[3].SetValue(d.BCC)
	m.resumedDraft = false
	m.draftOriginal = nil
	m.compose[0].SetValue(d.To)
	m.compose[1].SetValue(d.Subject)
	m.body.SetValue(d.Body)
	m.replyID = d.InReplyTo
	m.draftReplyTo = d.ReplyTo
	m.vim = composerVim{}
	m.focusCompose(0)
	m.resizeCompose()
	m.setStatus("Autosaves locally", false)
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
	}
	m.openDraft(d)
	if reply {
		m.compose[0].Blur()
		m.composeField = 2
		m.body.Focus()
	}
	return tea.Batch(switchCmd, textarea.Blink, m.autosaveTimer())
}
func (m Model) draft() mailbox.Draft {
	return mailbox.Draft{To: m.compose[0].Value(), Subject: m.compose[1].Value(), Body: m.body.Value(), InReplyTo: m.replyID, ReplyTo: m.draftReplyTo, CC: m.compose[2].Value(), BCC: m.compose[3].Value(), Attachments: append([]mailbox.Attachment(nil), m.draftFiles...)}
}
func (m Model) composeKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := k.String()
	// Account restoration may still be running behind the composer. Closing
	// and its save/discard answers only touch local state, not that network job.
	if m.busy && key != "ctrl+c" && m.confirm != confirmDraft {
		return m, nil
	}
	if m.confirm == confirmSend || m.confirm == confirmSendConflict {
		if key == "esc" || strings.EqualFold(key, "n") {
			m.confirm = confirmNone
			return m, nil
		}
		// Ctrl+Y covers Ctrl+X, Ctrl+Y typed without releasing Ctrl.
		if strings.EqualFold(key, "y") || key == "ctrl+y" || key == "enter" {
			resolving := m.confirm == confirmSendConflict
			m.confirm = confirmNone
			if resolving {
				// The local version becomes a new draft; the provider's copy
				// is left exactly as it is.
				if err := account.KeepDraftAsCopy(m.email, m.draftID); err != nil {
					m.setStatus("Cannot send: "+err.Error(), true)
					return m, nil
				}
			}
			cmd, err := m.queueSend()
			if errors.Is(err, mailbox.ErrDraftConflict) && !resolving {
				m.confirm = confirmSendConflict
				return m, nil
			}
			if err != nil {
				m.setStatus("Cannot queue message: "+err.Error(), true)
				return m, nil
			}
			return m.with(cmd)
		}
		return m, nil
	}
	if m.confirm == confirmDraft {
		switch key {
		case "esc":
			m.confirm = confirmNone
			return m, nil
		case "d", "D", "ctrl+d":
			if err := m.discardDraft(); err != nil {
				m.setStatus(err.Error(), true)
				return m, nil
			}
			m.confirm = confirmNone
			m.mode = modeMail
			if m.draftOriginal != nil {
				m.setStatus("Changes discarded · draft kept as it was", false)
			} else {
				m.setStatus("Unsaved changes discarded", false)
			}
			return m, m.syncDraftCmd(m.draftID)
		case "s", "enter":
			return m.with(m.saveDraft())
		}
		return m, nil
	}
	if m.prefs.VimBindings {
		if cmd, handled := m.vimKey(k); handled {
			return m, cmd
		}
	}
	switch key {
	case "esc", "ctrl+c":
		m.confirm = confirmDraft
		return m, nil
	case "ctrl+s":
		return m.with(m.saveDraft())
	case "ctrl+x", "ctrl+enter", "alt+enter":
		if err := mailbox.ValidateDraft(m.service, m.mailAddress(), m.draft()); err != nil {
			m.setStatus(err.Error(), true)
			return m, nil
		}
		m.confirm = confirmSend
		return m, nil
	case "ctrl+a":
		if err := m.persistDraft("draft"); err != nil {
			m.setStatus(err.Error(), true)
			return m, nil
		}
		m.openMenu("accounts")
		return m, nil
	case "ctrl+o":
		m.openFilePicker()
		return m, nil
	case "ctrl+d":
		m.openMenu("composefiles")
		return m, nil
	case "ctrl+n":
		m.openMenu("recipients")
		return m, nil
	case "tab", "shift+tab":
		order := []int{0, 3, 4, 1, 2}
		at := 0
		for i, f := range order {
			if f == m.composeField {
				at = i
			}
		}
		delta := 1
		if key == "shift+tab" {
			delta = 4
		}
		m.focusCompose(order[(at+delta)%5])
		return m, textinput.Blink
	}
	return m, m.updateComposeField(k)
}

// updateComposeField types a key into the focused composer field.
func (m *Model) updateComposeField(k tea.KeyMsg) tea.Cmd {
	var cmd tea.Cmd
	if m.composeField == 2 {
		m.body, cmd = m.body.Update(k)
	} else {
		index := m.composeInputIndex()
		m.compose[index], cmd = m.compose[index].Update(k)
	}
	return cmd
}
func (m *Model) saveDraft() tea.Cmd {
	if err := m.persistDraft("draft"); err != nil {
		m.setStatus("Could not save draft: "+err.Error(), true)
		return nil
	}
	m.setStatus("Draft saved locally · d to resume", false)
	m.confirm = confirmNone
	m.mode = modeMail
	return m.syncDraftCmd(m.draftID)
}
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
	if field == 2 {
		m.body.Focus()
	} else {
		m.compose[m.composeInputIndex()].Focus()
	}
}

type savedAttachments struct {
	count int
	path  string
	err   error
}

func saveAttachments(attachments []mailbox.Attachment) savedAttachments {
	home, err := os.UserHomeDir()
	if err != nil {
		return savedAttachments{err: err}
	}
	root := filepath.Join(home, "Downloads", "poste")
	if err = os.MkdirAll(root, 0700); err != nil {
		return savedAttachments{err: err}
	}
	dir, err := os.MkdirTemp(root, "mail-")
	if err != nil {
		return savedAttachments{err: err}
	}
	result := savedAttachments{path: dir}
	for i, a := range attachments {
		name := filepath.Base(strings.ReplaceAll(a.Name, "\\", "/"))
		name = oneLine(name)
		if name == "." || name == "" || name == "/" {
			name = "attachment"
		}
		if len(name) > 150 {
			name = "attachment"
		}
		name = fmt.Sprintf("%02d-%s", i+1, name)
		f, e := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if e != nil {
			result.err = e
			return result
		}
		_, e = f.Write(a.Data)
		closeErr := f.Close()
		if e != nil {
			result.err = e
			return result
		}
		if closeErr != nil {
			result.err = closeErr
			return result
		}
		result.count++
	}
	return result
}
