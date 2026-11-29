package account

import (
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/hacke-rc/poste/internal/mailbox"
)

// Provider IDs stored in Identity.Provider. Gmail is the empty string, as it
// was before poste knew any other provider.
const (
	GmailProvider    = "gmail"
	ICloudProvider   = "icloud"
	FastmailProvider = "fastmail"
	YahooProvider    = "yahoo"
	ProtonProvider   = "proton"
	CustomProvider   = "imap"
)

// MailProvider is a mail service that poste signs in to over IMAP and SMTP
// with an address and a password.
type MailProvider struct {
	ID, Name string
	Server   mailbox.Server // empty hosts for a custom server
	// Password names what to paste, such as "app-specific password".
	Password string
	// PasswordURL is where that password is made; empty when there is none.
	PasswordURL string
	Steps       []string // how to get the password, one short line each
	// AppPasswordLength is the length a pasted password must have, with
	// spaces removed; zero accepts any.
	AppPasswordLength int
	Placeholder       string // example address
}

var mailProviders = []MailProvider{
	{
		ID: GmailProvider, Name: "Gmail", Password: "app password", PasswordURL: "https://myaccount.google.com/apppasswords",
		Steps:             []string{"Open myaccount.google.com/apppasswords", "Name it “poste”, then paste the generated code", "Requires 2-Step Verification. Managed accounts may restrict it."},
		AppPasswordLength: 16, Placeholder: "you@gmail.com",
	},
	{
		ID: ICloudProvider, Name: "iCloud Mail", Password: "app-specific password", PasswordURL: "https://account.apple.com",
		Server: mailbox.Server{Name: "iCloud", IMAPHost: "imap.mail.me.com", IMAPPort: 993, SMTPHost: "smtp.mail.me.com", SMTPPort: 587, PasswordHelp: "your app-specific password at account.apple.com", SavesSent: true},
		Steps:  []string{"Open account.apple.com › Sign-In and Security", "Choose App-Specific Passwords and create one named “poste”", "Use your @icloud.com, @me.com or @mac.com address."},
		// Apple shows it as xxxx-xxxx-xxxx-xxxx; the dashes are part of it.
		Placeholder: "you@icloud.com",
	},
	{
		ID: FastmailProvider, Name: "Fastmail", Password: "app password", PasswordURL: "https://app.fastmail.com/settings/security/apps",
		Server:      mailbox.Server{Name: "Fastmail", IMAPHost: "imap.fastmail.com", IMAPPort: 993, SMTPHost: "smtp.fastmail.com", SMTPPort: 465, PasswordHelp: "your app password in Fastmail › Settings › Privacy & Security"},
		Steps:       []string{"Open Settings › Privacy & Security › App passwords", "Create one with access to IMAP and SMTP", "Paste it below; it is shown only once."},
		Placeholder: "you@fastmail.com",
	},
	{
		ID: YahooProvider, Name: "Yahoo Mail", Password: "app password", PasswordURL: "https://login.yahoo.com/account/security",
		Server:            mailbox.Server{Name: "Yahoo", IMAPHost: "imap.mail.yahoo.com", IMAPPort: 993, SMTPHost: "smtp.mail.yahoo.com", SMTPPort: 465, PasswordHelp: "your app password at login.yahoo.com/account/security", SavesSent: true},
		Steps:             []string{"Open login.yahoo.com/account/security", "Choose Generate app password and name it “poste”", "Paste the 16-letter code. Spaces are okay."},
		AppPasswordLength: 16, Placeholder: "you@yahoo.com",
	},
	{
		ID: ProtonProvider, Name: "Proton Mail", Password: "Bridge password",
		// Bridge serves IMAP and SMTP on this machine with a certificate of
		// its own making, and speaks STARTTLS on both ports.
		Server:      mailbox.Server{Name: "Proton Mail Bridge", IMAPHost: "127.0.0.1", IMAPPort: 1143, SMTPHost: "127.0.0.1", SMTPPort: 1025, Insecure: true, PasswordHelp: "the password in Proton Mail Bridge › Mailbox details, and that Bridge is running", SavesSent: true},
		Steps:       []string{"Install and open Proton Mail Bridge (paid plans)", "Open your account › Mailbox details", "Use the password Bridge shows, not your Proton password."},
		Placeholder: "you@proton.me",
	},
	{
		ID: CustomProvider, Name: "IMAP", Password: "password",
		Steps:       []string{"Use the IMAP and SMTP servers your provider documents", "Ports 993 and 465 use TLS; other ports must offer STARTTLS", "Many providers want an app password rather than your login."},
		Placeholder: "you@example.com",
	},
}

// MailProviders lists the providers poste signs in to with a password, in
// the order the add-account menu shows them.
func MailProviders() []MailProvider { return mailProviders }

// MailProviderFor returns the password provider with that ID; the empty ID
// is Gmail.
func MailProviderFor(id string) (MailProvider, bool) {
	if id == "" {
		id = GmailProvider
	}
	for _, p := range mailProviders {
		if p.ID == id {
			return p, true
		}
	}
	return MailProvider{}, false
}

// ParseServer reads "host:port", or a bare host given the port its protocol
// uses with TLS.
func ParseServer(text string, defaultPort int) (string, int, error) {
	if strings.ContainsAny(text, "\r\n\x00") {
		return "", 0, fmt.Errorf("%q has no valid host", text)
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", 0, fmt.Errorf("enter a server")
	}
	host, portText, err := net.SplitHostPort(text)
	port := defaultPort
	if err != nil {
		if strings.HasPrefix(text, "[") && strings.HasSuffix(text, "]") {
			host = text[1 : len(text)-1]
			if net.ParseIP(host) == nil {
				return "", 0, fmt.Errorf("%q has no valid host", text)
			}
		} else {
			if strings.ContainsAny(text, ":[]") {
				return "", 0, fmt.Errorf("%q is not host:port", text)
			}
			host = text
		}
	} else {
		p, err := strconv.Atoi(portText)
		if err != nil || p < 1 || p > 65535 {
			return "", 0, fmt.Errorf("%q has no valid port", text)
		}
		port = p
	}
	if !validServerHost(host) {
		return "", 0, fmt.Errorf("%q has no valid host", text)
	}
	return host, port, nil
}

func validServerHost(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	if net.ParseIP(host) != nil {
		return true
	}
	for i := 0; i < len(host); i++ {
		c := host[i]
		if c <= ' ' || c >= 0x7f || c == '/' || c == '\\' || c == ':' || c == '[' || c == ']' || c == '@' || c == '?' || c == '#' {
			return false
		}
	}
	return true
}

// MailServer is where this account's mail is read and sent, for accounts
// that sign in with a password.
func (a Identity) MailServer() mailbox.Server {
	if a.Provider == CustomProvider {
		return mailbox.Server{
			Name:         a.IMAPHost,
			IMAPHost:     a.IMAPHost,
			IMAPPort:     a.IMAPPort,
			IMAPSecurity: a.IMAPSecurity,
			SMTPHost:     a.SMTPHost,
			SMTPPort:     a.SMTPPort,
			SMTPSecurity: a.SMTPSecurity,
		}
	}
	p, _ := MailProviderFor(a.Provider)
	return p.Server
}
