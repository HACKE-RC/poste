package mailbox

import (
	"bytes"
	"crypto/rand"

	"encoding/hex"
	"fmt"
	"mime"
	"mime/quotedprintable"

	"net/mail"
	"net/smtp"
	"strings"
	"time"
)

func Encode(from string, d Draft) ([]byte, []string, error) {
	for _, s := range []string{from, d.To, d.Subject, d.InReplyTo} {
		if strings.ContainsAny(s, "\r\n") {
			return nil, nil, fmt.Errorf("mail headers cannot contain line breaks")
		}
	}
	sender, err := mail.ParseAddress(from)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid sender")
	}
	addresses, err := mail.ParseAddressList(d.To)
	if err != nil || len(addresses) == 0 {
		return nil, nil, fmt.Errorf("enter a valid recipient email address")
	}
	if strings.TrimSpace(d.Body) == "" {
		return nil, nil, fmt.Errorf("message body is empty")
	}
	recipients := []string{}
	to := []string{}
	for _, a := range addresses {
		recipients = append(recipients, a.Address)
		to = append(to, a.String())
	}
	var b bytes.Buffer
	id := make([]byte, 16)
	if _, err = rand.Read(id); err != nil {
		return nil, nil, err
	}
	fmt.Fprintf(&b, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <%s@poste.local>\r\n", sender.String(), strings.Join(to, ", "), mime.QEncoding.Encode("utf-8", d.Subject), time.Now().Format(time.RFC1123Z), hex.EncodeToString(id))
	if d.InReplyTo != "" {
		ref := "<" + strings.Trim(d.InReplyTo, "<>") + ">"
		fmt.Fprintf(&b, "In-Reply-To: %s\r\nReferences: %s\r\n", ref, ref)
	}
	b.WriteString("MIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n")
	qw := quotedprintable.NewWriter(&b)
	if _, err = qw.Write([]byte(d.Body)); err != nil {
		return nil, nil, err
	}
	if err = qw.Close(); err != nil {
		return nil, nil, err
	}
	return b.Bytes(), recipients, nil
}
func (g *Gmail) Send(d Draft) error {
	data, recipients, err := Encode(g.Email, d)
	if err != nil {
		return err
	}
	conn, err := g.dial("smtp.gmail.com:465", "smtp.gmail.com")
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(45 * time.Second))
	c, err := smtp.NewClient(conn, "smtp.gmail.com")
	if err != nil {
		return err
	}
	defer c.Close()
	if err = c.Auth(smtp.PlainAuth("", g.Email, g.Password, "smtp.gmail.com")); err != nil {
		return fmt.Errorf("Gmail rejected SMTP sign-in; check your app password")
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
		return fmt.Errorf("delivery uncertain; check Sent before retrying: %w", err)
	}
	if err = w.Close(); err != nil {
		return fmt.Errorf("delivery uncertain; check Sent before retrying: %w", err)
	}
	// DATA acceptance is success; a later QUIT failure must not encourage a duplicate.
	_ = c.Quit()
	return nil
}
