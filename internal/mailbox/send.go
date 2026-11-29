package mailbox

import (
	"fmt"
	"net"
	"net/smtp"
	"strconv"
	"time"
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
	if err = c.Auth(smtp.PlainAuth("", g.Email, g.Password, server.SMTPHost)); err != nil {
		return fmt.Errorf("%s rejected SMTP sign-in; check your app password", server.Name)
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
	// DATA acceptance is success; a later QUIT failure must not encourage a duplicate.
	_ = c.Quit()
	return nil
}

// openSMTP connects to the account's SMTP server. Ports other than 465 start
// in plain text and must upgrade with STARTTLS before the password is sent.
func (g *Gmail) openSMTP(server Server) (*smtp.Client, error) {
	addr := net.JoinHostPort(server.SMTPHost, strconv.Itoa(server.SMTPPort))
	var conn net.Conn
	var err error
	if implicitTLS(server.SMTPPort) {
		conn, err = g.dialServer(addr, server.SMTPHost, server)
	} else {
		conn, err = g.dialPlain(addr)
	}
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", server.Name, err)
	}
	_ = conn.SetDeadline(time.Now().Add(45 * time.Second))
	c, err := smtp.NewClient(conn, server.SMTPHost)
	if err != nil {
		conn.Close()
		return nil, err
	}
	if !implicitTLS(server.SMTPPort) {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			c.Close()
			return nil, fmt.Errorf("%s does not offer STARTTLS on port %d; poste will not send your password unencrypted", server.Name, server.SMTPPort)
		}
		if err = c.StartTLS(server.tlsConfig(server.SMTPHost)); err != nil {
			c.Close()
			return nil, fmt.Errorf("secure %s connection: %w", server.Name, err)
		}
	}
	return c, nil
}
