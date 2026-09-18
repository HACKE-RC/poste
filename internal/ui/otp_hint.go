package ui

import (
	"regexp"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"poste/internal/mailbox"
)

// These cues advertise an action only. GLiNER still decides which spans are
// codes, and Shift+Y remains available even when there is no matching cue.
var otpHintCue = regexp.MustCompile(`\b(?:[ht]?otps?|codes?|passcodes?|password\w*|passkeys?|pins?|tokens?|logins?|auth|log in|signin|sign in|signing in|sign on|verif\w*|authenticat\w*|authori[sz]\w*|confirm\w*|validat\w*|identit\w*|secur\w*|protect\w*|access|recover\w*|reset\w*|2fa|2sv|mfa|two factor|2 factor|multi factor|multifactor|two step|2 step|one time|single use|temporary|secrets?|challenges?)\b`)

type otpHintState struct {
	letter              *mailbox.Letter
	subject, body, html string
	show                bool
}

func (m *Model) updateOTPHint(letter *mailbox.Letter) {
	old := m.otp.hint
	if letter == nil {
		m.otp.hint = otpHintState{}
		return
	}
	if old.letter == letter && old.subject == letter.Subject && old.body == letter.Body && old.html == letter.HTML {
		return
	}
	text := strings.ToLower(otpText(letter))
	text = strings.NewReplacer("-", " ", "‐", " ", "‑", " ", "–", " ", "—", " ").Replace(text)
	text = strings.Join(strings.Fields(text), " ")
	m.otp.hint = otpHintState{letter: letter, subject: letter.Subject, body: letter.Body, html: letter.HTML, show: otpHintCue.MatchString(text)}
}

func (m Model) otpHintVisible() bool {
	return m.mode == "mail" && !m.reading && !m.thread.reading && m.visibleLetter() != nil &&
		m.otp.hint.letter == m.visibleLetter() && m.otp.hint.show && len(m.batchSelection) == 0 &&
		!m.searching && !m.readerFind.editing && m.readerFind.query == "" && !m.attachments.open &&
		m.confirm == "" && m.menu.kind == "" && !m.folderPicker && !m.help
}

func (m *Model) otpHintMouse(v tea.MouseMsg) (tea.Cmd, bool) {
	if !m.otpHintVisible() || v.Y != m.height-1 || v.Button != tea.MouseButtonLeft || v.Action != tea.MouseActionPress {
		return nil, false
	}
	// Derive the hit target from the rendered row: a hint omitted for lack of
	// room must never leave an invisible clickable button behind.
	rows := strings.Split(m.footerView(), "\n")
	const label = "Y Copy OTP"
	if strings.HasPrefix(ansi.Strip(rows[len(rows)-1]), " "+label) && v.X >= 1 && v.X < 1+len(label) {
		return m.copyOTP(), true
	}
	return nil, false
}
