package mailbox

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"strings"
	"time"
)

func Encode(from string, d Draft) ([]byte, []string, error) {
	size, err := validateDraftSize("", from, d)
	if err != nil {
		return nil, nil, err
	}
	var b bytes.Buffer
	b.Grow(int(size))
	recipients, err := encodeDraftMIME(&b, from, d, false)
	return b.Bytes(), recipients, err
}

func encodeDraftMIME(w io.Writer, from string, d Draft, includeBCC bool) ([]string, error) {
	for _, s := range []string{from, d.To, d.CC, d.BCC, d.ReplyTo, d.Subject, d.InReplyTo} {
		if strings.ContainsAny(s, "\r\n\x00") {
			return nil, fmt.Errorf("mail headers cannot contain control characters")
		}
	}
	sender, err := mail.ParseAddress(from)
	if err != nil {
		return nil, fmt.Errorf("invalid sender")
	}
	headers, recipients, err := recipientHeaders(d)
	if err != nil {
		return nil, err
	}
	if len(recipients) == 0 {
		return nil, fmt.Errorf("enter a recipient")
	}
	if strings.TrimSpace(d.Body) == "" {
		return nil, fmt.Errorf("message body is empty")
	}
	if !includeBCC {
		// SMTP keeps Bcc only in the envelope. Graph's MIME submission requires it
		// in the uploaded message and strips it from delivered recipient copies.
		headers.bcc = ""
	}
	if err = writeMailHeaders(w, sender.String(), headers, d); err != nil {
		return nil, err
	}
	if len(d.Attachments) == 0 {
		if _, err = io.WriteString(w, "Content-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n"); err != nil {
			return nil, err
		}
		return recipients, writeQuotedBody(w, d.Body)
	}
	return recipients, writeMultipart(w, d)
}

type addressHeaders struct{ to, cc, bcc, replyTo string }

// recipientHeaders canonicalizes the address headers and lists each To, Cc and
// Bcc address once, in that order, for the SMTP envelope.
func recipientHeaders(d Draft) (addressHeaders, []string, error) {
	var recipients []string
	seen := map[string]bool{}
	header := func(value string, envelope bool) (string, error) {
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
			if envelope && !seen[key] {
				seen[key] = true
				recipients = append(recipients, a.Address)
			}
		}
		return strings.Join(labels, ", "), nil
	}
	var headers addressHeaders
	var err error
	if headers.to, err = header(d.To, true); err != nil {
		return addressHeaders{}, nil, err
	}
	if headers.cc, err = header(d.CC, true); err != nil {
		return addressHeaders{}, nil, err
	}
	if headers.bcc, err = header(d.BCC, true); err != nil {
		return addressHeaders{}, nil, err
	}
	if headers.replyTo, err = header(d.ReplyTo, false); err != nil {
		return addressHeaders{}, nil, err
	}
	return headers, recipients, nil
}

func writeMailHeaders(w io.Writer, from string, headers addressHeaders, d Draft) error {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <%s@poste.local>\r\n",
		from, headers.to, mime.QEncoding.Encode("utf-8", d.Subject), time.Now().Format(time.RFC1123Z), hex.EncodeToString(id[:]))
	if err != nil {
		return err
	}
	for _, h := range []struct{ name, value string }{{"Cc", headers.cc}, {"Reply-To", headers.replyTo}, {"Bcc", headers.bcc}} {
		if h.value != "" {
			if _, err = fmt.Fprintf(w, "%s: %s\r\n", h.name, h.value); err != nil {
				return err
			}
		}
	}
	if d.InReplyTo != "" {
		ref := "<" + strings.Trim(d.InReplyTo, "<>") + ">"
		if _, err = fmt.Fprintf(w, "In-Reply-To: %s\r\nReferences: %s\r\n", ref, ref); err != nil {
			return err
		}
	}
	_, err = io.WriteString(w, "MIME-Version: 1.0\r\n")
	return err
}

func writeMultipart(w io.Writer, d Draft) error {
	mw := multipart.NewWriter(w)
	if _, err := fmt.Fprintf(w, "Content-Type: multipart/mixed; boundary=%q\r\n\r\n", mw.Boundary()); err != nil {
		return err
	}
	part, err := mw.CreatePart(textproto.MIMEHeader{
		"Content-Type":              {"text/plain; charset=utf-8"},
		"Content-Transfer-Encoding": {"quoted-printable"},
	})
	if err != nil {
		return err
	}
	if err = writeQuotedBody(part, d.Body); err != nil {
		return err
	}
	for _, a := range d.Attachments {
		head := textproto.MIMEHeader{
			"Content-Type":              {attachmentMediaType(a)},
			"Content-Disposition":       {mime.FormatMediaType("attachment", map[string]string{"filename": a.Name})},
			"Content-Transfer-Encoding": {"base64"},
		}
		if a.ContentID != "" {
			head.Set("Content-ID", "<"+strings.Trim(a.ContentID, "<>")+">")
		}
		part, err := mw.CreatePart(head)
		if err != nil {
			return err
		}
		if counter, ok := w.(*mimeCounter); ok {
			counter.n += mimeAttachmentSize(len(a.Data))
			continue
		}
		if err = writeBase64Lines(part, a.Data); err != nil {
			return err
		}
	}
	return mw.Close()
}

// Each 57-byte input block produces one 76-character MIME base64 line.
// Do not allocate an additional full encoded attachment.
func writeBase64Lines(w io.Writer, data []byte) error {
	var line [78]byte
	for len(data) > 0 {
		n := min(57, len(data))
		encoded := base64.StdEncoding.EncodedLen(n)
		base64.StdEncoding.Encode(line[:encoded], data[:n])
		line[encoded], line[encoded+1] = '\r', '\n'
		if _, err := w.Write(line[:encoded+2]); err != nil {
			return err
		}
		data = data[n:]
	}
	return nil
}

func writeQuotedBody(w io.Writer, body string) error {
	qw := quotedprintable.NewWriter(w)
	reader := strings.NewReader(body)
	var buf [4096]byte
	for reader.Len() > 0 {
		n, _ := reader.Read(buf[:])
		if _, err := qw.Write(buf[:n]); err != nil {
			return err
		}
	}
	return qw.Close()
}
