package ui

import (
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
	if k.String() == "ctrl+c" || k.String() == "esc" {
		return m, tea.Quit
	}
	if m.busy {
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
	m.body.SetHeight(max(5, m.height-18))
}
func (m *Model) openDraft(d mailbox.Draft) {
	m.mode = "compose"
	m.resumedDraft = false
	m.compose[0].SetValue(d.To)
	m.compose[1].SetValue(d.Subject)
	m.body.SetValue(d.Body)
	m.replyID = d.InReplyTo
	m.composeField = 0
	m.compose[0].Focus()
	m.compose[1].Blur()
	m.body.Blur()
	m.resizeCompose()
	m.setStatus("Draft stays on this device when saved", false)
}
func (m *Model) startCompose(reply bool) tea.Cmd {
	d := mailbox.Draft{}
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
		if strings.EqualFold(item.Address, m.email) && item.To != "" {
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
	return textarea.Blink
}
func (m Model) draft() mailbox.Draft {
	return mailbox.Draft{To: m.compose[0].Value(), Subject: m.compose[1].Value(), Body: m.body.Value(), InReplyTo: m.replyID}
}
func (m Model) composeKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.busy {
		return m, nil
	}
	key := k.String()
	if m.confirm == "send" {
		if !m.online {
			m.confirm = ""
			m.setStatus("Reconnect before sending; your draft is still here", true)
			return m, nil
		}
		if key == "esc" || key == "n" {
			m.confirm = ""
			return m, nil
		}
		if key == "y" || key == "enter" {
			d := m.draft()
			s := m.service
			m.busy = true
			m.setStatus("Sending…", false)
			return m, func() tea.Msg { return sent{s.Send(d)} }
		}
		return m, nil
	}
	if m.confirm == "draft" {
		switch key {
		case "esc":
			m.confirm = ""
			return m, nil
		case "d":
			m.confirm = ""
			m.mode = "mail"
			m.setStatus("Unsaved changes discarded", false)
			return m, nil
		case "s", "enter":
			return m.with(m.saveDraft())
		}
		return m, nil
	}
	switch key {
	case "esc", "ctrl+c":
		m.confirm = "draft"
		return m, nil
	case "ctrl+s":
		return m.with(m.saveDraft())
	case "ctrl+x", "ctrl+enter", "alt+enter":
		if _, _, err := mailbox.Encode(m.email, m.draft()); err != nil {
			m.setStatus(err.Error(), true)
			return m, nil
		}
		m.confirm = "send"
		return m, nil
	case "tab", "shift+tab":
		m.compose[0].Blur()
		m.compose[1].Blur()
		m.body.Blur()
		delta := 1
		if key == "shift+tab" {
			delta = 2
		}
		m.composeField = (m.composeField + delta) % 3
		if m.composeField == 2 {
			m.body.Focus()
			return m, textarea.Blink
		}
		m.compose[m.composeField].Focus()
		return m, textinput.Blink
	}
	var cmd tea.Cmd
	if m.composeField == 2 {
		m.body, cmd = m.body.Update(k)
	} else {
		m.compose[m.composeField], cmd = m.compose[m.composeField].Update(k)
	}
	return m, cmd
}
func (m *Model) saveDraft() tea.Cmd {
	if m.demo {
		m.setStatus("Demo draft closed; connect Gmail to keep local drafts", false)
	} else if err := account.SaveDraft(m.email, m.draft()); err != nil {
		m.setStatus("Could not save draft: "+err.Error(), true)
		return nil
	} else {
		m.setStatus("Draft saved locally · d to resume", false)
	}
	m.confirm = ""
	m.mode = "mail"
	return nil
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
