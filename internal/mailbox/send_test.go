package mailbox

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/backend/memory"
	"github.com/emersion/go-imap/server"
)

type fakeSMTP struct {
	addr     string
	listener net.Listener
	mu       sync.Mutex
	authMech string
	authUser string
	authPass string
	mailFrom string
	rcptTo   []string
	data     string
	onData   func(data string) // runs when DATA ends, before the reply
}

func startFakeSMTP(t *testing.T, advertisedAuth, wantUser, wantPass string) *fakeSMTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSMTP{addr: ln.Addr().String(), listener: ln}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go f.handle(conn, advertisedAuth, wantUser, wantPass)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return f
}

func (f *fakeSMTP) handle(conn net.Conn, advertisedAuth, wantUser, wantPass string) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	r := bufio.NewReader(conn)
	write := func(s string) { _, _ = conn.Write([]byte(s + "\r\n")) }
	write("220 fake-smtp ESMTP")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		upper := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(upper, "EHLO "):
			write("250-fake-smtp")
			write("250 AUTH " + advertisedAuth)
		case strings.HasPrefix(upper, "AUTH PLAIN"):
			payload := strings.TrimSpace(line[len("AUTH PLAIN"):])
			if payload == "" {
				write("334 ")
				payload, err = r.ReadString('\n')
				if err != nil {
					return
				}
				payload = strings.TrimSpace(payload)
			}
			raw, _ := base64.StdEncoding.DecodeString(payload)
			parts := strings.Split(string(raw), "\x00")
			if len(parts) == 3 && parts[1] == wantUser && parts[2] == wantPass {
				f.mu.Lock()
				f.authMech, f.authUser, f.authPass = "PLAIN", parts[1], parts[2]
				f.mu.Unlock()
				write("235 Authentication succeeded")
			} else {
				write("535 Authentication failed")
			}
		case upper == "AUTH LOGIN":
			write("334 " + base64.StdEncoding.EncodeToString([]byte("Username:")))
			uLine, err := r.ReadString('\n')
			if err != nil {
				return
			}
			uBytes, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(uLine))
			write("334 " + base64.StdEncoding.EncodeToString([]byte("Password:")))
			pLine, err := r.ReadString('\n')
			if err != nil {
				return
			}
			pBytes, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(pLine))
			if string(uBytes) == wantUser && string(pBytes) == wantPass {
				f.mu.Lock()
				f.authMech, f.authUser, f.authPass = "LOGIN", string(uBytes), string(pBytes)
				f.mu.Unlock()
				write("235 Authentication succeeded")
			} else {
				write("535 Authentication failed")
			}
		case strings.HasPrefix(upper, "MAIL FROM:"):
			f.mu.Lock()
			f.mailFrom = strings.Trim(line[len("MAIL FROM:"):], "<> ")
			f.mu.Unlock()
			write("250 OK")
		case strings.HasPrefix(upper, "RCPT TO:"):
			f.mu.Lock()
			f.rcptTo = append(f.rcptTo, strings.Trim(line[len("RCPT TO:"):], "<> "))
			f.mu.Unlock()
			write("250 OK")
		case upper == "DATA":
			write("354 End data with <CR><LF>.<CR><LF>")
			var body strings.Builder
			for {
				dl, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if dl == ".\r\n" || dl == ".\n" {
					break
				}
				body.WriteString(dl)
			}
			f.mu.Lock()
			f.data = body.String()
			onData := f.onData
			f.mu.Unlock()
			if onData != nil {
				onData(body.String())
			}
			write("250 Queued")
		case upper == "QUIT":
			write("221 Bye")
			return
		default:
			write("250 OK")
		}
	}
}

func TestUseImplicitTLSHonorsExplicitSecurityMode(t *testing.T) {
	if !useImplicitTLS(2465, SecurityTLS) {
		t.Fatal("explicit tls on non-standard port 2465 did not use implicit TLS")
	}
	if useImplicitTLS(465, SecuritySTARTTLS) {
		t.Fatal("explicit starttls on port 465 still used implicit TLS")
	}
	if !useImplicitTLS(993, SecurityAuto) || !useImplicitTLS(465, SecurityAuto) {
		t.Fatal("auto mode lost implicit TLS on 993/465")
	}
	if useImplicitTLS(587, SecurityAuto) || useImplicitTLS(143, SecurityAuto) {
		t.Fatal("auto mode used implicit TLS on 587/143")
	}
}

func TestVerifySMTPAndSendWithSplitCredentialsAndAuthLogin(t *testing.T) {
	for _, mech := range []string{"PLAIN", "LOGIN"} {
		t.Run(mech, func(t *testing.T) {
			srv := startFakeSMTP(t, mech, "smtp-user", "smtp-secret")
			g := &Gmail{
				Email:        "user@example.com",
				Password:     "imap-password",
				IMAPUser:     "me@gmail.com",
				SMTPUser:     "smtp-user",
				SMTPPassword: "smtp-secret",
				Server: Server{
					Name:     "imap.gmail.com",
					IMAPHost: "imap.gmail.com",
					IMAPPort: 993,
					SMTPHost: "127.0.0.1",
					SMTPPort: 465,
				},
				dialTLS: func(string) (net.Conn, error) { return net.Dial("tcp", srv.addr) },
			}
			if err := g.VerifySMTP(); err != nil {
				t.Fatalf("VerifySMTP(%s) failed: %v", mech, err)
			}
			// Wrong SMTP password must be rejected cleanly.
			bad := &Gmail{
				Email:        g.Email,
				Password:     g.Password,
				IMAPUser:     g.IMAPUser,
				SMTPUser:     g.SMTPUser,
				SMTPPassword: "wrong",
				Server:       g.Server,
				dialTLS:      g.dialTLS,
			}
			if err := bad.VerifySMTP(); err == nil {
				t.Fatalf("VerifySMTP(%s) accepted wrong password", mech)
			}
			if err := g.Send(Draft{To: "alice@example.com", Subject: "Hello", Body: "Test body"}); err != nil {
				t.Fatalf("Send(%s) failed: %v", mech, err)
			}
			srv.mu.Lock()
			defer srv.mu.Unlock()
			if srv.authMech != mech || srv.authUser != "smtp-user" || srv.authPass != "smtp-secret" {
				t.Fatalf("SMTP auth = %s %q/%q", srv.authMech, srv.authUser, srv.authPass)
			}
			if srv.mailFrom != "user@example.com" || !strings.Contains(srv.data, "From: <user@example.com>") {
				t.Fatalf("MAIL FROM=%q data=%q", srv.mailFrom, srv.data)
			}
		})
	}
}

func TestSplitRelaySendAppendsCopyToIMAPSent(t *testing.T) {
	// Local IMAP server using separate IMAP username ("username"/"password" in memory backend).
	mem := memory.New()
	imapSrv := server.New(mem)
	imapSrv.AllowInsecureAuth = true
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = imapSrv.Serve(ln) }()
	t.Cleanup(func() {
		_ = imapSrv.Close()
		_ = ln.Close()
	})
	// Create a Sent folder on the memory backend.
	u, err := mem.Login(nil, "username", "password")
	if err != nil {
		t.Fatal(err)
	}
	if err := u.CreateMailbox("Sent"); err != nil {
		t.Fatal(err)
	}

	smtpSrv := startFakeSMTP(t, "PLAIN", "relay-user", "relay-pass")
	g := &Gmail{
		Email:        "user@example.com",
		Password:     "password",
		IMAPUser:     "username",
		SMTPUser:     "relay-user",
		SMTPPassword: "relay-pass",
		Server: Server{
			Name:     "imap.example.org",
			IMAPHost: "imap.example.org",
			IMAPPort: 993,
			SMTPHost: "127.0.0.1",
			SMTPPort: 465,
		},
		dialTLS: func(addr string) (net.Conn, error) {
			if strings.HasPrefix(addr, "imap.example.org:") {
				return net.Dial("tcp", ln.Addr().String())
			}
			return net.Dial("tcp", smtpSrv.addr)
		},
	}
	defer g.Close()
	g.SeedFolders([]Folder{{Name: "Sent", Path: "Sent", Role: FolderSent}})

	if err := g.Send(Draft{To: "bob@example.com", Subject: "Relay copy", Body: "Saved in Sent."}); err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	sentBox, err := u.GetMailbox("Sent")
	if err != nil {
		t.Fatal(err)
	}
	status, err := sentBox.Status([]imap.StatusItem{imap.StatusMessages})
	if err != nil {
		t.Fatal(err)
	}
	if status.Messages != 1 {
		t.Fatalf("Sent folder messages = %d, want 1", status.Messages)
	}
}

// Sent holds exactly one copy of a sent message whether or not the server
// files one itself; the old rule filed none when IMAP and SMTP shared a host.
func TestSendLeavesOneCopyInSent(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files bool
	}{{"server files nothing", false}, {"server files its own copy", true}} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			mem := memory.New()
			imapSrv := server.New(movingBackend{Backend: mem, mu: &mu})
			imapSrv.AllowInsecureAuth = true
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			go func() { _ = imapSrv.Serve(ln) }()
			t.Cleanup(func() {
				_ = imapSrv.Close()
				_ = ln.Close()
			})
			u, err := mem.Login(nil, "username", "password")
			if err != nil {
				t.Fatal(err)
			}
			if err := u.CreateMailbox("Sent"); err != nil {
				t.Fatal(err)
			}
			smtpSrv := startFakeSMTP(t, "PLAIN", "username", "password")
			if tc.files {
				smtpSrv.mu.Lock()
				smtpSrv.onData = func(data string) {
					mu.Lock()
					defer mu.Unlock()
					box, err := u.GetMailbox("Sent")
					if err == nil {
						err = box.CreateMessage(nil, time.Now(), bytes.NewBufferString(data))
					}
					if err != nil {
						t.Error(err)
					}
				}
				smtpSrv.mu.Unlock()
			}
			g := &Gmail{
				Email:        "me@example.com",
				Password:     "password",
				IMAPUser:     "username",
				SMTPUser:     "username",
				SMTPPassword: "password",
				Server:       Server{Name: "127.0.0.1", IMAPHost: "127.0.0.1", IMAPPort: 993, SMTPHost: "127.0.0.1", SMTPPort: 465},
				dialTLS: func(addr string) (net.Conn, error) {
					if strings.HasSuffix(addr, ":993") {
						return net.Dial("tcp", ln.Addr().String())
					}
					return net.Dial("tcp", smtpSrv.addr)
				},
			}
			defer g.Close()
			g.SeedFolders([]Folder{{Name: "Sent", Path: "Sent", Role: FolderSent}})
			if err := g.Send(Draft{To: "bob@example.com", Subject: "Copy", Body: "Once."}); err != nil {
				t.Fatalf("send: %v", err)
			}
			mu.Lock()
			defer mu.Unlock()
			box, err := u.GetMailbox("Sent")
			if err != nil {
				t.Fatal(err)
			}
			status, err := box.Status([]imap.StatusItem{imap.StatusMessages})
			if err != nil || status.Messages != 1 {
				t.Fatalf("Sent holds %d messages, want 1 (%v)", status.Messages, err)
			}
		})
	}
}
