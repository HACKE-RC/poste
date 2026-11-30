package mailbox

import (
	"crypto/tls"
	"fmt"
	"net"
	"net/smtp"
	"strconv"
	"strings"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
	"github.com/emersion/go-imap/commands"
	"github.com/emersion/go-imap/responses"
	"golang.org/x/oauth2"
)

func fastmailAuthError() error {
	return fmt.Errorf("%w; reconnect this account with Fastmail", ErrAuthentication)
}

func (g *Gmail) oauthAuthError() error {
	switch g.OAuthProvider {
	case "", "google":
		return googleAuthError()
	case "fastmail":
		return fastmailAuthError()
	default:
		return fmt.Errorf("%w; reconnect this account with its mail provider", ErrAuthentication)
	}
}

func (g *Gmail) signInOAuth(c *client.Client, conn net.Conn) error {
	switch g.OAuthProvider {
	case "", "google":
		return g.signInGoogle(c, conn)
	case "fastmail":
		return g.signInFastmail(c, conn)
	default:
		return g.oauthAuthError()
	}
}

func (g *Gmail) oauthSMTPAuth(server Server) (smtp.Auth, error) {
	switch g.OAuthProvider {
	case "", "google":
		if server.SMTPHost == "smtp.gmail.com" {
			return &googleSMTPAuth{source: g.TokenSource, user: g.smtpUsername()}, nil
		}
	case "fastmail":
		if server.SMTPHost == "smtp.fastmail.com" {
			return &fastmailSMTPAuth{source: g.TokenSource, port: server.SMTPPort}, nil
		}
	}
	return nil, g.oauthAuthError()
}

func fastmailAuthPayload(source oauth2.TokenSource, host string, port int) ([]byte, error) {
	if (host != "imap.fastmail.com" && host != "smtp.fastmail.com") || port <= 0 || port > 65535 {
		return nil, fastmailAuthError()
	}
	token, err := oauthBearerToken(source)
	if err != nil {
		return nil, fastmailAuthError()
	}
	// RFC 7628 with no authorization identity: Fastmail derives the mailbox
	// from the bearer token. Include the actual resource host and port.
	payload := make([]byte, 0, len(token)+len(host)+48)
	payload = append(payload, "n,,\x01host="...)
	payload = append(payload, host...)
	payload = append(payload, "\x01port="...)
	payload = strconv.AppendInt(payload, int64(port), 10)
	payload = append(payload, "\x01auth=Bearer "...)
	payload = append(payload, token...)
	payload = append(payload, '\x01', '\x01')
	return payload, nil
}

type fastmailSASL struct {
	challenged bool
	reply      [1]byte
}

func (a *fastmailSASL) Start() (string, []byte, error) {
	return "OAUTHBEARER", nil, nil
}

func (a *fastmailSASL) Next(_ []byte) ([]byte, error) {
	if a.challenged {
		return nil, fastmailAuthError()
	}
	// Unlike Google's XOAUTH2, RFC 7628 finishes an error challenge with
	// a single control-A, not an empty response or the bearer token again.
	a.challenged = true
	a.reply[0] = 1
	return a.reply[:], nil
}

func (g *Gmail) signInFastmail(c *client.Client, conn net.Conn) error {
	server := g.server()
	if server.IMAPHost != "imap.fastmail.com" {
		return fastmailAuthError()
	}
	secure := c.IsTLS()
	if tlsConn, ok := conn.(*tls.Conn); ok {
		secure = secure || tlsConn.ConnectionState().HandshakeComplete
	}
	if !secure {
		return fastmailAuthError()
	}
	payload, err := fastmailAuthPayload(g.TokenSource, server.IMAPHost, server.IMAPPort)
	if err != nil {
		return err
	}
	sasl := &fastmailSASL{}
	handler := &oauthIMAPAuth{Authenticate: &responses.Authenticate{
		Mechanism: sasl, InitialResponse: payload, RepliesCh: make(chan []byte, 10),
	}}
	status, err := c.Execute(&commands.Authenticate{Mechanism: "OAUTHBEARER"}, handler)
	if err != nil || status == nil || status.Err() != nil || sasl.challenged {
		return fastmailAuthError()
	}
	c.SetState(imap.AuthenticatedState, nil)
	if !handler.announced {
		if _, err := c.Capability(); err != nil {
			return fmt.Errorf("could not read Fastmail capabilities; try again")
		}
	}
	return nil
}

type fastmailSMTPAuth struct {
	fastmailSASL
	source oauth2.TokenSource
	port   int
}

func (a *fastmailSMTPAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	if !server.TLS || server.Name != "smtp.fastmail.com" {
		return "", nil, fastmailAuthError()
	}
	found := false
	for _, mechanism := range server.Auth {
		if strings.EqualFold(mechanism, "OAUTHBEARER") {
			found = true
			break
		}
	}
	if !found {
		return "", nil, fastmailAuthError()
	}
	payload, err := fastmailAuthPayload(a.source, server.Name, a.port)
	if err != nil {
		return "", nil, err
	}
	return "OAUTHBEARER", payload, nil
}

func (a *fastmailSMTPAuth) Next(fromServer []byte, more bool) ([]byte, error) {
	if !more {
		if a.challenged {
			return nil, fastmailAuthError()
		}
		return nil, nil
	}
	return a.fastmailSASL.Next(fromServer)
}
