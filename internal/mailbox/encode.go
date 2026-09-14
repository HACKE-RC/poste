package mailbox

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"strings"
	"time"
)

func Encode(from string, d Draft) ([]byte, []string, error) {
	for _, s := range []string{from, d.To, d.CC, d.BCC, d.Subject, d.InReplyTo} {
		if strings.ContainsAny(s, "\r\n\x00") {
			return nil, nil, fmt.Errorf("mail headers cannot contain control characters")
		}
	}
	sender, err := mail.ParseAddress(from)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid sender")
	}
	var recipients []string
	seen := map[string]bool{}
	addressHeader := func(value string) (string, error) {
		if strings.TrimSpace(value) == "" {
			return "", nil
		}
		addresses, err := mail.ParseAddressList(value)
		if err != nil {
			return "", fmt.Errorf("enter valid recipient email addresses")
		}
		var labels []string
		for _, a := range addresses {
			labels = append(labels, a.String())
			key := strings.ToLower(a.Address)
			if !seen[key] {
				seen[key] = true
				recipients = append(recipients, a.Address)
			}
		}
		return strings.Join(labels, ", "), nil
	}
	to, err := addressHeader(d.To)
	if err != nil {
		return nil, nil, err
	}
	cc, err := addressHeader(d.CC)
	if err != nil {
		return nil, nil, err
	}
	if _, err = addressHeader(d.BCC); err != nil {
		return nil, nil, err
	}
	if len(recipients) == 0 {
		return nil, nil, fmt.Errorf("enter a recipient")
	}
	if strings.TrimSpace(d.Body) == "" {
		return nil, nil, fmt.Errorf("message body is empty")
	}
	var b bytes.Buffer
	id := make([]byte, 16)
	if _, err = rand.Read(id); err != nil {
		return nil, nil, err
	}
	fmt.Fprintf(&b, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <%s@poste.local>\r\n", sender.String(), to, mime.QEncoding.Encode("utf-8", d.Subject), time.Now().Format(time.RFC1123Z), hex.EncodeToString(id))
	if cc != "" {
		fmt.Fprintf(&b, "Cc: %s\r\n", cc)
	}
	// Bcc recipients belong only in the SMTP envelope, never in MIME headers.
	if d.InReplyTo != "" {
		ref := "<" + strings.Trim(d.InReplyTo, "<>") + ">"
		fmt.Fprintf(&b, "In-Reply-To: %s\r\nReferences: %s\r\n", ref, ref)
	}
	b.WriteString("MIME-Version: 1.0\r\n")
	if len(d.Attachments) == 0 {
		b.WriteString("Content-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n")
		qw := quotedprintable.NewWriter(&b)
		if _, err = qw.Write([]byte(d.Body)); err != nil {
			return nil, nil, err
		}
		if err = qw.Close(); err != nil {
			return nil, nil, err
		}
	} else {
		mw := multipart.NewWriter(&b)
		fmt.Fprintf(&b, "Content-Type: multipart/mixed; boundary=%q\r\n\r\n", mw.Boundary())
		part, err := mw.CreatePart(textproto.MIMEHeader{"Content-Type": {"text/plain; charset=utf-8"}, "Content-Transfer-Encoding": {"quoted-printable"}})
		if err != nil {
			return nil, nil, err
		}
		qw := quotedprintable.NewWriter(part)
		if _, err = qw.Write([]byte(d.Body)); err != nil {
			return nil, nil, err
		}
		if err = qw.Close(); err != nil {
			return nil, nil, err
		}
		for _, a := range d.Attachments {
			if len(a.Data) > 18<<20 || strings.ContainsAny(a.Name, "\r\n\x00") {
				return nil, nil, fmt.Errorf("attachment is too large or has an invalid name")
			}
			typeName := a.ContentType
			if strings.ContainsAny(typeName, "\r\n\x00") {
				return nil, nil, fmt.Errorf("invalid attachment media type")
			}
			if typeName == "" {
				typeName = "application/octet-stream"
			}
			if _, _, err := mime.ParseMediaType(typeName); err != nil {
				return nil, nil, fmt.Errorf("invalid attachment media type")
			}
			head := textproto.MIMEHeader{"Content-Type": {typeName}, "Content-Disposition": {mime.FormatMediaType("attachment", map[string]string{"filename": a.Name})}, "Content-Transfer-Encoding": {"base64"}}
			part, err := mw.CreatePart(head)
			if err != nil {
				return nil, nil, err
			}
			encoded := base64.StdEncoding.EncodeToString(a.Data)
			for len(encoded) > 0 {
				n := min(76, len(encoded))
				if _, err = fmt.Fprintf(part, "%s\r\n", encoded[:n]); err != nil {
					return nil, nil, err
				}
				encoded = encoded[n:]
			}
			if b.Len() > 25<<20 {
				return nil, nil, fmt.Errorf("message exceeds 25 MiB")
			}
		}
		if err = mw.Close(); err != nil {
			return nil, nil, err
		}
	}
	if b.Len() > 25<<20 {
		return nil, nil, fmt.Errorf("message exceeds 25 MiB")
	}
	return b.Bytes(), recipients, nil
}
