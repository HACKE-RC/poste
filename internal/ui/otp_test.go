package ui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"poste/internal/mailbox"
	"poste/internal/otp"
)

type fakeOTP func(context.Context, string) ([]otp.Match, error)

func (f fakeOTP) Extract(ctx context.Context, text string) ([]otp.Match, error) { return f(ctx, text) }

// The UI tests inject model spans; actual model accuracy is measured separately
// by internal/otp/runtime/evaluate.py, without network access in Go tests.
func fixtureExtractor(codes ...string) fakeOTP {
	return func(_ context.Context, text string) ([]otp.Match, error) {
		var matches []otp.Match
		for _, code := range codes {
			pos := strings.Index(text, code)
			if pos < 0 {
				continue
			}
			start := len([]rune(text[:pos]))
			matches = append(matches, otp.Match{Text: code, Start: start, End: start + len([]rune(code)), Confidence: 0.9})
		}
		return matches, nil
	}
}
func finishOTP(t *testing.T, m Model, cmd tea.Cmd) (Model, tea.Cmd) {
	t.Helper()
	if cmd == nil {
		t.Fatal("missing extraction command")
	}
	result, ok := cmd().(otpResult)
	if !ok {
		t.Fatal("extraction did not return asynchronously")
	}
	next, action := m.Update(result)
	return next.(Model), action
}
func checkOTPClipboard(t *testing.T, dir, want string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(dir, "clipboard"))
	if err != nil || string(got) != want {
		t.Fatalf("clipboard=%q err=%v want=%q", got, err, want)
	}
}

func TestOTPPreprocessing(t *testing.T) {
	for _, letter := range []*mailbox.Letter{
		{Body: "Your OTP is 004219\n\n> Your OTP was 883104\nhttps://example.com/991122"},
		{Body: "Your OTP is 004219\n\n-----Original Message-----\nYour OTP was 883104"},
		{HTML: "<p>Your OTP is <b>004219</b></p><blockquote>Your OTP was 883104</blockquote><style>.x{width:991122px}</style><a href='https://example.com/991122'>Continue</a>"},
	} {
		text := otpText(letter)
		if !strings.Contains(text, "004219") || strings.Contains(text, "883104") || strings.Contains(text, "991122") {
			t.Fatalf("unexpected model input: %q", text)
		}
	}
	if got := otpText(&mailbox.Letter{Body: strings.Repeat("é", otp.MaxCharacters+10)}); len([]rune(got)) > otp.MaxCharacters {
		t.Fatal("input is unbounded")
	}
}

func TestOTPAsyncCopyAndCache(t *testing.T) {
	m, dir := actionFixture(t)
	m.letter = &mailbox.Letter{Body: "Your single-use code is: 004219"}
	calls := 0
	m.otp.extractor = fakeOTP(func(ctx context.Context, text string) ([]otp.Match, error) {
		calls++
		return fixtureExtractor("004219").Extract(ctx, text)
	})
	m.busy = true // Gmail mutations never block local detection.
	m, cmd := key(m, "Y")
	if !m.otp.busy || m.menu.kind != "" {
		t.Fatal("did not begin background detection")
	}
	if m.copyOTP() != nil {
		t.Fatal("duplicate extraction")
	}
	m, cmd = finishOTP(t, m, cmd)
	runReadingAction(t, cmd)
	checkOTPClipboard(t, dir, "004219")
	if m.otp.busy {
		t.Fatal("progress never stopped")
	}
	runReadingAction(t, m.copyOTP())
	if calls != 1 {
		t.Fatal("did not reuse cached spans")
	}
	m.thread.open = true
	m.thread.letter = &mailbox.Letter{Body: "Your sign-in passcode is A7B9C2"}
	m.otp.extractor = fixtureExtractor("A7B9C2")
	m, cmd = finishOTP(t, m, m.executeCommand("copy-otp"))
	runReadingAction(t, cmd)
	checkOTPClipboard(t, dir, "A7B9C2")
	m.thread.letter.Body = "No code here"
	m, cmd = finishOTP(t, m, m.copyOTP())
	if cmd != nil || !strings.Contains(m.status, "No verification") {
		t.Fatal("empty result should leave clipboard alone")
	}
	checkOTPClipboard(t, dir, "A7B9C2")
}

func TestOTPStaleResultsAndFailures(t *testing.T) {
	for _, change := range []string{"message", "account", "cancel", "menu", "failure"} {
		t.Run(change, func(t *testing.T) {
			m, dir := actionFixture(t)
			m.letter = &mailbox.Letter{Body: "Your OTP is 004219"}
			m.otp.extractor = fixtureExtractor("004219")
			if change == "failure" {
				m.otp.extractor = fakeOTP(func(context.Context, string) ([]otp.Match, error) { return nil, errors.New("test failure") })
			}
			runReadingAction(t, copyText("unchanged"))
			cmd := m.copyOTP()
			switch change {
			case "message":
				m.letter = &mailbox.Letter{Body: "Another message"}
			case "account":
				m.email = "other@example.com"
			case "cancel":
				m.resetThread()
			case "menu":
				m.openMenu("commands")
			}
			m, cmd = finishOTP(t, m, cmd)
			if cmd != nil {
				t.Fatal("stale, deferred or failed extraction copied")
			}
			checkOTPClipboard(t, dir, "unchanged")
			if change == "menu" && m.menu.kind != "commands" {
				t.Fatal("extraction hijacked open menu")
			}
			if change == "failure" && !strings.Contains(m.status, "test failure") {
				t.Fatal("failure was not surfaced")
			}
		})
	}
}

func TestOTPPickerCopiesChosenCodeAndCancels(t *testing.T) {
	for _, method := range []string{"keyboard", "mouse", "palette"} {
		t.Run(method, func(t *testing.T) {
			m, dir := actionFixture(t)
			m.letter = &mailbox.Letter{Body: "Login code: 004219. Security code: 883104."}
			m.otp.extractor = fixtureExtractor("004219", "883104", "004219")
			runReadingAction(t, copyText("keep this"))
			m, cmd := finishOTP(t, m, m.copyOTP())
			if cmd != nil || m.menu.kind != "otp" {
				t.Fatal("multiple matches must open picker")
			}
			checkOTPClipboard(t, dir, "keep this")
			m, _ = key(m, "esc")
			if m.menu.kind != "" || len(m.menu.otpCodes) != 0 {
				t.Fatal("cancel did not discard picker")
			}
			if method == "palette" {
				m, _ = key(m, "ctrl+k")
				m.menu.filter.SetValue("otp")
				m, cmd = key(m, "enter")
			} else {
				m, cmd = key(m, "Y")
			}
			if cmd != nil || m.menu.kind != "otp" || len(m.menuItems()) != 2 {
				t.Fatal("cached picker missing or duplicate spans not deduplicated")
			}
			for _, size := range [][2]int{{60, 18}, {140, 35}} {
				m.width, m.height = size[0], size[1]
				rows := strings.Split(m.View(), "\n")
				if len(rows) != m.height {
					t.Fatal("picker height")
				}
				for _, row := range rows {
					if ansi.StringWidth(row) != m.width {
						t.Fatal("picker width")
					}
				}
			}
			if method == "mouse" {
				m, cmd = mouseAt(m, textPoint(t, m, "883104"), tea.MouseActionPress)
			} else {
				m, _ = key(m, "j")
				m, cmd = key(m, "enter")
			}
			runReadingAction(t, cmd)
			checkOTPClipboard(t, dir, "883104")
			if m.menu.kind != "" {
				t.Fatal("picker stayed open")
			}
		})
	}
}

func TestOTPAccountSwitchCancelsAndCanRestart(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m, _ := actionFixture(t)
	m.email = "first@example.com"
	m.letter = &mailbox.Letter{Body: "Your OTP is 004219"}
	m.otp.extractor = fixtureExtractor("004219")
	pending := m.copyOTP()
	stale := pending().(otpResult)
	m.switchAccount("second@example.com")
	m.busy = false
	m.switchAccount("first@example.com")
	if m.otp.busy {
		t.Fatal("restored a permanently pending extraction")
	}
	if cmd := m.acceptOTP(stale); cmd != nil {
		t.Fatal("copied a result from before account switch")
	}
	// Account refresh may clear a synthetic letter that has no mailbox UID.
	m.letter = &mailbox.Letter{Body: "Your OTP is 004219"}
	m.reading = false
	if cmd := m.copyOTP(); cmd == nil {
		t.Fatalf("could not restart extraction: status=%q reading=%v letter=%v cached=%v busy=%v email=%s", m.status, m.reading, m.letter != nil, m.otp.cached, m.otp.busy, m.email)
	}
	m.cancelOTP()
}
