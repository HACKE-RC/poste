package mailbox

import (
	"crypto/tls"
	"fmt"
	"net"
	"net/smtp"
	"slices"
	"strings"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
	"github.com/emersion/go-imap/commands"
	"github.com/emersion/go-imap/responses"
	"golang.org/x/oauth2"
)

type oauthSpec struct {
	provider, capName, mechanism, imapHost, smtpHost string
	challengeAck                                     []byte
	payload                                          func(oauth2.TokenSource, string, string, int) ([]byte, error)
}

// Authentication errors deliberately exclude the token source's error and the
// server's response: either can contain credentials or private response bodies.
func oauthAuthError(provider string) error {
	return fmt.Errorf("%w; reconnect this account with %s", ErrAuthentication, provider)
}

func (s *oauthSpec) authError() error { return oauthAuthError(s.provider) }

var (
	googleOAuthSpec = oauthSpec{
		provider: "Google", capName: "Gmail", mechanism: "XOAUTH2",
		imapHost: "imap.gmail.com", smtpHost: "smtp.gmail.com", challengeAck: []byte{},
		payload: func(source oauth2.TokenSource, user, _ string, _ int) ([]byte, error) {
			return googleAuthPayload(source, user)
		},
	}
	fastmailOAuthSpec = oauthSpec{
		provider: "Fastmail", capName: "Fastmail", mechanism: "OAUTHBEARER",
		imapHost: "imap.fastmail.com", smtpHost: "smtp.fastmail.com", challengeAck: []byte{1},
		payload: func(source oauth2.TokenSource, _, host string, port int) ([]byte, error) {
			return fastmailAuthPayload(source, host, port)
		},
	}
)

func (g *Gmail) oauthSpec() *oauthSpec {
	switch g.OAuthProvider {
	case "", "google":
		return &googleOAuthSpec
	case "fastmail":
		return &fastmailOAuthSpec
	default:
		return nil
	}
}

func (g *Gmail) oauthAuthError() error {
	if spec := g.oauthSpec(); spec != nil {
		return spec.authError()
	}
	return oauthAuthError("its mail provider")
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

func googleAuthPayload(source oauth2.TokenSource, user string) ([]byte, error) {
	if user == "" || strings.ContainsFunc(user, func(r rune) bool { return r <= ' ' || r == 127 }) {
		return nil, oauthAuthError("Google")
	}
	token, err := oauthBearerToken(source)
	if err != nil {
		return nil, oauthAuthError("Google")
	}
	return []byte("user=" + user + "\x01auth=Bearer " + token + "\x01\x01"), nil
}

func fastmailAuthPayload(source oauth2.TokenSource, host string, port int) ([]byte, error) {
	if (host != "imap.fastmail.com" && host != "smtp.fastmail.com") || port <= 0 || port > 65535 {
		return nil, oauthAuthError("Fastmail")
	}
	token, err := oauthBearerToken(source)
	if err != nil {
		return nil, oauthAuthError("Fastmail")
	}
	// RFC 7628 with no authorization identity: Fastmail derives the mailbox
	// from the bearer token. Include the actual resource host and port.
	return fmt.Appendf(nil, "n,,\x01host=%s\x01port=%d\x01auth=Bearer %s\x01\x01", host, port, token), nil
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

type oauthSASL struct {
	spec       *oauthSpec
	challenged bool
}

func (a *oauthSASL) Start() (string, []byte, error) { return a.spec.mechanism, nil, nil }

func (a *oauthSASL) Next(_ []byte) ([]byte, error) {
	if a.challenged {
		return nil, a.spec.authError()
	}
	// Finish an error challenge with the mechanism's ack (empty for XOAUTH2,
	// control-A for RFC 7628 OAUTHBEARER), never a credential-bearing response.
	a.challenged = true
	return append([]byte{}, a.spec.challengeAck...), nil
}

func (g *Gmail) signInOAuth(c *client.Client, conn net.Conn) error {
	spec := g.oauthSpec()
	if spec == nil {
		return g.oauthAuthError()
	}
	return g.signInOAuthSpec(spec, c, conn)
}

func (g *Gmail) signInGoogle(c *client.Client, conn net.Conn) error {
	return g.signInOAuthSpec(&googleOAuthSpec, c, conn)
}

func (g *Gmail) signInOAuthSpec(spec *oauthSpec, c *client.Client, conn net.Conn) error {
	server := g.server()
	secure := c.IsTLS() // STARTTLS is tracked by the IMAP client.
	if tlsConn, ok := conn.(*tls.Conn); ok {
		secure = secure || tlsConn.ConnectionState().HandshakeComplete
	}
	if server.IMAPHost != spec.imapHost || !secure {
		return spec.authError()
	}
	payload, err := spec.payload(g.TokenSource, g.imapUsername(), server.IMAPHost, server.IMAPPort)
	if err != nil {
		return err
	}
	sasl := &oauthSASL{spec: spec}
	handler := &oauthIMAPAuth{Authenticate: &responses.Authenticate{
		Mechanism: sasl, InitialResponse: payload, RepliesCh: make(chan []byte, 10),
	}}
	// Do not query SASL-IR first: the ordinary continuation form works with
	// XOAUTH2/OAUTHBEARER endpoints and preserves the password path's saved RTT.
	status, err := c.Execute(&commands.Authenticate{Mechanism: spec.mechanism}, handler)
	if err != nil || status == nil || status.Err() != nil || sasl.challenged {
		return spec.authError()
	}
	c.SetState(imap.AuthenticatedState, nil)
	if !handler.announced {
		if _, err := c.Capability(); err != nil {
			return fmt.Errorf("could not read %s capabilities; try again", spec.capName)
		}
	}
	return nil
}

func (g *Gmail) oauthSMTPAuth(server Server) (smtp.Auth, error) {
	spec := g.oauthSpec()
	if spec == nil || server.SMTPHost != spec.smtpHost {
		return nil, g.oauthAuthError()
	}
	return &oauthSMTPAuth{oauthSASL: oauthSASL{spec: spec}, source: g.TokenSource, user: g.smtpUsername(), port: server.SMTPPort}, nil
}

type oauthSMTPAuth struct {
	oauthSASL
	source oauth2.TokenSource
	user   string
	port   int
}

func (a *oauthSMTPAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	// Unlike password auth's loopback exception, OAuth always requires TLS.
	if !server.TLS || server.Name != a.spec.smtpHost || !slices.ContainsFunc(server.Auth, func(m string) bool { return strings.EqualFold(m, a.spec.mechanism) }) {
		return "", nil, a.spec.authError()
	}
	payload, err := a.spec.payload(a.source, a.user, server.Name, a.port)
	if err != nil {
		return "", nil, err
	}
	return a.spec.mechanism, payload, nil
}

func (a *oauthSMTPAuth) Next(fromServer []byte, more bool) ([]byte, error) {
	if !more && !a.challenged {
		return nil, nil
	}
	return a.oauthSASL.Next(fromServer)
}

type googleSMTPAuth struct {
	source oauth2.TokenSource
	user   string
	oauthSMTPAuth
}

func (a *googleSMTPAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	a.oauthSMTPAuth = oauthSMTPAuth{oauthSASL: oauthSASL{spec: &googleOAuthSpec}, source: a.source, user: a.user}
	return a.oauthSMTPAuth.Start(server)
}

type fastmailSMTPAuth struct {
	source oauth2.TokenSource
	port   int
	oauthSMTPAuth
}

func (a *fastmailSMTPAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	a.oauthSMTPAuth = oauthSMTPAuth{oauthSASL: oauthSASL{spec: &fastmailOAuthSpec}, source: a.source, port: a.port}
	return a.oauthSMTPAuth.Start(server)
}
