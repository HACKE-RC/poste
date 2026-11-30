package mailbox

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"strings"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
	"github.com/emersion/go-imap/commands"
	"github.com/emersion/go-imap/responses"
	"golang.org/x/oauth2"
)

// Authentication errors deliberately exclude the token source's error and the
// server's response: either can contain credentials or private response bodies.
func googleAuthError() error {
	return fmt.Errorf("%w; reconnect this account with Google", ErrAuthentication)
}

func googleAuthPayload(source oauth2.TokenSource, user string) ([]byte, error) {
	if user == "" || strings.ContainsFunc(user, func(r rune) bool { return r <= ' ' || r == 127 }) {
		return nil, googleAuthError()
	}
	token, err := oauthBearerToken(source)
	if err != nil {
		return nil, googleAuthError()
	}
	return []byte("user=" + user + "\x01auth=Bearer " + token + "\x01\x01"), nil
}

func oauthBearerToken(source oauth2.TokenSource) (string, error) {
	if source == nil {
		return "", ErrAuthentication
	}
	token, err := source.Token()
	if err != nil || token == nil || token.AccessToken == "" {
		return "", ErrAuthentication
	}
	// RFC 6750 b64token; SASL separators and non-ASCII bytes are forbidden.
	for _, b := range token.AccessToken {
		if !(b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || strings.ContainsRune("-._~+/=", b)) {
			return "", ErrAuthentication
		}
	}
	return token.AccessToken, nil
}

// oauthIMAPAuth retains the untagged capabilities received during AUTHENTICATE
// just as signIn does for LOGIN, without a pre-auth CAPABILITY round trip.
// Replies and the SASL continuation exchange come from responses.Authenticate.
type oauthIMAPAuth struct {
	*responses.Authenticate
	announced bool
}

func (a *oauthIMAPAuth) Handle(resp imap.Resp) error {
	if name, _, ok := imap.ParseNamedResp(resp); ok && name == "CAPABILITY" {
		a.announced = true
	}
	return a.Authenticate.Handle(resp)
}

type googleSASL struct {
	challenged bool
}

func (a *googleSASL) Start() (string, []byte, error) {
	return "XOAUTH2", nil, nil
}

func (a *googleSASL) Next(_ []byte) ([]byte, error) {
	if a.challenged {
		return nil, errors.New("unexpected Google authentication challenge")
	}
	// Google sends a JSON error challenge. Finish that exchange with an empty
	// response, not a cancellation or another credential-bearing response.
	a.challenged = true
	return []byte{}, nil
}

func (g *Gmail) signInGoogle(c *client.Client, conn net.Conn) error {
	if g.server().IMAPHost != "imap.gmail.com" {
		return googleAuthError()
	}
	secure := c.IsTLS() // STARTTLS is tracked by the IMAP client.
	if tlsConn, ok := conn.(*tls.Conn); ok {
		secure = secure || tlsConn.ConnectionState().HandshakeComplete
	}
	if !secure {
		return googleAuthError()
	}
	payload, err := googleAuthPayload(g.TokenSource, g.imapUsername())
	if err != nil {
		return err
	}
	sasl := &googleSASL{}
	handler := &oauthIMAPAuth{Authenticate: &responses.Authenticate{
		Mechanism: sasl, InitialResponse: payload, RepliesCh: make(chan []byte, 10),
	}}
	// Do not query SASL-IR first: the ordinary continuation form works with
	// Google's XOAUTH2 endpoint and preserves the password path's saved RTT.
	status, err := c.Execute(&commands.Authenticate{Mechanism: "XOAUTH2"}, handler)
	if err != nil || status == nil || status.Err() != nil || sasl.challenged {
		return googleAuthError()
	}
	c.SetState(imap.AuthenticatedState, nil)
	if !handler.announced {
		if _, err := c.Capability(); err != nil {
			return errors.New("could not read Gmail capabilities; try again")
		}
	}
	return nil
}

type googleSMTPAuth struct {
	source     oauth2.TokenSource
	user       string
	challenged bool
}

func (a *googleSMTPAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	// Unlike password auth's loopback exception, OAuth always requires TLS.
	if !server.TLS || server.Name != "smtp.gmail.com" {
		return "", nil, googleAuthError()
	}
	found := false
	for _, mechanism := range server.Auth {
		if strings.EqualFold(mechanism, "XOAUTH2") {
			found = true
			break
		}
	}
	if !found {
		return "", nil, googleAuthError()
	}
	payload, err := googleAuthPayload(a.source, a.user)
	if err != nil {
		return "", nil, err
	}
	return "XOAUTH2", payload, nil
}

func (a *googleSMTPAuth) Next(_ []byte, more bool) ([]byte, error) {
	if !more && !a.challenged {
		return nil, nil
	}
	if a.challenged {
		return nil, googleAuthError()
	}
	a.challenged = true
	return []byte{}, nil
}
