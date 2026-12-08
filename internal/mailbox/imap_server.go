package mailbox

import (
	"crypto/tls"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-imap/client"
)

// Transport security modes for Server.IMAPSecurity and Server.SMTPSecurity.
// Empty defaults to implicit TLS on ports 993/465 and STARTTLS elsewhere.
const (
	SecurityAuto     = ""
	SecurityTLS      = "tls"
	SecuritySTARTTLS = "starttls"
)

// Server says where an IMAP account's mail lives and how to send it. The zero
// value is Gmail. Ports 993 and 465 speak TLS from the first byte unless
// IMAPSecurity/SMTPSecurity overrides them; STARTTLS ports start in plain text
// and must upgrade before signing in.
type Server struct {
	Name                       string // shown in messages, such as "iCloud"
	IMAPHost, SMTPHost         string
	IMAPPort, SMTPPort         int
	IMAPSecurity, SMTPSecurity string // "", "tls", or "starttls"
	// Insecure accepts a certificate no authority signed. Only Proton Mail
	// Bridge needs it: it serves a self-signed one on this machine.
	Insecure bool
	// PasswordHelp ends "Check …" after a rejected password, such as "your
	// app password at myaccount.google.com/apppasswords".
	PasswordHelp string
	// SavesSent says the provider files what its own SMTP server sends in
	// Sent, as Gmail, iCloud, Yahoo and Proton Mail Bridge do. Elsewhere poste
	// files the copy itself.
	SavesSent bool
}

var gmailServer = Server{Name: "Gmail", IMAPHost: "imap.gmail.com", IMAPPort: 993, SMTPHost: "smtp.gmail.com", SMTPPort: 465, PasswordHelp: "your app password at myaccount.google.com/apppasswords", SavesSent: true}

func (g *Gmail) server() Server {
	if g.Server.IMAPHost == "" {
		return gmailServer
	}
	s := g.Server
	if s.Name == "" {
		s.Name = s.IMAPHost
	}
	return s
}

// ProviderName is the mail service's name for messages, such as "Fastmail".
func (g *Gmail) ProviderName() string { return g.server().Name }

func implicitTLS(port int) bool { return port == 993 || port == 465 }

func useImplicitTLS(port int, security string) bool {
	switch strings.ToLower(strings.TrimSpace(security)) {
	case SecurityTLS:
		return true
	case SecuritySTARTTLS:
		return false
	default:
		return implicitTLS(port)
	}
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s Server) tlsConfig(host string) *tls.Config {
	// Only permit skipping certificate verification for local loopback bridges
	// (such as Proton Mail Bridge on 127.0.0.1); never for remote hosts.
	return &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12, InsecureSkipVerify: s.Insecure && isLoopbackHost(host)} //nolint:gosec // Loopback Bridge only
}

// dialPlain opens an unencrypted connection that STARTTLS will upgrade.
func (g *Gmail) dialPlain(addr string) (net.Conn, error) {
	if g.dialTLS != nil {
		return g.dialTLS(addr)
	}
	return net.DialTimeout("tcp", addr, 15*time.Second)
}

// openIMAP connects to the account's IMAP server, upgrading the connection
// with STARTTLS when its port does not start encrypted. Signing in over a
// connection that refused the upgrade would send the password in the clear,
// so that connection is closed instead.
func (g *Gmail) openIMAP() (*client.Client, net.Conn, error) {
	s := g.server()
	addr := net.JoinHostPort(s.IMAPHost, strconv.Itoa(s.IMAPPort))
	var conn net.Conn
	var err error
	useTLS := useImplicitTLS(s.IMAPPort, s.IMAPSecurity)
	if useTLS {
		conn, err = g.dialServer(addr, s.IMAPHost, s)
	} else {
		conn, err = g.dialPlain(addr)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("connect to %s: %w", s.Name, err)
	}
	_ = conn.SetDeadline(time.Now().Add(45 * time.Second))
	imapConn := conn
	if useTLS {
		imapConn = &greeted{Conn: conn}
	}
	c, err := client.New(imapConn)
	if err != nil {
		conn.Close()
		return nil, nil, err
	}
	if !useTLS {
		if ok, err := c.SupportStartTLS(); err != nil || !ok {
			c.Terminate()
			return nil, nil, fmt.Errorf("%s does not offer STARTTLS on port %d; poste will not send your password unencrypted", s.Name, s.IMAPPort)
		}
		if err = c.StartTLS(s.tlsConfig(s.IMAPHost)); err != nil {
			c.Terminate()
			return nil, nil, fmt.Errorf("secure %s connection: %w", s.Name, err)
		}
	}
	return c, conn, nil
}

func (g *Gmail) dialServer(addr, host string, s Server) (net.Conn, error) {
	if g.dialTLS != nil {
		return g.dialTLS(addr)
	}
	return tls.DialWithDialer(&net.Dialer{Timeout: 15 * time.Second}, "tcp", addr, s.tlsConfig(host))
}
