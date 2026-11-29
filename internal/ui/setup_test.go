package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
	"github.com/zalando/go-keyring"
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
			startCol := ansi.StringWidth(row[:idx]) + customSetupLabelWidth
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
