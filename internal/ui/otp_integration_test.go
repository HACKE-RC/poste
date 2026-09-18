package ui

import (
	"bytes"
	"html"
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/mailbox"
	"poste/internal/otp"
	"poste/internal/terminaltext"
)

func TestRealOTPThroughApp(t *testing.T) {
	if os.Getenv("POSTE_TEST_REAL_OTP") != "1" {
		t.Skip("explicit local model test")
	}
	client := otp.NewClient()
	defer client.Close()
	const body = `Hi person@example.com,

We received your request for a single-use code to use with your Microsoft account.

Your single-use code is: 004219

Only enter this code on an official website or app. Don't share it with anyone. We'll never ask for it
outside an official platform.

Thanks,
The Microsoft account team
Privacy Statement: https://go.microsoft.com/fwlink/?LinkId=521839
Microsoft Corporation, One Microsoft Way, Redmond, WA 98052`
	for _, format := range []string{"plain", "html", "ssh"} {
		t.Run(format, func(t *testing.T) {
			m, dir := actionFixture(t)
			var terminal bytes.Buffer
			if format == "ssh" {
				t.Setenv("SSH_TTY", "/dev/pts/test")
				t.Setenv("DISPLAY", "")
				t.Setenv("WAYLAND_DISPLAY", "")
				SetClipboardOutput(terminaltext.NewWriter(&terminal))
				t.Cleanup(func() { SetClipboardOutput(nil) })
			}
			m.letter = &mailbox.Letter{Message: mailbox.Message{Subject: "Your single-use code"}, Body: body}
			if format == "html" {
				m.letter.Body = ""
				m.letter.HTML = "<html><body><p>" + strings.ReplaceAll(html.EscapeString(body), "\n\n", "</p><p>") + "</p></body></html>"
			}
			m.otp.extractor = client
			app := App{m}
			next, cmd := app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'Y'}})
			app = next.(App)
			if cmd == nil {
				t.Fatalf("key ignored: %s", app.status)
			}
			next, cmd = app.Update(cmd())
			app = next.(App)
			if cmd == nil {
				t.Fatalf("no clipboard action: status=%q menu=%q matches=%d", app.status, app.menu.kind, len(app.otp.codes))
			}
			result := cmd().(scopedMessage).value.(readingActionResult)
			if result.err != nil {
				t.Fatal(result.err)
			}
			if format == "ssh" {
				if terminal.String() != "\x1b]52;c;MDA0MjE5\a" {
					t.Fatal("OTP was not sent to the connected terminal clipboard")
				}
			} else {
				checkOTPClipboard(t, dir, "004219")
			}
		})
	}
}
