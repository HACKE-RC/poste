package mailbox

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emersion/go-imap/client"
	"golang.org/x/oauth2"
)

type googleTestTokens struct {
	calls atomic.Int32
	token *oauth2.Token
	err   error
}

func (s *googleTestTokens) Token() (*oauth2.Token, error) {
	n := s.calls.Add(1)
	if s.token != nil || s.err != nil {
		return s.token, s.err
	}
	return &oauth2.Token{AccessToken: fmt.Sprintf("fixture-access-%d", n)}, nil
}

type googleProtocolLog struct {
	mu       sync.Mutex
	commands []string
	payloads []string
}

func (s *googleProtocolLog) command(command string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.commands = append(s.commands, command)
}

func (s *googleProtocolLog) payload(payload string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.payloads = append(s.payloads, payload)
}

func (s *googleProtocolLog) snapshot() ([]string, []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.commands...), append([]string(nil), s.payloads...)
}

func serveGoogleProtocol(t *testing.T, handle func(net.Conn)) func(string) (net.Conn, error) {
	t.Helper()
	listener, dial := testTLS(t)
	var connections sync.WaitGroup
	accepting := make(chan struct{})
	go func() {
		defer close(accepting)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			connections.Go(func() {
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
				handle(conn)
			})
		}
	}()
	t.Cleanup(func() {
		listener.Close()
		<-accepting
		connections.Wait()
	})
	return dial
}

func oauthIMAPFixture(t *testing.T, provider string, reject, announce bool) (*Gmail, *googleProtocolLog, *googleTestTokens) {
	t.Helper()
	mechanism, failureReply, capabilities := "XOAUTH2", "\r\n", "IMAP4rev1 X-GM-EXT-1"
	if provider == "fastmail" {
		mechanism, failureReply, capabilities = "OAUTHBEARER", "AQ==\r\n", "IMAP4rev1 IDLE"
	}
	log := &googleProtocolLog{}
	dial := serveGoogleProtocol(t, func(conn net.Conn) {
		fmt.Fprint(conn, "* OK Gimap ready for requests\r\n")
		r := bufio.NewReader(conn)
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			tag, command, _ := strings.Cut(strings.TrimSuffix(line, "\r\n"), " ")
			log.command(command)
			switch command {
			case "AUTHENTICATE " + mechanism:
				fmt.Fprint(conn, "+ \r\n")
				payload, err := r.ReadString('\n')
				if err != nil {
					return
				}
				decoded, err := base64.StdEncoding.DecodeString(strings.TrimSuffix(payload, "\r\n"))
				if err != nil {
					t.Error("invalid IMAP OAuth encoding")
					return
				}
				log.payload(string(decoded))
				if reject {
					fmt.Fprintf(conn, "+ %s\r\n", base64.StdEncoding.EncodeToString([]byte(`{"status":"401","private":"fixture-server-secret"}`)))
					response, err := r.ReadString('\n')
					if err != nil || response != failureReply {
						t.Error("IMAP error challenge received the wrong SASL response")
						return
					}
					fmt.Fprintf(conn, "%s NO [AUTHENTICATIONFAILED] fixture-server-secret\r\n", tag)
					continue
				}
				if announce {
					fmt.Fprintf(conn, "* CAPABILITY %s\r\n", capabilities)
				}
				fmt.Fprintf(conn, "%s OK authenticated\r\n", tag)
			case "CAPABILITY":
				fmt.Fprintf(conn, "* CAPABILITY %s\r\n%s OK capabilities\r\n", capabilities, tag)
			case "NOOP":
				fmt.Fprintf(conn, "%s OK completed\r\n", tag)
			case "LOGOUT":
				fmt.Fprintf(conn, "* BYE\r\n%s OK bye\r\n", tag)
				return
			default:
				t.Errorf("unexpected IMAP command: %s", command)
				fmt.Fprintf(conn, "%s BAD unexpected\r\n", tag)
			}
		}
	})
	tokens := &googleTestTokens{}
	g := &Gmail{Email: "fixture@example.invalid", Password: "must-not-be-used", TokenSource: tokens, dialTLS: dial}
	if provider == "fastmail" {
		g.OAuthProvider, g.Server = provider, fastmailTestServer()
	}
	t.Cleanup(g.Close)
	return g, log, tokens
}

func TestGoogleIMAPXOAUTH2SessionsReconnectAndCapabilities(t *testing.T) {
	g, log, tokens := oauthIMAPFixture(t, "", false, true)
	cutoff := errors.New("fixture closes session")
	if err := g.withClient(func(c *client.Client) error {
		if err := c.Noop(); err != nil {
			return err
		}
		return cutoff
	}); !errors.Is(err, cutoff) {
		t.Fatal(err)
	}
	for _, session := range []*gmailSession{&g.listing, &g.reader, &g.background} {
		if err := g.withSession(context.Background(), session, func(c *client.Client) error {
			if ok, err := c.Support("X-GM-EXT-1"); err != nil || !ok {
				return fmt.Errorf("capabilities lost: %v", err)
			}
			return c.Noop()
		}); err != nil {
			t.Fatal(err)
		}
	}
	commands, payloads := log.snapshot()
	if tokens.calls.Load() != 4 || len(payloads) != 4 {
		t.Fatalf("token calls=%d, authentications=%d", tokens.calls.Load(), len(payloads))
	}
	for i, payload := range payloads {
		want := fmt.Sprintf("user=fixture@example.invalid\x01auth=Bearer fixture-access-%d\x01\x01", i+1)
		if payload != want {
			t.Error("IMAP used the wrong XOAUTH2 payload")
		}
	}
	for _, command := range commands {
		if command == "CAPABILITY" || strings.HasPrefix(command, "LOGIN ") {
			t.Errorf("extra authentication round trip: %s", command)
		}
	}
}

func TestGoogleIMAPXOAUTH2CapabilityFallback(t *testing.T) {
	g, log, _ := oauthIMAPFixture(t, "", false, false)
	if err := g.withClient(func(c *client.Client) error { return c.Noop() }); err != nil {
		t.Fatal(err)
	}
	commands, _ := log.snapshot()
	if strings.Join(commands, ";") != "AUTHENTICATE XOAUTH2;CAPABILITY;NOOP" {
		t.Fatalf("unexpected IMAP round trips: %v", commands)
	}
}

func assertGoogleAuthError(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, ErrAuthentication) {
		t.Fatalf("expected authentication error, got %v", err)
	}
	text := strings.ToLower(err.Error())
	if !strings.Contains(text, "reconnect") || !strings.Contains(text, "google") || strings.Contains(text, "password") || strings.Contains(text, "fixture-") {
		t.Fatalf("unsafe or misleading authentication error: %v", err)
	}
}

func TestGoogleIMAPXOAUTH2RejectionDoesNotDowngrade(t *testing.T) {
	g, log, _ := oauthIMAPFixture(t, "", true, true)
	assertGoogleAuthError(t, g.withClient(func(c *client.Client) error { return c.Noop() }))
	commands, _ := log.snapshot()
	if strings.Join(commands, ";") != "AUTHENTICATE XOAUTH2" {
		t.Fatalf("rejected OAuth tried another command: %v", commands)
	}
}

func oauthSMTPFixture(t *testing.T, provider string, reject bool) (*Gmail, *googleProtocolLog, *googleTestTokens) {
	t.Helper()
	wantMechanism, failureReply := "XOAUTH2", "\r\n"
	if provider == "fastmail" {
		wantMechanism, failureReply = "OAUTHBEARER", "AQ==\r\n"
	}
	log := &googleProtocolLog{}
	dial := serveGoogleProtocol(t, func(conn net.Conn) {
		fmt.Fprint(conn, "220 fixture ESMTP\r\n")
		r := bufio.NewReader(conn)
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			command := strings.TrimSuffix(line, "\r\n")
			verb, arg, _ := strings.Cut(command, " ")
			log.command(verb)
			switch verb {
			case "EHLO":
				fmt.Fprintf(conn, "250-fixture\r\n250 AUTH %s PLAIN LOGIN\r\n", wantMechanism)
			case "AUTH":
				mechanism, payload, _ := strings.Cut(arg, " ")
				if mechanism != wantMechanism {
					t.Errorf("OAuth downgraded to %s", mechanism)
					return
				}
				decoded, err := base64.StdEncoding.DecodeString(payload)
				if err != nil {
					t.Error("invalid SMTP OAuth encoding")
					return
				}
				log.payload(string(decoded))
				if reject {
					fmt.Fprintf(conn, "334 %s\r\n", base64.StdEncoding.EncodeToString([]byte(`{"status":"401","private":"fixture-server-secret"}`)))
					response, err := r.ReadString('\n')
					if err != nil || response != failureReply {
						t.Error("SMTP error challenge received the wrong SASL response")
						return
					}
					fmt.Fprint(conn, "535 fixture-server-secret\r\n")
				} else {
					fmt.Fprint(conn, "235 authenticated\r\n")
				}
			case "MAIL", "RCPT":
				fmt.Fprint(conn, "250 OK\r\n")
			case "DATA":
				fmt.Fprint(conn, "354 continue\r\n")
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					if line == ".\r\n" {
						break
					}
				}
				fmt.Fprint(conn, "250 accepted\r\n")
			case "*":
				fmt.Fprint(conn, "501 cancelled\r\n")
			case "QUIT":
				fmt.Fprint(conn, "221 bye\r\n")
				return
			default:
				t.Errorf("unexpected SMTP command: %s", verb)
				return
			}
		}
	})
	tokens := &googleTestTokens{}
	g := &Gmail{Email: "fixture@example.invalid", Password: "must-not-be-used", TokenSource: tokens, dialTLS: dial}
	if provider == "fastmail" {
		g.OAuthProvider, g.Server = provider, fastmailTestServer()
	}
	return g, log, tokens
}

func TestGoogleSMTPXOAUTH2VerifyAndSendFreshTokens(t *testing.T) {
	g, log, tokens := oauthSMTPFixture(t, "", false)
	if tokens.calls.Load() != 0 {
		t.Fatal("token fetched before authentication")
	}
	for range 2 {
		if err := g.VerifySMTP(); err != nil {
			t.Fatal(err)
		}
	}
	commands, _ := log.snapshot()
	for _, command := range commands {
		if command != "EHLO" && command != "AUTH" && command != "QUIT" {
			t.Fatalf("VerifySMTP attempted mail submission: %s", command)
		}
	}
	if err := g.Send(Draft{To: "recipient@example.invalid", Subject: "Synthetic fixture", Body: "Fixture body"}); err != nil {
		t.Fatal(err)
	}
	commands, payloads := log.snapshot()
	if tokens.calls.Load() != 3 || len(payloads) != 3 {
		t.Fatalf("token calls=%d authentications=%d", tokens.calls.Load(), len(payloads))
	}
	for i, payload := range payloads {
		if payload != fmt.Sprintf("user=fixture@example.invalid\x01auth=Bearer fixture-access-%d\x01\x01", i+1) {
			t.Error("SMTP used the wrong XOAUTH2 payload")
		}
	}
	if !strings.Contains(strings.Join(commands, ";"), "MAIL;RCPT;DATA;QUIT") {
		t.Fatalf("Send did not complete delivery: %v", commands)
	}
}

func TestGoogleSMTPXOAUTH2RejectionDoesNotDowngrade(t *testing.T) {
	g, log, tokens := oauthSMTPFixture(t, "", true)
	assertGoogleAuthError(t, g.VerifySMTP())
	assertGoogleAuthError(t, g.Send(Draft{To: "recipient@example.invalid", Body: "Synthetic fixture"}))
	commands, payloads := log.snapshot()
	if tokens.calls.Load() != 2 || len(payloads) != 2 {
		t.Fatal("rejected authentication retried or reused a token")
	}
	for _, command := range commands {
		if command != "EHLO" && command != "AUTH" && command != "*" && command != "QUIT" {
			t.Fatalf("rejected OAuth attempted mail submission: %s", command)
		}
	}
}

func TestGoogleXOAUTH2RejectsUnsafeTokens(t *testing.T) {
	for _, token := range []string{"", "fixture\x01auth=Bearer injected", "fixture\r\nMAIL FROM:<injected>", "fixture token", "fixture\x00token", "fixture\x7ftoken", "fixtureétoken"} {
		t.Run(fmt.Sprintf("token-%x", []byte(token)), func(t *testing.T) {
			source := &googleTestTokens{token: &oauth2.Token{AccessToken: token}}
			if payload, err := googleAuthPayload(source, "fixture@example.invalid"); err == nil || payload != nil {
				t.Fatal("unsafe token accepted")
			}
		})
	}
	for _, source := range []oauth2.TokenSource{
		oauth2.TokenSource(&googleTestTokens{err: errors.New("fixture-source-secret")}),
		oauth2.TokenSource(oauth2.StaticTokenSource(nil)),
	} {
		_, err := googleAuthPayload(source, "fixture@example.invalid")
		assertGoogleAuthError(t, err)
	}
	for _, user := range []string{"", "fixture\x01auth=Bearer injected", "fixture\r\nuser"} {
		source := &googleTestTokens{}
		_, err := googleAuthPayload(source, user)
		assertGoogleAuthError(t, err)
		if source.calls.Load() != 0 {
			t.Fatal("invalid user fetched a token")
		}
	}
}

func TestGoogleSMTPXOAUTH2RefusesInsecureWrongHostOrUnsupportedAuth(t *testing.T) {
	for _, server := range []smtp.ServerInfo{
		{Name: "smtp.gmail.com", TLS: false, Auth: []string{"XOAUTH2"}},
		{Name: "localhost", TLS: false, Auth: []string{"XOAUTH2"}},
		{Name: "smtp.example.invalid", TLS: true, Auth: []string{"XOAUTH2"}},
		{Name: "smtp.gmail.com", TLS: true, Auth: []string{"PLAIN", "LOGIN"}},
	} {
		source := &googleTestTokens{}
		auth := &googleSMTPAuth{source: source, user: "fixture@example.invalid"}
		_, payload, err := auth.Start(&server)
		assertGoogleAuthError(t, err)
		if payload != nil || source.calls.Load() != 0 {
			t.Fatal("unsafe SMTP transport exposed or fetched a token")
		}
	}
}

func TestGoogleIMAPXOAUTH2RefusesPlaintextAndWrongHost(t *testing.T) {
	for _, wrongHost := range []bool{false, true} {
		t.Run(fmt.Sprint(wrongHost), func(t *testing.T) {
			g, log, tokens := oauthIMAPFixture(t, "", false, true)
			if wrongHost {
				g.Server = gmailServer
				g.Server.IMAPHost = "imap.example.invalid"
				assertGoogleAuthError(t, g.withClient(func(c *client.Client) error { return c.Noop() }))
			} else {
				conn, peer := net.Pipe()
				defer conn.Close()
				defer peer.Close()
				// The TLS check runs before the client is used or a token is fetched.
				assertGoogleAuthError(t, g.signInGoogle(new(client.Client), conn))
			}
			commands, payloads := log.snapshot()
			if tokens.calls.Load() != 0 || len(payloads) != 0 || len(commands) != 0 {
				t.Fatal("unsafe IMAP transport exposed or fetched a token")
			}
		})
	}
}
