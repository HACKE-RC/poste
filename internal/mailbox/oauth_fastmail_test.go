package mailbox

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"strings"
	"testing"

	"github.com/emersion/go-imap/client"
	"golang.org/x/oauth2"
)

func fastmailTestServer() Server {
	return Server{Name: "Fastmail", IMAPHost: "imap.fastmail.com", IMAPPort: 993, SMTPHost: "smtp.fastmail.com", SMTPPort: 465, SavesSent: true}
}

func assertFastmailAuthError(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, ErrAuthentication) {
		t.Fatalf("expected authentication error, got %v", err)
	}
	text := strings.ToLower(err.Error())
	if !strings.Contains(text, "reconnect") || !strings.Contains(text, "fastmail") || strings.Contains(text, "password") || strings.Contains(text, "fixture-") {
		t.Fatalf("unsafe or misleading authentication error: %v", err)
	}
}

func TestFastmailIMAPBearerSessionsAndCapabilities(t *testing.T) {
	for _, announce := range []bool{true, false} {
		t.Run(fmt.Sprint(announce), func(t *testing.T) {
			g, log, _ := oauthIMAPFixture(t, "fastmail", false, announce)
			for _, session := range []*gmailSession{&g.listing, &g.reader, &g.background} {
				if err := g.withSession(context.Background(), session, func(c *client.Client) error {
					if ok, err := c.Support("IDLE"); err != nil || !ok {
						return fmt.Errorf("Fastmail capabilities lost: %v", err)
					}
					return c.Noop()
				}); err != nil {
					t.Fatal(err)
				}
			}
			// A discarded connection must authenticate with a fresh token too.
			cutoff := errors.New("fixture discards connection")
			_ = g.withClient(func(*client.Client) error { return cutoff })
			if err := g.withClient(func(c *client.Client) error { return c.Noop() }); err != nil {
				t.Fatal(err)
			}
			commands, payloads := log.snapshot()
			if len(payloads) != 4 {
				t.Fatalf("expected four independently authenticated sessions, got %d", len(payloads))
			}
			for i, payload := range payloads {
				want := fmt.Sprintf("n,,\x01host=imap.fastmail.com\x01port=993\x01auth=Bearer fixture-access-%d\x01\x01", i+1)
				if payload != want {
					t.Error("IMAP sent a stale token or incorrect OAUTHBEARER resource binding")
				}
			}
			for _, command := range commands {
				if strings.HasPrefix(command, "LOGIN ") || strings.Contains(command, "XOAUTH2") || (announce && command == "CAPABILITY") {
					t.Errorf("unexpected Fastmail authentication command: %s", command)
				}
			}
		})
	}
}

func TestFastmailIMAPBearerRejectionDoesNotDowngrade(t *testing.T) {
	g, log, _ := oauthIMAPFixture(t, "fastmail", true, true)
	assertFastmailAuthError(t, g.withClient(func(c *client.Client) error { return c.Noop() }))
	commands, _ := log.snapshot()
	if strings.Join(commands, ";") != "AUTHENTICATE OAUTHBEARER" {
		t.Fatalf("rejected Fastmail OAuth attempted another command: %v", commands)
	}
}

func TestFastmailSMTPBearerReadOnlyVerifyAndFreshSend(t *testing.T) {
	g, log, _ := oauthSMTPFixture(t, "fastmail", false)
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
	if !strings.Contains(strings.Join(commands, ";"), "MAIL;RCPT;DATA;QUIT") || len(payloads) != 3 {
		t.Fatalf("SMTP submission did not authenticate separately: %v", commands)
	}
	for i, payload := range payloads {
		want := fmt.Sprintf("n,,\x01host=smtp.fastmail.com\x01port=465\x01auth=Bearer fixture-access-%d\x01\x01", i+1)
		if payload != want {
			t.Error("SMTP sent a stale token or incorrect OAUTHBEARER resource binding")
		}
	}
}

func TestFastmailSMTPBearerRejectionDoesNotSubmit(t *testing.T) {
	g, log, _ := oauthSMTPFixture(t, "fastmail", true)
	assertFastmailAuthError(t, g.VerifySMTP())
	assertFastmailAuthError(t, g.Send(Draft{To: "recipient@example.invalid", Body: "Synthetic fixture"}))
	commands, _ := log.snapshot()
	for _, command := range commands {
		if command != "EHLO" && command != "AUTH" && command != "*" && command != "QUIT" {
			t.Fatalf("rejected OAuth attempted mail submission: %s", command)
		}
	}
}

func TestFastmailBearerRefusesUnsafeTransportBeforeTokenLookup(t *testing.T) {
	for _, server := range []smtp.ServerInfo{
		{Name: "smtp.fastmail.com", TLS: false, Auth: []string{"OAUTHBEARER"}},
		{Name: "localhost", TLS: false, Auth: []string{"OAUTHBEARER"}},
		{Name: "smtp.example.invalid", TLS: true, Auth: []string{"OAUTHBEARER"}},
		{Name: "smtp.fastmail.com", TLS: true, Auth: []string{"XOAUTH2", "PLAIN", "LOGIN"}},
	} {
		source := &googleTestTokens{}
		auth := &fastmailSMTPAuth{source: source, port: 465}
		_, payload, err := auth.Start(&server)
		assertFastmailAuthError(t, err)
		if payload != nil || source.calls.Load() != 0 {
			t.Fatal("unsafe SMTP transport fetched or exposed a token")
		}
	}
	for _, wrongHost := range []bool{false, true} {
		g, log, source := oauthIMAPFixture(t, "fastmail", false, true)
		if wrongHost {
			g.Server.IMAPHost = "imap.example.invalid"
			assertFastmailAuthError(t, g.withClient(func(c *client.Client) error { return c.Noop() }))
		} else {
			conn, peer := net.Pipe()
			assertFastmailAuthError(t, g.signInOAuth(new(client.Client), conn))
			conn.Close()
			peer.Close()
		}
		commands, payloads := log.snapshot()
		if source.calls.Load() != 0 || len(commands) != 0 || len(payloads) != 0 {
			t.Fatal("unsafe IMAP transport fetched or exposed a token")
		}
	}
}

func TestFastmailBearerRejectsUnsafeTokenWithoutLeakingSource(t *testing.T) {
	for _, token := range []string{"", "fixture\x01auth=Bearer injected", "fixture\r\nMAIL FROM:<injected>", "fixture token", "fixture\x00token", "fixture\x7ftoken", "fixtureétoken"} {
		source := &googleTestTokens{token: &oauth2.Token{AccessToken: token}}
		payload, err := fastmailAuthPayload(source, "imap.fastmail.com", 993)
		assertFastmailAuthError(t, err)
		if payload != nil {
			t.Fatal("unsafe bearer token was exposed in a SASL payload")
		}
	}
	for _, source := range []oauth2.TokenSource{nil, &googleTestTokens{err: errors.New("fixture-source-secret")}, oauth2.StaticTokenSource(nil)} {
		payload, err := fastmailAuthPayload(source, "smtp.fastmail.com", 465)
		assertFastmailAuthError(t, err)
		if payload != nil {
			t.Fatal("token source failure exposed a SASL payload")
		}
	}
}
