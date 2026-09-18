package ui

import "poste/internal/mailbox"

// NormalizeOTPText exposes exactly the text presented to the OTP extractor.
// Research tooling uses this entrypoint so training fixtures exercise the same
// HTML, quote, URL, terminal-text, and length handling as the application.
func NormalizeOTPText(subject, body, html string) string {
	return otpText(&mailbox.Letter{Message: mailbox.Message{Subject: subject}, Body: body, HTML: html})
}
