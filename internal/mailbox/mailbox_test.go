package mailbox

import (
	"bytes"
	"io"
	"mime"
	"mime/quotedprintable"
	"net/mail"
	"strings"
	"testing"
)

func TestParseAlternativeAttachmentAndTerminalControls(t *testing.T) {
	raw := "From: Mira <mira@example.com>\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=outer\r\n\r\n" +
		"--outer\r\nContent-Type: multipart/alternative; boundary=inner\r\n\r\n" +
		"--inner\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\nHello =E2=9C=93=1B[2J\r\n" +
		"--inner\r\nContent-Type: text/html\r\n\r\n<p>Wrong alternative</p>\r\n--inner--\r\n" +
		"--outer\r\nContent-Type: application/octet-stream\r\nContent-Disposition: attachment; filename=\"../../secret.txt\"\r\nContent-Transfer-Encoding: base64\r\n\r\naGVsbG8=\r\n--outer--\r\n"
	l, err := Parse(strings.NewReader(raw), Message{UID: 7})
	if err != nil {
		t.Fatal(err)
	}
	if l.Body != "Hello ✓" {
		t.Fatalf("body: %q", l.Body)
	}
	if !l.HTMLKnown || !strings.Contains(l.HTML, "Wrong alternative") {
		t.Fatal("HTML alternative was discarded")
	}
	if len(l.Attachments) != 1 || string(l.Attachments[0].Data) != "hello" {
		t.Fatalf("attachments: %#v", l.Attachments)
	}
}
func TestHTMLFallbackAndEmbeddedImage(t *testing.T) {
	raw := "MIME-Version: 1.0\r\nContent-Type: multipart/related; boundary=x\r\n\r\n--x\r\nContent-Type: text/html\r\n\r\n<style>hidden</style><script>evil()</script><p>Hello <a href=\"https://example.com\">world</a></p><img src=\"cid:pic\">\r\n--x\r\nContent-Type: image/png\r\nContent-Disposition: inline\r\nContent-ID: <pic>\r\nContent-Transfer-Encoding: base64\r\n\r\naGVsbG8=\r\n--x--\r\n"
	l, err := Parse(strings.NewReader(raw), Message{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(l.Body, "evil") || strings.Contains(l.Body, "hidden") || !strings.Contains(l.Body, "https://example.com") {
		t.Fatalf("HTML text: %q", l.Body)
	}
	if len(l.Attachments) != 1 {
		t.Fatalf("embedded image lost: %#v", l)
	}
	if l.Attachments[0].ContentID != "pic" || l.Attachments[0].ContentType != "image/png" || !strings.Contains(l.HTML, "cid:pic") {
		t.Fatal("embedded image reference was lost")
	}
}
func TestEncodeRoundTripAndHeaderInjection(t *testing.T) {
	d := Draft{To: "Mira <mira@example.com>, arjun@example.com", Subject: "Weekend ✓", Body: "Hello,\n\nCoffee? ☕\n", InReplyTo: "thread@example.com"}
	b, recipients, err := Encode("you@gmail.com", d)
	if err != nil {
		t.Fatal(err)
	}
	if len(recipients) != 2 {
		t.Fatal(recipients)
	}
	m, err := mail.ReadMessage(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject"))
	if err != nil || subject != d.Subject {
		t.Fatalf("subject %q %v", subject, err)
	}
	body, err := io.ReadAll(quotedprintable.NewReader(m.Body))
	if err != nil || strings.ReplaceAll(string(body), "\r\n", "\n") != d.Body {
		t.Fatalf("body %q %v", body, err)
	}
	if m.Header.Get("In-Reply-To") != "<thread@example.com>" {
		t.Fatal(m.Header)
	}
	for _, bad := range []Draft{{To: "a@example.com\r\nBcc: b@example.com", Body: "hi"}, {To: "a@example.com", Subject: "x\nBcc: b@example.com", Body: "hi"}, {To: "a@example.com", InReplyTo: "a\r\nBcc:b", Body: "hi"}, {To: "invalid", Body: "hi"}, {To: "a@example.com"}} {
		if _, _, err := Encode("you@gmail.com", bad); err == nil {
			t.Fatalf("accepted invalid draft: %#v", bad)
		}
	}
}
func TestCleanUntrustedControls(t *testing.T) {
	for _, s := range []string{"\x1b]52;c;YQ==\ahello", "\x1b_Ga=d\x1b\\hello", "\u202ehello\x00"} {
		got := Clean(s)
		if got != "hello" {
			t.Fatalf("Clean(%q) = %q", s, got)
		}
	}
}
