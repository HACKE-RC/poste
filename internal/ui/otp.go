package ui

import (
	"regexp"
	"strings"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/mailbox"
	"poste/internal/terminaltext"
)

var otpCue = regexp.MustCompile(`(?i)\b(?:otp|` +
	`(?:one[\s\p{Zs}‐‑–-]+time|single[\s\p{Zs}‐‑–-]+use)[\s\p{Zs}]+(?:password|passcode|code|pin)|` +
	`(?:verification|security|authentication|confirmation|login|log[ -]?in|sign[ -]?in|password reset|email)[ -](?:code|pin)|` +
	`(?:verify|confirm) your (?:email|account)|code (?:to|for) (?:log[ -]?in|sign[ -]?in|verify|reset))\b`)
var otpToken = regexp.MustCompile(`\b(?:[0-9]{4}[ -][0-9]{4}|[0-9]{3}[ -][0-9]{3}|[A-Za-z0-9]{3}-[A-Za-z0-9]{3}|[A-Za-z0-9]{4,10})\b`)
var otpNotCode = regexp.MustCompile(`(?i)\b(?:order|invoice|tracking|phone|telephone|account number|customer id|reference|copyright|amount|price|discount|coupon|promo|expires?|minutes?|seconds?|hours?)\b`)

type verificationCode struct{ code, context string }

// Detection runs only on request, locally, and never inspects links or quoted
// history. Keep uncertainty explicit instead of copying an arbitrary number.
func verificationCodes(letter *mailbox.Letter) []verificationCode {
	const limit = 64 << 10
	body := letter.Body[:min(len(letter.Body), limit)]
	if letter.HTML != "" {
		raw := letter.HTML[:min(len(letter.HTML), limit)]
		body = terminaltext.Plain(styledHTML(raw, 1000, true))
	}
	body, _ = mailbox.ReplyParts(body)
	var lines []string
	for _, line := range strings.Split(body, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), ">") {
			lines = append(lines, line)
		}
	}
	text := mailbox.Clean(letter.Subject) + "\n" + strings.Join(lines, "\n")
	text = plainURL.ReplaceAllString(text, "")
	cues := otpCue.FindAllStringIndex(text, -1)
	seen := map[string]bool{}
	var codes []verificationCode
	for _, token := range otpToken.FindAllStringIndex(text, -1) {
		if linkedOTPToken(text, token[0]-1) || linkedOTPToken(text, token[1]) {
			continue
		}
		code := text[token[0]:token[1]]
		numeric := true
		hasDigit := false
		for _, r := range code {
			hasDigit = hasDigit || r >= '0' && r <= '9'
			numeric = numeric && (r >= '0' && r <= '9' || r == ' ' || r == '-')
		}
		if numeric {
			code = strings.NewReplacer(" ", "", "-", "").Replace(code)
			if len(code) < 4 || len(code) > 8 {
				continue
			}
		} else if strings.Contains(code, " ") || !hasDigit && !strings.Contains(code, "-") {
			continue
		}
		for _, cue := range cues {
			start, end := cue[1], token[0]
			if token[1] <= cue[0] {
				lineStart := strings.LastIndex(text[:token[0]], "\n") + 1
				prefix := text[max(lineStart, token[0]-40):token[0]]
				if otpNotCode.MatchString(prefix) || strings.ContainsAny(prefix, "$€£₹") {
					continue
				}
				start, end = token[1], cue[0]
			}
			if end < start || end-start > 100 {
				continue
			}
			gap := text[start:end]
			if strings.ContainsAny(gap, ".!?$€£₹") || strings.IndexFunc(gap, unicode.IsDigit) >= 0 || otpNotCode.MatchString(gap) {
				continue
			}
			if !seen[code] {
				context := text[min(token[0], cue[0]):max(token[1], cue[1])]
				context = strings.Join(strings.Fields(terminaltext.Plain(context)), " ")
				codes = append(codes, verificationCode{code: code, context: context})
				seen[code] = true
			}
			break
		}
	}
	return codes
}

// Don't lift a fragment out of an address, phone number, date, ID or amount.
func linkedOTPToken(text string, at int) bool {
	if at < 0 || at >= len(text) {
		return false
	}
	if strings.ContainsRune("@_/-", rune(text[at])) {
		return true
	}
	if text[at] == '.' || text[at] == ',' {
		return at > 0 && at+1 < len(text) && text[at-1] >= '0' && text[at-1] <= '9' && text[at+1] >= '0' && text[at+1] <= '9'
	}
	return false
}

func (m *Model) copyOTP() tea.Cmd {
	letter := m.visibleLetter()
	if letter == nil || m.reading || m.thread.reading {
		m.setStatus("Wait for the email to open before copying its OTP", false)
		return nil
	}
	codes := verificationCodes(letter)
	switch len(codes) {
	case 0:
		m.setStatus("No clear verification code found in this email", false)
	case 1:
		return copyText(codes[0].code)
	default:
		m.openMenu("otp")
		m.menu.otpCodes = codes
	}
	return nil
}
