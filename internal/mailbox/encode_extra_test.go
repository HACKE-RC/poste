package mailbox

import (
	"bytes"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"
	"testing"
)

func TestEncodeCCBCCAndAttachments(t *testing.T) {
	d := Draft{To: "one@example.com", CC: "two@example.com", BCC: "hidden@example.com, one@example.com", Body: "Hello", Attachments: []Attachment{{Name: "हिंदी.txt", Data: []byte("कृपया")}}}
	b, to, err := Encode("sender@example.com", d)
	if err != nil {
		t.Fatal(err)
	}
	if len(to) != 3 {
		t.Fatal("envelope recipients not deduplicated")
	}
	m, err := mail.ReadMessage(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if m.Header.Get("Bcc") != "" || strings.Contains(string(b), "hidden@example.com") || m.Header.Get("Cc") == "" {
		t.Fatal("Bcc leaked or Cc missing")
	}
	_, params, err := mime.ParseMediaType(m.Header.Get("Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	reader := multipart.NewReader(m.Body, params["boundary"])
	body, err := reader.NextPart()
	if err != nil {
		t.Fatal(err)
	}
	text, _ := io.ReadAll(body)
	if string(text) != "Hello" {
		t.Fatal("body damaged")
	}
	part, err := reader.NextPart()
	if err != nil || part.FileName() != "हिंदी.txt" {
		t.Fatal("attachment filename lost")
	}
	payload, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, part))
	if err != nil || string(payload) != "कृपया" {
		t.Fatal("attachment payload damaged", err)
	}
	for _, bad := range []Draft{{BCC: "a@example.com\r\nInjected: yes", To: "one@example.com", Body: "hi"}, {CC: "invalid", To: "one@example.com", Body: "hi"}} {
		if _, _, err := Encode("sender@example.com", bad); err == nil {
			t.Fatal("unsafe recipient accepted")
		}
	}
}

func TestEncodeOmitsEmptyToHeader(t *testing.T) {
	for _, tc := range []struct {
		name  string
		draft Draft
	}{
		{"cc-only", Draft{CC: "cc@example.com", Subject: "hi", Body: "body"}},
		{"bcc-only", Draft{BCC: "bcc@example.com", Subject: "hi", Body: "body"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, recipients, err := Encode("sender@example.com", tc.draft)
			if err != nil {
				t.Fatal(err)
			}
			if len(recipients) != 1 {
				t.Fatalf("expected 1 recipient, got %v", recipients)
			}
			m, err := mail.ReadMessage(bytes.NewReader(b))
			if err != nil {
				t.Fatal(err)
			}
			if _, hasTo := m.Header["To"]; hasTo {
				t.Fatalf("unexpected empty To header in %s message: %q", tc.name, m.Header.Get("To"))
			}
		})
	}
}
