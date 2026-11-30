package ui

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
	"github.com/hacke-rc/poste/internal/notify"
)

// resumePlace is what a resumed poste reopens: an account and, when a
// message was open, that message. It carries provider IDs only, never
// subjects or bodies, because the terminal stores the command.
type resumePlace struct {
	Account  string `json:"a"`
	Folder   string `json:"f,omitempty"`
	UID      uint32 `json:"u,omitempty"`
	Validity uint32 `json:"v,omitempty"`
	GmailID  string `json:"g,omitempty"`
	RemoteID string `json:"r,omitempty"`
}

func (p resumePlace) encode() string {
	data, _ := json.Marshal(p)
	return base64.RawURLEncoding.EncodeToString(data)
}

func decodeResumePlace(value string) (resumePlace, error) {
	var p resumePlace
	data, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || json.Unmarshal(data, &p) != nil || strings.TrimSpace(p.Account) == "" {
		return resumePlace{}, errors.New("invalid --resume value")
	}
	return p, nil
}

// target is the open message to show again, or nil for the account alone.
func (p resumePlace) target() *notify.Target {
	if p.Folder == "" || p.GmailID == "" && p.RemoteID == "" && (p.UID == 0 || p.Validity == 0) {
		return nil
	}
	return &notify.Target{AccountID: p.Account, Folder: p.Folder, Message: mailbox.Message{
		UID: p.UID, Validity: p.Validity, GmailID: p.GmailID, RemoteID: p.RemoteID,
	}}
}

// NewResumedApp starts poste where a terminal's resume command left it: the
// account it names, if it is still saved, and the message that was open.
func NewResumedApp(value string) (App, error) {
	place, err := decodeResumePlace(value)
	if err != nil {
		return App{}, err
	}
	registry, _ := account.Accounts()
	for _, identity := range registry.Accounts {
		if strings.EqualFold(identity.Key(), place.Account) {
			m := newModel(false, identity.Key(), nil)
			m.notificationTarget = place.target()
			m.unreadRegistry()
			return App{m}, nil
		}
	}
	return NewApp(false), nil
}

var executable = sync.OnceValue(func() string {
	path, err := os.Executable()
	if err != nil {
		return "poste"
	}
	return path
})

// quit leaves poste for good: the last frame withdraws the resume command so
// the terminal does not bring back a program the user closed.
func (m *Model) quit() tea.Cmd {
	m.stopBrowserOAuth()
	m.quitting = true
	return tea.Quit
}

// programResume is the command a terminal that restarts runs to bring this
// view back (OSC 7577). Bubble Tea sends it only to terminals that ask for it.
func (m Model) programResume() *tea.ProgramResume {
	switch {
	case m.quitting:
		return nil
	case m.demo:
		return &tea.ProgramResume{Args: []string{executable(), "--demo"}}
	case m.email == "" || m.email == allAccountsKey || m.mode == modeSetup || m.prefs.HideEmailAddresses:
		return &tea.ProgramResume{Args: []string{executable()}}
	}
	place := resumePlace{Account: m.email}
	// The command is stored by the terminal; private mode keeps the message out.
	if l := m.visibleLetter(); l != nil && m.mode == modeMail && !m.prefs.HideEmailAddresses && l.Source == nil {
		candidate := place
		candidate.Folder, candidate.UID, candidate.Validity = m.folderPath(), l.UID, l.Validity
		candidate.GmailID, candidate.RemoteID = l.GmailID, l.RemoteID
		if candidate.target() != nil {
			place = candidate
		}
	}
	return &tea.ProgramResume{Args: []string{executable(), "--resume", place.encode()}}
}

// programStatus tells the terminal what poste is doing (OSC 7501): working on
// mail, waiting for an answer or a sign-in, or idle with its unread count.
func (m Model) programStatus() *tea.ProgramStatus {
	status := &tea.ProgramStatus{App: "poste", Title: m.windowTitle(), State: tea.ProgramStateIdle}
	switch {
	case m.quitting:
		return &tea.ProgramStatus{App: "poste", State: tea.ProgramStateClear}
	case m.mode == modeSetup && m.email != "":
		status.State, status.Kind = tea.ProgramStateBlocked, tea.ProgramStatusKindAuth
		status.Message = "Sign in again to keep reading mail"
	case m.mode == modeCompose && (m.confirm == confirmSend || m.confirm == confirmSendConflict):
		status.State, status.Kind = tea.ProgramStateBlocked, tea.ProgramStatusKindQuestion
		status.Message = "Send this message?"
	case m.mode == modeCompose && m.confirm == confirmDraft:
		status.State, status.Kind = tea.ProgramStateBlocked, tea.ProgramStatusKindQuestion
		status.Message = "Keep this draft?"
	case len(m.outbox) > 0:
		status.State = tea.ProgramStateWorking
		status.Message = fmt.Sprintf("Sending %d message%s", len(m.outbox), plural(len(m.outbox)))
	case m.busy || m.syncing || m.savingMail():
		status.State = tea.ProgramStateWorking
		status.Message = "Updating mail"
	}
	return status
}
