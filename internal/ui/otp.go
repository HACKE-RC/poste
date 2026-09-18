package ui

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/htmlmail"
	"poste/internal/mailbox"
	"poste/internal/otp"
	"poste/internal/terminaltext"
)

type verificationCode struct{ code, context string }

type otpState struct {
	hint      otpHintState
	extractor otp.Extractor
	cancel    context.CancelFunc
	request   uint64
	busy      bool
	key       [32]byte
	cacheKey  [32]byte
	cached    bool
	codes     []verificationCode
}

type otpResult struct {
	request uint64
	key     [32]byte
	text    string
	matches []otp.Match
	err     error
}

// Normalize the open message with the existing HTML and quote parsers. No
// keywords or candidate-code patterns gate inference: GLiNER identifies spans.
func otpText(letter *mailbox.Letter) string {
	const limit = 64 << 10
	body := letter.Body[:min(len(letter.Body), limit)]
	if letter.HTML != "" {
		raw := letter.HTML[:min(len(letter.HTML), limit)]
		if root, err := htmlmail.Parse(raw); err == nil {
			r := htmlTextRenderer{folded: true}
			body = terminaltext.Plain(resolveRemoteImageTokens(r.node(root, 1000, 0), r.images, nil))
		}
	}
	body, _ = mailbox.ReplyParts(body)
	var lines []string
	for _, line := range strings.Split(body, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), ">") {
			lines = append(lines, line)
		}
	}
	text := mailbox.Clean(letter.Subject) + "\n" + strings.Join(lines, "\n")
	text = plainURL.ReplaceAllString(terminaltext.Plain(text), "")
	chars := []rune(text)
	return string(chars[:min(len(chars), otp.MaxCharacters)])
}

func (m Model) otpKey(letter *mailbox.Letter, text string) [32]byte {
	return sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%d:%d:%s:%s\x00%s", m.email, m.folderPath(), letter.UID, letter.Validity, letter.RemoteID, letter.MessageID, text)))
}

func (m *Model) cancelOTP() {
	if m.otp.cancel != nil {
		m.otp.cancel()
		m.otp.cancel = nil
	}
	m.otp.busy = false
	m.otp.request++
}

func (m *Model) copyOTP() tea.Cmd {
	letter := m.visibleLetter()
	if letter == nil || m.reading || m.thread.reading {
		m.setStatus("Wait for the email to open before copying its OTP", false)
		return nil
	}
	text := otpText(letter)
	key := m.otpKey(letter, text)
	if m.otp.cached && m.otp.cacheKey == key {
		return m.chooseOTP(m.otp.codes)
	}
	if m.otp.busy && m.otp.key == key {
		return nil
	}
	m.cancelOTP()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	m.otp.cancel, m.otp.busy, m.otp.key = cancel, true, key
	request := m.otp.request
	extractor := m.otp.extractor
	if extractor == nil {
		extractor = otp.Default
	}
	return func() tea.Msg {
		matches, err := extractor.Extract(ctx, text)
		return otpResult{request: request, key: key, text: text, matches: matches, err: err}
	}
}

func (m *Model) acceptOTP(result otpResult) tea.Cmd {
	if result.request != m.otp.request || !m.otp.busy {
		return nil
	}
	m.cancelOTP()
	letter := m.visibleLetter()
	if letter == nil || m.reading || m.thread.reading || m.mode != "mail" || m.otpKey(letter, otpText(letter)) != result.key {
		return nil
	}
	if result.err != nil {
		m.setStatus("OTP: "+result.err.Error(), true)
		return nil
	}
	chars := []rune(result.text)
	var codes []verificationCode
	seen := make(map[string]bool)
	for _, match := range result.matches {
		if seen[match.Text] {
			continue
		}
		seen[match.Text] = true
		context := string(chars[max(0, match.Start-45):min(len(chars), match.End+60)])
		codes = append(codes, verificationCode{match.Text, strings.Join(strings.Fields(context), " ")})
	}
	m.otp.cached, m.otp.cacheKey, m.otp.codes = true, result.key, codes
	if m.menu.kind != "" || m.selection.active || m.searching || m.readerFind.editing || m.confirm != "" {
		m.setStatus("OTP detection complete · Shift+Y to copy", false)
		return nil
	}
	return m.chooseOTP(codes)
}

func (m *Model) chooseOTP(codes []verificationCode) tea.Cmd {
	switch len(codes) {
	case 0:
		m.setStatus("No verification code found in this email", false)
	case 1:
		return copyText(codes[0].code)
	default:
		m.openMenu("otp")
		m.menu.otpCodes = codes
	}
	return nil
}
