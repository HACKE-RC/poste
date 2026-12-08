package account

import (
	"strconv"
	"testing"

	"github.com/hacke-rc/poste/internal/mailbox"

	"github.com/zalando/go-keyring"
)

// A password account keeps its provider and servers, and opens on them; a
// Gmail account keeps the bare-address key its caches and drafts use.
func TestPasswordAccountsReopenOnTheirServers(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	keyring.MockInit()
	saves := []Identity{
		{Provider: GmailProvider, Email: "me@gmail.com"},
		{Provider: ICloudProvider, Email: "me@icloud.com"},
		{Provider: CustomProvider, Email: "me@example.org", IMAPHost: "mail.example.org", IMAPPort: 143, SMTPHost: "smtp.example.org", SMTPPort: 587},
	}
	for _, identity := range saves {
		if err := SaveMail(identity, "secret "+identity.Email); err != nil {
			t.Fatal(err)
		}
	}
	r, err := Accounts()
	if err != nil || len(r.Accounts) != 3 || r.Accounts[0].Provider != "" || r.Accounts[0].Key() != "me@gmail.com" {
		t.Fatalf("registry %#v %v", r, err)
	}
	for _, c := range []struct {
		email, password, host, label string
		port                         int
	}{
		{"me@gmail.com", "secret me@gmail.com", "", "Gmail", 0},
		{"me@icloud.com", "secret me@icloud.com", "imap.mail.me.com", "iCloud", 993},
		{"me@example.org", "secret me@example.org", "mail.example.org", "IMAP", 143},
	} {
		service, err := OpenService(c.email)
		if err != nil {
			t.Fatal(c.email, err)
		}
		g := service.(*mailbox.Gmail)
		if g.Password != c.password || g.Server.IMAPHost != c.host || g.Server.IMAPPort != c.port || IdentityFor(c.email).ProviderLabel() != c.label {
			t.Fatalf("%s opened %#v as %s", c.email, g.Server, IdentityFor(c.email).ProviderLabel())
		}
	}
	if got := IdentityFor("me@example.org").MailServer(); got.SMTPHost != "smtp.example.org" || got.SMTPPort != 587 {
		t.Fatalf("custom SMTP %#v", got)
	}
}

func TestParseServer(t *testing.T) {
	for text, want := range map[string]string{"mail.example.org": "mail.example.org:993", "mail.example.org:143": "mail.example.org:143", "[::1]:1143": "::1:1143"} {
		host, port, err := ParseServer(text, 993)
		if err != nil || host+":"+strconv.Itoa(port) != want {
			t.Fatalf("%q → %s %d %v", text, host, port, err)
		}
	}
	for _, bad := range []string{"", "host:", "host:99999", "host:abc"} {
		if _, _, err := ParseServer(bad, 993); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func TestCustomAccountSavesAndRemovesSplitIMAPAndSMTPCredentials(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	keyring.MockInit()
	identity := Identity{
		Provider:     CustomProvider,
		Email:        "user@example.com",
		IMAPHost:     "imap.gmail.com",
		IMAPPort:     993,
		IMAPSecurity: mailbox.SecurityTLS,
		IMAPUser:     "me@gmail.com",
		SMTPHost:     "smtp.example.com",
		SMTPPort:     2465,
		SMTPSecurity: mailbox.SecurityTLS,
		SMTPUser:     "smtp-user",
	}
	if err := SaveMailCredentials(identity, "imap-app-pass", "smtp-token-longer-than-64-chars-0123456789012345678901234567890123456789"); err != nil {
		t.Fatal(err)
	}
	svc, err := OpenService("user@example.com")
	if err != nil {
		t.Fatal(err)
	}
	g := svc.(*mailbox.Gmail)
	if g.Email != "user@example.com" || g.IMAPUser != "me@gmail.com" || g.Password != "imap-app-pass" ||
		g.SMTPUser != "smtp-user" || g.SMTPPassword != "smtp-token-longer-than-64-chars-0123456789012345678901234567890123456789" ||
		g.Server.IMAPHost != "imap.gmail.com" || g.Server.SMTPHost != "smtp.example.com" ||
		g.Server.IMAPSecurity != mailbox.SecurityTLS || g.Server.SMTPSecurity != mailbox.SecurityTLS {
		t.Fatalf("opened split credentials mismatch: %+v", g)
	}
	// Re-saving with empty SMTP password removes the separate SMTP keyring secret.
	identity.SMTPUser = ""
	if err := SaveMailCredentials(identity, "imap-app-pass", ""); err != nil {
		t.Fatal(err)
	}
	if got, err := SMTPPassword("user@example.com"); err != nil || got != "" {
		t.Fatalf("stale SMTP password remained: %q %v", got, err)
	}
	// Re-save with separate SMTP password, then Remove deletes both keyring secrets.
	if err := SaveMailCredentials(identity, "imap-app-pass", "smtp-secret"); err != nil {
		t.Fatal(err)
	}
	if err := Remove("user@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := Password("user@example.com"); err == nil {
		t.Fatal("IMAP password survived Remove")
	}
	if got, err := SMTPPassword("user@example.com"); err != nil || got != "" {
		t.Fatalf("SMTP password survived Remove: %q %v", got, err)
	}
}
