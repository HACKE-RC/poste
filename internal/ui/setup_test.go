package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/zalando/go-keyring"
)

func TestCustomSetupSplitLoginsToggleNavigationAndDictation(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	keyring.MockInit()

	m := blankModel(false, nil)
	m.width, m.height = 100, 36
	m.prepareSetup(account.CustomProvider)

	// Default custom view keeps the compact 4-field layout with a ctrl+l toggle.
	collapsed := ansi.Strip(m.setupView())
	if !strings.Contains(collapsed, "Separate IMAP / SMTP logins") || !strings.Contains(collapsed, "ctrl+l") {
		t.Fatalf("collapsed custom setup missing split-login toggle:\n%s", collapsed)
	}
	if strings.Contains(collapsed, "SMTP USERNAME") {
		t.Fatal("split login fields shown before toggling ctrl+l")
	}

	// Pressing ctrl+l expands split IMAP/SMTP login fields and focuses IMAP username.
	m, _ = key(m, "ctrl+l")
	if !m.setupSplitAuth || m.field != setupFieldIMAPUser {
		t.Fatalf("ctrl+l state: split=%v field=%d", m.setupSplitAuth, m.field)
	}
	expanded := ansi.Strip(m.setupView())
	for _, want := range []string{
		"EMAIL ADDRESS  From",
		"IMAP SERVER  host:port",
		"IMAP USERNAME  optional",
		"IMAP PASSWORD",
		"SMTP SERVER  host:port",
		"SMTP USERNAME  optional",
		"SMTP PASSWORD  optional",
	} {
		if !strings.Contains(expanded, want) {
			t.Fatalf("expanded setup missing %q:\n%s", want, expanded)
		}
	}
	if rows := strings.Count(expanded, "\n") + 1; rows > m.height {
		t.Fatalf("expanded custom setup card overflows %d-row screen (%d rows)", m.height, rows)
	}

	// Tab walks all 7 fields in visual top-to-bottom order.
	m.focusSetupField(setupFieldEmail)
	wantOrder := []int{
		setupFieldEmail,
		setupFieldIMAPServer,
		setupFieldIMAPUser,
		setupFieldPassword,
		setupFieldSMTPServer,
		setupFieldSMTPUser,
		setupFieldSMTPPassword,
	}
	for i, want := range wantOrder {
		if m.field != want {
			t.Fatalf("tab step %d: field=%d want %d", i, m.field, want)
		}
		m, _ = key(m, "tab")
	}

	// Long SMTP API tokens (>64 chars) are not truncated.
	longToken := strings.Repeat("A", 96)
	m.inputs[setupFieldSMTPPassword].SetValue(longToken)
	if got := m.inputs[setupFieldSMTPPassword].Value(); len(got) != 96 {
		t.Fatalf("SMTP password truncated to %d chars", len(got))
	}

	// Dictation is disabled on BOTH password fields, enabled on username fields.
	m.field = setupFieldPassword
	if _, ok := m.activeDictationTarget(); ok {
		t.Fatal("dictation enabled on IMAP password field")
	}
	m.field = setupFieldSMTPPassword
	if _, ok := m.activeDictationTarget(); ok {
		t.Fatal("dictation enabled on SMTP password field")
	}
	m.field = setupFieldSMTPUser
	if _, ok := m.activeDictationTarget(); !ok {
		t.Fatal("dictation disabled on SMTP username field")
	}

	// prepareSignInAgain automatically restores split logins for saved accounts.
	saved := account.Identity{
		Provider: account.CustomProvider,
		Email:    "rc@rcx86.me",
		IMAPHost: "imap.gmail.com",
		IMAPPort: 993,
		IMAPUser: "me@gmail.com",
		SMTPHost: "smtp.mx.cloudflare.net",
		SMTPPort: 465,
		SMTPUser: "cf-user",
	}
	reopen := blankModel(false, nil)
	reopen.prepareSignInAgain(saved)
	if !reopen.setupSplitAuth || reopen.inputs[setupFieldIMAPUser].Value() != "me@gmail.com" || reopen.inputs[setupFieldSMTPUser].Value() != "cf-user" {
		t.Fatalf("prepareSignInAgain did not restore split logins: split=%v imap=%q smtp=%q",
			reopen.setupSplitAuth, reopen.inputs[setupFieldIMAPUser].Value(), reopen.inputs[setupFieldSMTPUser].Value())
	}
}
