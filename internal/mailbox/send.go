package mailbox

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
)

func (g *Gmail) Send(d Draft) error {
	data, recipients, err := Encode(g.Email, d)
	if err != nil {
		return err
	}
	defer g.listings.invalidateSearches()
	server := g.server()
	c, err := g.openSMTP(server)
	if err != nil {
		return err
	}
	defer c.Close()
	if err = smtpAuth(c, g.smtpUsername(), g.smtpPassword(), server.SMTPHost); err != nil {
		return smtpAuthError(server)
	}
	if err = c.Mail(g.Email); err != nil {
		return err
	}
	for _, r := range recipients {
		if err = c.Rcpt(r); err != nil {
			return err
		}
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err = w.Write(data); err != nil {
		return fmt.Errorf("%w: check Sent before retrying: %v", ErrDeliveryUncertain, err)
	}
	if err = w.Close(); err != nil {
		return fmt.Errorf("%w: check Sent before retrying: %v", ErrDeliveryUncertain, err)
	}
	// DATA acceptance is success; a later QUIT or Sent-copy failure must not
	// report delivery failure or encourage a duplicate send.
	_ = c.Quit()
	if g.shouldAppendSent(server) {
		g.appendSent(data)
	}
	return nil
}

// VerifySMTP checks that the configured SMTP server accepts TLS/STARTTLS and
// the account's SMTP credentials without sending any mail.
func (g *Gmail) VerifySMTP() error {
	server := g.server()
	c, err := g.openSMTP(server)
	if err != nil {
		return err
	}
	defer c.Close()
	if err = smtpAuth(c, g.smtpUsername(), g.smtpPassword(), server.SMTPHost); err != nil {
		return smtpAuthError(server)
	}
	_ = c.Quit()
	return nil
}

func smtpAuthError(server Server) error {
	host := server.SMTPHost
	if host == "" {
		host = server.Name
	}
	if server.PasswordHelp != "" {
		return fmt.Errorf("%s rejected SMTP sign-in; check %s", host, server.PasswordHelp)
	}
	return fmt.Errorf("%s rejected SMTP sign-in; check your SMTP username and password", host)
}

func smtpAuth(c *smtp.Client, user, password, host string) error {
	_, ext := c.Extension("AUTH")
	var hasPlain, hasLogin bool
	for mech := range strings.FieldsSeq(strings.ToUpper(ext)) {
		switch mech {
		case "PLAIN":
			hasPlain = true
		case "LOGIN":
			hasLogin = true
		}
	}
	if hasPlain || !hasLogin {
		err := c.Auth(smtp.PlainAuth("", user, password, host))
		if err == nil || !hasLogin {
			return err
		}
	}
	return c.Auth(&smtpLoginAuth{username: user, password: password, host: host})
}

type smtpLoginAuth struct {
	username string
	password string
	host     string
	step     int
}

func (a *smtpLoginAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	if !server.TLS && !isLoopbackHost(server.Name) {
		return "", nil, errors.New("unencrypted connection")
	}
	if server.Name != a.host {
		return "", nil, errors.New("wrong host name")
	}
	return "LOGIN", nil, nil
}

func (a *smtpLoginAuth) Next(fromServer []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	prompt := strings.ToLower(strings.TrimSpace(string(fromServer)))
	switch {
	case strings.Contains(prompt, "user"):
		a.step = 1
		return []byte(a.username), nil
	case strings.Contains(prompt, "pass"):
		a.step = 2
		return []byte(a.password), nil
	}
	switch a.step {
	case 0:
		a.step = 1
		return []byte(a.username), nil
	case 1:
		a.step = 2
		return []byte(a.password), nil
	default:
		return nil, errors.New("unexpected SMTP LOGIN challenge")
	}
}

// shouldAppendSent reports whether mail sent through an external SMTP relay
// (different mail provider than IMAP) needs an explicit IMAP APPEND to Sent.
func (g *Gmail) shouldAppendSent(server Server) bool {
	if g.Server.IMAPHost == "" || g.Server.SMTPHost == "" {
		return false
	}
	return !sameMailDomain(server.IMAPHost, server.SMTPHost)
}

func sameMailDomain(a, b string) bool {
	return mailHostBase(a) == mailHostBase(b)
}

func mailHostBase(host string) string {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if net.ParseIP(h) != nil {
		return h
	}
	prefixes := []string{"imap.", "smtp.", "mail.", "mx.", "submission.", "outbound.", "send."}
	for {
		trimmed := false
		for _, p := range prefixes {
			if rest, ok := strings.CutPrefix(h, p); ok && strings.Contains(rest, ".") {
				h = rest
				trimmed = true
				break
			}
		}
		if !trimmed {
			break
		}
	}
	return h
}

func (g *Gmail) sentFolder() string {
	g.folderMu.Lock()
	sent := g.sent
	g.folderMu.Unlock()
	if sent != "" {
		return sent
	}
	folders, err := g.Folders()
	if err != nil {
		return ""
	}
	for _, f := range folders {
		if f.Role == FolderSent {
			return f.Path
		}
	}
	return ""
}

func (g *Gmail) appendSent(data []byte) {
	sent := g.sentFolder()
	if sent == "" {
		return
	}
	_ = g.withClient(func(c *client.Client) error {
		return c.Append(sent, []string{imap.SeenFlag}, time.Now(), bytes.NewReader(data))
	})
}

// openSMTP connects to the account's SMTP server. Ports other than 465 start
// in plain text and must upgrade with STARTTLS before the password is sent.
func (g *Gmail) openSMTP(server Server) (*smtp.Client, error) {
	addr := net.JoinHostPort(server.SMTPHost, strconv.Itoa(server.SMTPPort))
	var conn net.Conn
	var err error
	useTLS := useImplicitTLS(server.SMTPPort, server.SMTPSecurity)
	if useTLS {
		conn, err = g.dialServer(addr, server.SMTPHost, server)
	} else {
		conn, err = g.dialPlain(addr)
	}
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", server.SMTPHost, err)
	}
	_ = conn.SetDeadline(time.Now().Add(45 * time.Second))
	c, err := smtp.NewClient(conn, server.SMTPHost)
	if err != nil {
		conn.Close()
		return nil, err
	}
	if !useTLS {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			c.Close()
			return nil, fmt.Errorf("%s does not offer STARTTLS on port %d; poste will not send your password unencrypted", server.SMTPHost, server.SMTPPort)
		}
		if err = c.StartTLS(server.tlsConfig(server.SMTPHost)); err != nil {
			c.Close()
			return nil, fmt.Errorf("secure %s connection: %w", server.SMTPHost, err)
		}
	}
	return c, nil
}
