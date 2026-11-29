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
