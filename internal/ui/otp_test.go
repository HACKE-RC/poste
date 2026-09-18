package ui

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"poste/internal/mailbox"
)

func TestVerificationCodeDetection(t *testing.T) {
	for _, tc := range []struct {
		name, subject, body, html string
		want                      []string
	}{
		{name: "leading zeros", body: "Your verification code is 004219. It expires in 10 minutes.", want: []string{"004219"}},
		{name: "subject", subject: "004219 is your verification code", body: "Use it to finish signing in.", want: []string{"004219"}},
		{name: "separate paragraph", subject: "Your sign-in code", body: "Hello there,\n\n004219\n\nDo not share this code.", want: []string{"004219"}},
		{name: "alphanumeric", body: "Your one-time password: A7B9C2", want: []string{"A7B9C2"}},
		{name: "spaced digits", body: "Your OTP: 004 219", want: []string{"004219"}},
		{name: "spaced digits without punctuation", body: "Your OTP 004 219 expires in 10 minutes", want: []string{"004219"}},
		{name: "hyphenated digits", body: "Security code: 004-219", want: []string{"004219"}},
		{name: "hyphenated letters", body: "Your login code is abc-def", want: []string{"abc-def"}},
		{name: "duplicate", subject: "Your OTP: 004219", body: "Your verification code is 004219.", want: []string{"004219"}},
		{name: "multiple", body: "Login code: 004219. Security code: 883104.", want: []string{"004219", "883104"}},
		{name: "ordinary number", body: "Your order 004219 is ready."},
		{name: "promo", body: "Your discount code is SAVE20. Save on your next order."},
		{name: "url only", body: "Verify your email: https://example.com/verify/004219"},
		{name: "long token", body: "Your OTP is 12345678901234"},
		{name: "date and amount", body: "Your verification code expires 2026-09-18. Amount 1234.56"},
		{name: "invoice near cue", subject: "Your verification code", body: "Invoice 123456\nSecurity code: 004219", want: []string{"004219"}},
		{name: "quoted only", subject: "Re: Verification code", body: "Thanks\n\n> Your OTP is 883104"},
		{name: "original reply", body: "Your OTP is 004219\n\n-----Original Message-----\nYour OTP is 883104", want: []string{"004219"}},
		{name: "HTML", html: "<p>Your verification code:</p><strong>004219</strong><blockquote>OTP 883104</blockquote><style>.code { width: 990011px; }</style>", want: []string{"004219"}},
		{name: "HTML link", html: "<p>Verify your email</p><a href='https://example.com/004219'>Continue</a>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			letter := &mailbox.Letter{Message: mailbox.Message{Subject: tc.subject}, Body: tc.body, HTML: tc.html}
			if got := verificationCodes(letter); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("codes = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCopyOTPUsesVisibleMessageAndPreservesClipboardOnUncertainty(t *testing.T) {
	m, dir := actionFixture(t)
	m.letter = &mailbox.Letter{Body: "Your OTP is 004219"}
	m.busy = true // Copying cached text must not wait for a server mutation.
	m, cmd := key(m, "Y")
	runReadingAction(t, cmd)
	check := func(want string) {
		t.Helper()
		got, err := os.ReadFile(filepath.Join(dir, "clipboard"))
		if err != nil || string(got) != want {
			t.Fatalf("clipboard = %q, error %v", got, err)
		}
	}
	check("004219")
	m.thread.open = true
	m.thread.letter = &mailbox.Letter{Body: "Your OTP is A7B9C2"}
	runReadingAction(t, m.executeCommand("copy-otp"))
	check("A7B9C2")
	m.thread.letter.Body = "Your order 883104 shipped"
	if m.copyOTP() != nil || !strings.Contains(m.status, "No clear") {
		t.Fatal("copied a number without verification context")
	}
	check("A7B9C2")
	m.thread.letter.Body = "Your OTP is 004219. Security code: 883104."
	if m.copyOTP() != nil || !strings.Contains(m.status, "Multiple") {
		t.Fatal("guessed between two codes")
	}
	check("A7B9C2")
	m.thread.reading = true
	if m.copyOTP() != nil {
		t.Fatal("copied from the previous message while loading")
	}
	m.thread.reading = false
	m.openMenu("commands")
	m.menu.filter.SetValue("otp")
	if items := m.menuItems(); len(items) != 1 || items[0].id != "copy-otp" {
		t.Fatal("OTP action is not discoverable in the command palette")
	}
}
