package mailbox

import (
	"fmt"
	"net/smtp"
	"time"
)

func (g *Gmail) Send(d Draft) error {
	data, recipients, err := Encode(g.Email, d)
	if err != nil {
		return err
	}
	defer g.listings.invalidateSearches()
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
		return fmt.Errorf("%w: check Sent before retrying: %v", ErrDeliveryUncertain, err)
	}
	if err = w.Close(); err != nil {
		return fmt.Errorf("%w: check Sent before retrying: %v", ErrDeliveryUncertain, err)
	}
	// DATA acceptance is success; a later QUIT failure must not encourage a duplicate.
	_ = c.Quit()
	return nil
}
