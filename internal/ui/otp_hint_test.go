package ui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"poste/internal/mailbox"
	"poste/internal/otp"
)

func TestOTPHintContext(t *testing.T) {
	for _, tc := range []struct {
		body, html, subject string
		want                bool
	}{
		{body: "Your OTP is 004219", want: true},
		{subject: "Your single-use code", want: true},
		{body: "Your one‑time\npassword is 004219", want: true},
		{html: "<p>Your <b>verification</b> code: 004219</p>", want: true},
		{body: "Your sign-in code is ready", want: true},
		{body: "The code review is tomorrow", want: true},
		{body: "Use this code to continue", want: true},
		{body: "Your PIN is ready", want: true},
		{body: "Complete your login", want: true},
		{body: "Finish signing in to your account", want: true},
		{body: "Verify your identity", want: true},
		{body: "Authentication requested", want: true},
		{body: "Authorize this action", want: true},
		{body: "Account recovery", want: true},
		{body: "Reset your password", want: true},
		{body: "Two-factor challenge", want: true},
		{body: "A new security token", want: true},
		{subject: "MFA confirmation", want: true},
		{body: "The laptop is ready"},
		{body: "Thanks\n\n> Your OTP is 004219"},
		{html: "<p>Hello</p><a href='https://example.com/verification-code'>Visit</a><blockquote>Your OTP is 004219</blockquote>"},
	} {
		m := fixture(t)
		m.letter = &mailbox.Letter{Message: mailbox.Message{Subject: tc.subject}, Body: tc.body, HTML: tc.html}
		m.updateBody()
		if got := m.otpHintVisible(); got != tc.want {
			t.Fatalf("hint=%v for %+v", got, tc)
		}
	}
}

func TestOTPHintClickableAndScopedToVisibleMessage(t *testing.T) {
	m, dir := actionFixture(t)
	m.letter = &mailbox.Letter{Body: "Your single-use code is 004219"}
	calls := 0
	m.otp.extractor = fakeOTP(func(ctx context.Context, text string) ([]otp.Match, error) {
		calls++
		return fixtureExtractor("004219").Extract(ctx, text)
	})
	m.updateBody()
	for _, size := range []struct {
		width int
		full  bool
	}{{60, false}, {100, false}, {140, true}} {
		m.width = size.width
		m.readerFullscreen = size.full
		rows := strings.Split(m.footerView(), "\n")
		if !strings.HasPrefix(ansi.Strip(rows[2]), " Y Copy OTP") {
			t.Fatalf("missing contextual action at width %d", m.width)
		}
		for _, row := range rows {
			if ansi.StringWidth(row) != m.width {
				t.Fatal("footer overflow")
			}
		}
	}
	if calls != 0 {
		t.Fatal("rendering ran inference")
	}
	m, cmd := mouseAt(m, screenPoint{3, m.height - 1}, tea.MouseActionPress)
	m, cmd = finishOTP(t, m, cmd)
	runReadingAction(t, cmd)
	checkOTPClipboard(t, dir, "004219")
	if calls != 1 {
		t.Fatal("click did not use existing extraction action")
	}
	m.thread.open = true
	m.thread.letter = &mailbox.Letter{Body: "Thanks for the update"}
	m.updateBody()
	if m.otpHintVisible() {
		t.Fatal("hint leaked from parent email")
	}
	m.thread.letter.Body = "Your verification code: 883104"
	m.updateBody()
	if !m.otpHintVisible() {
		t.Fatal("in-place body update did not refresh hint")
	}
	m.reading = true
	if m.otpHintVisible() {
		t.Fatal("loading email showed a stale hint")
	}
	m.reading = false
	m.searching = true
	if m.otpHintVisible() {
		t.Fatal("hint displaced search actions")
	}
}
