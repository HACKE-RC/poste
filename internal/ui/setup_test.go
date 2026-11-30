package ui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"
)

func TestCustomSetupTwoColumnFormSecurityAndCursorAlignment(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	keyring.MockInit()

	m := blankModel(false, nil)
	m.width, m.height = 100, 36
	m.prepareSetup(account.CustomProvider)

	rendered := ansi.Strip(m.setupView())
	for _, want := range []string{
		"Other IMAP · SMTP",
		"INCOMING · IMAP",
		"OUTGOING · SMTP",
		"Email",
		"Server",
		"Port",
		"Security",
		"Username",
		"Password",
		"● tls",
		"○ starttls",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("custom setup missing %q:\n%s", want, rendered)
		}
	}
	if rows := strings.Count(rendered, "\n") + 1; rows > m.height {
		t.Fatalf("custom setup card overflows %d-row screen (%d rows)", m.height, rows)
	}

	// Tab walks all 11 rows in visual top-to-bottom order and aligns the cursor
	// on the exact row and value column for every text input.
	m.focusSetupField(setupFieldEmail)
	wantOrder := []struct {
		field int
		label string
	}{
		{setupFieldEmail, "Email"},
		{setupFieldIMAPServer, "Server"},
		{setupFieldIMAPPort, "Port"},
		{setupFieldIMAPSecurity, "Security"},
		{setupFieldIMAPUser, "Username"},
		{setupFieldPassword, "Password"},
		{setupFieldSMTPServer, "Server"},
		{setupFieldSMTPPort, "Port"},
		{setupFieldSMTPSecurity, "Security"},
		{setupFieldSMTPUser, "Username"},
		{setupFieldSMTPPassword, "Password"},
	}
	for i, step := range wantOrder {
		if m.field != step.field {
			t.Fatalf("tab step %d: field=%d want %d", i, m.field, step.field)
		}
		frame, cur := m.frameAndCursor()
		rows := strings.Split(ansi.Strip(frame), "\n")
		if isSetupSecurityField(step.field) {
			if cur != nil {
				t.Fatalf("security selector field %d should not draw a text cursor, got %+v", step.field, cur)
			}
		} else {
			if cur == nil {
				t.Fatalf("field %d produced nil cursor", step.field)
			}
			if cur.Y < 0 || cur.Y >= len(rows) {
				t.Fatalf("field %d cursor Y=%d out of range", step.field, cur.Y)
			}
			row := rows[cur.Y]
			wantMarker := "› " + step.label
			idx := strings.Index(row, wantMarker)
			if idx < 0 {
				t.Fatalf("field %d cursor landed on wrong row %d: %q (want %q)", step.field, cur.Y, row, wantMarker)
			}
			// Past the label column and the field's cell of surface.
			startCol := ansi.StringWidth(row[:idx]) + customSetupLabelWidth + 1
			wantX := startCol + len([]rune(m.inputs[step.field].Value()))
			if cur.X != wantX {
				t.Fatalf("field %d cursor X=%d, want %d on row %q", step.field, cur.X, wantX, row)
			}
		}
		m, _ = key(m, "tab")
	}

	// Clicking a Security row focuses and toggles it; clicking Remember toggles keyring saving.
	_, zs := m.screen()
	for _, z := range zs {
		if z.id == "setupField:10" { // setupFieldSMTPSecurity
			next, _ := m.Update(mouseMsg{X: z.bounds.Min.X + 2, Y: z.bounds.Min.Y, Action: mousePress, Button: tea.MouseLeft})
			m = next.(Model)
			if m.field != setupFieldSMTPSecurity || m.setupSMTPSecurity != mailbox.SecuritySTARTTLS {
				t.Fatalf("click on SMTP security row: field=%d sec=%q", m.field, m.setupSMTPSecurity)
			}
		}
		if z.id == "setupRemember" {
			before := m.remember
			next, _ := m.Update(mouseMsg{X: z.bounds.Min.X + 2, Y: z.bounds.Min.Y, Action: mousePress, Button: tea.MouseLeft})
			m = next.(Model)
			if m.remember == before {
				t.Fatal("click on Remember row did not toggle remember")
			}
		}
	}

	// Reset manual flag, then verify changing SMTP port to 587 auto-switches to starttls.
	m.setupSMTPSecurity = mailbox.SecurityTLS
	m.setupSMTPSecurityManual = false
	m.focusSetupField(setupFieldSMTPPort)
	m.inputs[setupFieldSMTPPort].SetValue("58")
	m.inputs[setupFieldSMTPPort].CursorEnd()
	m, _ = key(m, "7")
	if m.setupSMTPSecurity != mailbox.SecuritySTARTTLS {
		t.Fatalf("SMTP port 587 did not default security to starttls: %q", m.setupSMTPSecurity)
	}
	m.focusSetupField(setupFieldSMTPSecurity)
	m, _ = key(m, "right")
	if m.setupSMTPSecurity != mailbox.SecurityTLS {
		t.Fatalf("right on SMTP security = %q, want tls", m.setupSMTPSecurity)
	}
	m, _ = key(m, "space")
	if m.setupSMTPSecurity != mailbox.SecuritySTARTTLS {
		t.Fatalf("space on SMTP security = %q, want starttls", m.setupSMTPSecurity)
	}

	// Long SMTP API tokens (>64 chars) are not truncated.
	longToken := strings.Repeat("A", 96)
	m.inputs[setupFieldSMTPPassword].SetValue(longToken)
	if got := m.inputs[setupFieldSMTPPassword].Value(); len(got) != 96 {
		t.Fatalf("SMTP password truncated to %d chars", len(got))
	}

	// Dictation is disabled on password fields and security selectors, enabled on username fields.
	for _, blocked := range []int{setupFieldPassword, setupFieldSMTPPassword, setupFieldIMAPSecurity, setupFieldSMTPSecurity} {
		m.field = blocked
		if _, ok := m.activeDictationTarget(); ok {
			t.Fatalf("dictation enabled on field %d", blocked)
		}
	}
	m.field = setupFieldSMTPUser
	if _, ok := m.activeDictationTarget(); !ok {
		t.Fatal("dictation disabled on SMTP username field")
	}

	// prepareSignInAgain restores host, port, security, and split usernames.
	saved := account.Identity{
		Provider:     account.CustomProvider,
		Email:        "rc@rcx86.me",
		IMAPHost:     "imap.gmail.com",
		IMAPPort:     993,
		IMAPSecurity: mailbox.SecurityTLS,
		IMAPUser:     "me@gmail.com",
		SMTPHost:     "smtp.mx.cloudflare.net",
		SMTPPort:     2465,
		SMTPSecurity: mailbox.SecurityTLS,
		SMTPUser:     "cf-user",
	}
	reopen := blankModel(false, nil)
	reopen.prepareSignInAgain(saved)
	if reopen.inputs[setupFieldIMAPServer].Value() != "imap.gmail.com" ||
		reopen.inputs[setupFieldIMAPPort].Value() != "993" ||
		reopen.inputs[setupFieldIMAPUser].Value() != "me@gmail.com" ||
		reopen.inputs[setupFieldSMTPServer].Value() != "smtp.mx.cloudflare.net" ||
		reopen.inputs[setupFieldSMTPPort].Value() != "2465" ||
		reopen.inputs[setupFieldSMTPUser].Value() != "cf-user" ||
		reopen.setupIMAPSecurity != mailbox.SecurityTLS ||
		reopen.setupSMTPSecurity != mailbox.SecurityTLS {
		t.Fatalf("prepareSignInAgain did not restore custom settings cleanly")
	}
}

func TestSetupScreensFitEverySize(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	screens := []struct {
		name string
		open func(*Model)
	}{
		{"providers", (*Model).showProviderChooser},
		{"gmail", func(m *Model) { m.openSetupForm(account.GmailProvider) }},
		{"gmail password", func(m *Model) {
			m.openSetupForm(account.GmailProvider)
			m.switchBrowserOAuthSetup(false)
		}},
		{"google waiting", func(m *Model) {
			m.openSetupForm(account.GmailProvider)
			m.browserOAuthLogin = &account.GoogleLogin{URL: "https://accounts.google.com/o/oauth2/v2/auth"}
			m.cancelBrowserOAuth, m.busy = func() {}, true
			m.setStatus("Waiting for Google approval…", false)
		}},
		{"google reconnect", func(m *Model) {
			m.prepareSignInAgain(account.Identity{Email: "person@example.com", Auth: account.GoogleAuth})
		}},
		{"fastmail", func(m *Model) { m.openSetupForm(account.FastmailProvider) }},
		{"fastmail password", func(m *Model) {
			m.openSetupForm(account.FastmailProvider)
			m.switchBrowserOAuthSetup(false)
		}},
		{"fastmail waiting", func(m *Model) {
			m.openSetupForm(account.FastmailProvider)
			m.browserOAuthLogin = &account.FastmailLogin{URL: "https://api.fastmail.com/oauth/authorize"}
			m.cancelBrowserOAuth, m.busy = func() {}, true
			m.setStatus("Waiting for Fastmail approval…", false)
		}},
		{"fastmail reconnect", func(m *Model) {
			m.prepareSignInAgain(account.Identity{Provider: account.FastmailProvider, Email: "person@example.com", Auth: account.FastmailAuth})
		}},
		{"proton", func(m *Model) { m.openSetupForm(account.ProtonProvider) }},
		{"failure", func(m *Model) {
			m.openSetupForm(account.GmailProvider)
			m.switchBrowserOAuthSetup(false)
			m.setStatus("Gmail rejected the app password. Check your app password at myaccount.google.com/apppasswords, then try again.", true)
		}},
		{"microsoft", func(m *Model) { m.openSetupForm(account.MicrosoftProvider) }},
		{"microsoft code", func(m *Model) {
			m.openSetupForm(account.MicrosoftProvider)
			m.microsoftLogin = &account.MicrosoftLogin{Code: &oauth2.DeviceAuthResponse{UserCode: "ABCD-EFGH"}}
			m.cancelMicrosoft, m.busy = func() {}, true
			m.setStatus("Waiting for you to approve Poste…", false)
		}},
		{"custom", func(m *Model) { m.openSetupForm(account.CustomProvider) }},
	}
	for _, screen := range screens {
		for _, size := range [][2]int{{60, 18}, {80, 24}, {100, 32}, {140, 40}} {
			// Eleven fields need 20 rows.
			if screen.name == "custom" && size[1] < 20 {
				continue
			}
			t.Run(fmt.Sprintf("%s/%dx%d", screen.name, size[0], size[1]), func(t *testing.T) {
				m := blankModel(false, nil)
				m.width, m.height = size[0], size[1]
				screen.open(&m)
				frame := ansi.Strip(m.frame())
				if !strings.Contains(frame, "╰") {
					t.Fatalf("card runs off the screen:\n%s", frame)
				}
				// Every row of the card ends at the same right border, so none
				// wrapped or overflowed.
				right := -1
				for _, line := range strings.Split(frame, "\n") {
					at := strings.LastIndex(line, "│")
					if at < 0 {
						continue
					}
					if x := ansi.StringWidth(line[:at]); right < 0 {
						right = x
					} else if x != right {
						t.Fatalf("card row %q ends at column %d, not %d:\n%s", line, x, right, frame)
					}
				}
			})
		}
	}
}

func TestPasswordFormTakesKeysAndClicks(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := blankModel(false, nil)
	m.width, m.height = 100, 32
	m.showProviderChooser()

	// A click on a provider opens its form.
	m, _, clicked := clickZone(t, m, "setupProvider:0")
	if !clicked || m.setupChoosing || m.setupProvider != account.GmailProvider {
		t.Fatalf("clicking Gmail did not open its form: clicked=%v provider=%q", clicked, m.setupProvider)
	}
	// Gmail defaults to browser sign-in; its explicit alternative keeps the
	// password form available for existing accounts.
	if !m.browserOAuthSetup {
		t.Fatal("Gmail did not default to browser sign-in")
	}
	m, _, clicked = clickZone(t, m, "setupAuth")
	if !clicked || m.browserOAuthSetup {
		t.Fatal("app-password alternative did not open")
	}
	// The cursor sits after the typed address, inside the email field.
	m.inputs[setupFieldEmail].SetValue("me@gmail.com")
	frame, cur := m.frameAndCursor()
	rows := strings.Split(ansi.Strip(frame), "\n")
	if cur == nil || cur.Y >= len(rows) {
		t.Fatalf("email field has no cursor on screen: %+v", cur)
	}
	if at := strings.Index(rows[cur.Y], "me@gmail.com"); at < 0 || cur.X != ansi.StringWidth(rows[cur.Y][:at])+len("me@gmail.com") {
		t.Fatalf("cursor at %d,%d is not after the address on %q", cur.X, cur.Y, rows[cur.Y])
	}
	// Clicking the password label focuses its field, under that label.
	m, _, _ = clickZone(t, m, "setupField:1")
	frame, cur = m.frameAndCursor()
	rows = strings.Split(ansi.Strip(frame), "\n")
	if m.field != setupFieldPassword || cur == nil || !strings.Contains(rows[cur.Y-1], "App password") {
		t.Fatalf("password click focused field %d with cursor %+v", m.field, cur)
	}
	// Connect without a password asks for one instead of signing in.
	m, _, _ = clickZone(t, m, "setupAction")
	if m.busy || !m.failure || !strings.Contains(m.status, "16-letter") {
		t.Fatalf("Connect with no password: busy=%v status=%q", m.busy, m.status)
	}
	// Back returns to the list with the provider still highlighted.
	m, _, _ = clickZone(t, m, "setupBack")
	if !m.setupChoosing || m.quitting || m.setupChoice != 0 {
		t.Fatalf("Back did not return to the provider list: choosing=%v quitting=%v", m.setupChoosing, m.quitting)
	}
}
