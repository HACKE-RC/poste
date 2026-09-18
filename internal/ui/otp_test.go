package ui

import (
	"html"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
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
		{name: "single-use code", body: "Your single-use code is: 004219", want: []string{"004219"}},
		{name: "single use with spaces", body: "Your single use code is: 004219", want: []string{"004219"}},
		{name: "single-use wrapped line", body: "Your single-use\ncode is: 004219", want: []string{"004219"}},
		{name: "single-use nonbreaking typography", body: "Your single‑use\u00a0code is: 004219", want: []string{"004219"}},
		{name: "one-time nonbreaking typography", body: "Your one‑time\u00a0passcode is: 004219", want: []string{"004219"}},
		{name: "spaced digits", body: "Your OTP: 004 219", want: []string{"004219"}},
		{name: "spaced digits without punctuation", body: "Your OTP 004 219 expires in 10 minutes", want: []string{"004219"}},
		{name: "hyphenated digits", body: "Security code: 004-219", want: []string{"004219"}},
		{name: "hyphenated letters", body: "Your login code is abc-def", want: []string{"abc-def"}},
		{name: "duplicate", subject: "Your OTP: 004219", body: "Your verification code is 004219.", want: []string{"004219"}},
		{name: "multiple", body: "Login code: 004219. Security code: 883104.", want: []string{"004219", "883104"}},
		{name: "ordinary number", body: "Your order 004219 is ready."},
		{name: "promo", body: "Your discount code is SAVE20. Save on your next order."},
		{name: "single-use discount", body: "Your single-use discount code is SAVE20."},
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
			var got []string
			for _, match := range verificationCodes(letter) {
				got = append(got, match.code)
				if match.context == "" || strings.ContainsAny(match.context, "\n\x1b") {
					t.Fatalf("invalid code context %q", match.context)
				}
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("codes = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCopyMicrosoftSingleUseCode(t *testing.T) {
	// Reproduce Microsoft's wording with a synthetic recipient and code.
	const body = `Hi person@example.com,

We received your request for a single-use code to use with your Microsoft account.

Your single-use code is: 004219

Only enter this code on an official website or app. Don't share it with anyone. We'll never ask for it
outside an official platform.

Thanks,
The Microsoft account team
Privacy Statement: https://go.microsoft.com/fwlink/?LinkId=521839
Microsoft Corporation, One Microsoft Way, Redmond, WA 98052`
	for _, format := range []string{"plain", "html"} {
		t.Run(format, func(t *testing.T) {
			m, dir := actionFixture(t)
			m.letter = &mailbox.Letter{Body: body}
			if format == "html" {
				m.letter.Body = ""
				m.letter.HTML = "<p>" + strings.ReplaceAll(html.EscapeString(body), "\n\n", "</p><p>") + "</p>"
			}
			m, cmd := key(m, "Y")
			if m.menu.kind != "" {
				t.Fatal("mistook a footer number or link for another OTP")
			}
			runReadingAction(t, cmd)
			got, err := os.ReadFile(filepath.Join(dir, "clipboard"))
			if err != nil || string(got) != "004219" {
				t.Fatalf("clipboard = %q, error %v", got, err)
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

func TestOTPPickerCopiesChosenCodeAndCancels(t *testing.T) {
	for _, method := range []string{"keyboard", "mouse", "palette"} {
		t.Run(method, func(t *testing.T) {
			m, dir := actionFixture(t)
			m.busy = true
			m.letter = &mailbox.Letter{Body: "Login code: 004219. Security code: 883104."}
			runReadingAction(t, copyText("keep this"))
			checkClipboard := func(want string) {
				t.Helper()
				got, err := os.ReadFile(filepath.Join(dir, "clipboard"))
				if err != nil || string(got) != want {
					t.Fatalf("clipboard = %q, error %v", got, err)
				}
			}
			var cmd tea.Cmd
			m, cmd = key(m, "Y")
			if cmd != nil || m.menu.kind != "otp" {
				t.Fatal("multiple matches must open a picker before copying")
			}
			checkClipboard("keep this")
			m, _ = key(m, "esc")
			if m.menu.kind != "" || len(m.menu.otpCodes) != 0 {
				t.Fatal("cancel did not discard the picker")
			}
			checkClipboard("keep this")
			if method == "palette" {
				m, _ = key(m, "ctrl+k")
				m.menu.filter.SetValue("otp")
				m, cmd = key(m, "enter")
			} else {
				m, cmd = key(m, "Y")
			}
			if cmd != nil || m.menu.kind != "otp" {
				t.Fatal("OTP action did not open the picker")
			}
			items := m.menuItems()
			if len(items) != 2 || items[0].title != "004219" || items[1].title != "883104" || items[1].detail != "Security code: 883104" {
				t.Fatalf("missing codes or identifying context: %+v", items)
			}
			for _, size := range [][2]int{{60, 18}, {140, 35}} {
				m.width, m.height = size[0], size[1]
				frame := m.View()
				rows := strings.Split(frame, "\n")
				if len(rows) != m.height || !strings.Contains(ansi.Strip(frame), "Login code: 004219") {
					t.Fatal("picker does not fit or is missing context")
				}
				for _, row := range rows {
					if ansi.StringWidth(row) != m.width {
						t.Fatal("picker exceeds the terminal width")
					}
				}
			}
			if method == "mouse" {
				m, cmd = mouseAt(m, textPoint(t, m, "883104"), tea.MouseActionPress)
			} else {
				m, _ = key(m, "j")
				if !strings.Contains(ansi.Strip(m.View()), "Security code: 883104") {
					t.Fatal("selected code's context did not update")
				}
				m, cmd = key(m, "enter")
			}
			runReadingAction(t, cmd)
			checkClipboard("883104")
			if m.menu.kind != "" || len(m.menu.otpCodes) != 0 {
				t.Fatal("copy did not return to the email and discard the picker")
			}
		})
	}
}
