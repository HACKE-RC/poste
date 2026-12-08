package mailbox

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"strings"
	"time"
	"unicode/utf8"

	messagemail "github.com/emersion/go-message/mail"
)

func validDraftToken(s string) bool {
	if len(s) == 0 || len(s) > 128 {
		return false
	}
	for _, c := range s {
		letter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
		digit := c >= '0' && c <= '9'
		if !letter && !digit && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

// Encode every subject word, including ASCII: header folding otherwise loses
// padding, and literal RFC 2047 syntax would be decoded as different text.
func draftSubjectHeader(subject string) string {
	var encoded strings.Builder
	for len(subject) > 0 {
		n := min(len(subject), 45)
		if n < len(subject) {
			for n > 0 && !utf8.RuneStart(subject[n]) {
				n--
			}
			if n == 0 {
				n = 45
			}
		}
		if encoded.Len() > 0 {
			encoded.WriteByte(' ')
		}
		encoded.WriteString("=?utf-8?b?")
		encoded.WriteString(base64.StdEncoding.EncodeToString([]byte(subject[:n])))
		encoded.WriteString("?=")
		subject = subject[n:]
	}
	return encoded.String()
}

// EncodeDraft deliberately permits an empty body and unfinished recipients.
// Unlike SMTP encoding it retains Bcc, which is part of a resumable draft.
func EncodeDraft(from string, d Draft, key, operation string) ([]byte, error) {
	if !validDraftToken(key) || !validDraftToken(operation) {
		return nil, fmt.Errorf("invalid draft operation identity")
	}
	var h messagemail.Header
	for name, value := range map[string]string{"From": from, "To": d.To, "Cc": d.CC, "Bcc": d.BCC, "Reply-To": d.ReplyTo, "In-Reply-To": d.InReplyTo} {
		if strings.ContainsAny(value, "\r\n\x00") {
			return nil, fmt.Errorf("draft header contains control characters")
		}
		if value != "" {
			h.Set(name, value)
		}
	}
	if strings.ContainsAny(d.Subject, "\r\n\x00") {
		return nil, fmt.Errorf("invalid draft subject")
	}
	h.Set("Subject", draftSubjectHeader(d.Subject))
	h.SetDate(time.Now())
	h.SetMessageID(operation + "@poste.local")
	h.Set("X-Poste-Draft", key)
	h.Set("X-Poste-Operation", operation)
	var b bytes.Buffer
	est := len(d.Body) + 1024
	for _, a := range d.Attachments {
		est += base64.StdEncoding.EncodedLen(len(a.Data)) + 512
	}
	if est <= maxMessage+4096 {
		b.Grow(est)
	}
	w, err := messagemail.CreateWriter(&b, h)
	if err != nil {
		return nil, err
	}
	var bodyHeader messagemail.InlineHeader
	bodyHeader.SetContentType("text/plain", map[string]string{"charset": "utf-8"})
	body, err := w.CreateSingleInline(bodyHeader)
	if err != nil {
		return nil, err
	}
	if _, err = io.WriteString(body, d.Body); err != nil {
		return nil, err
	}
	if err = body.Close(); err != nil {
		return nil, err
	}
	for _, a := range d.Attachments {
		if strings.ContainsAny(a.Name+a.ContentType+a.ContentID, "\r\n\x00") {
			return nil, fmt.Errorf("invalid attachment header")
		}
		kind := attachmentMediaType(a)
		if _, _, err = mime.ParseMediaType(kind); err != nil {
			return nil, err
		}
		var ah messagemail.AttachmentHeader
		ah.Set("Content-Type", kind)
		ah.SetFilename(a.Name)
		if a.ContentID != "" {
			ah.Set("Content-ID", "<"+strings.Trim(a.ContentID, "<>")+">")
		}
		part, e := w.CreateAttachment(ah)
		if e != nil {
			return nil, e
		}
		if _, e = part.Write(a.Data); e != nil {
			return nil, e
		}
		if e = part.Close(); e != nil {
			return nil, e
		}
		if b.Len() > maxMessage {
			return nil, fmt.Errorf("draft exceeds 25 MiB")
		}
	}
	if err = w.Close(); err != nil {
		return nil, err
	}
	if b.Len() > maxMessage {
		return nil, fmt.Errorf("draft exceeds 25 MiB")
	}
	return b.Bytes(), nil
}

func draftAttachmentType(kind string, params map[string]string) string {
	// go-message already decodes text parts to UTF-8. Keep the remaining media
	// parameters, but do not relabel those decoded bytes with the old charset.
	if strings.HasPrefix(kind, "text/") && params["charset"] != "" && !strings.EqualFold(params["charset"], "us-ascii") {
		params["charset"] = "utf-8"
	}
	return mime.FormatMediaType(kind, params)
}

func decodeDraft(data []byte) (Draft, string, string, string, error) {
	var d Draft
	r, err := messagemail.CreateReader(bytes.NewReader(data))
	if err != nil {
		return d, "", "", "", err
	}
	defer r.Close()
	d.To = Clean(r.Header.Get("To"))
	d.CC = Clean(r.Header.Get("Cc"))
	d.BCC = Clean(r.Header.Get("Bcc"))
	d.ReplyTo = Clean(r.Header.Get("Reply-To"))
	d.InReplyTo = Clean(r.Header.Get("In-Reply-To"))
	subject, _ := r.Header.Subject()
	d.Subject = Clean(subject)
	var plain, html []string
	var decoded int64
	for {
		p, e := r.NextPart()
		if e == io.EOF {
			break
		}
		if e != nil {
			return d, "", "", "", e
		}
		remaining := maxDecodedMessage - decoded
		if remaining <= 0 {
			return d, "", "", "", fmt.Errorf("decoded draft exceeds 32 MB")
		}
		b, e := io.ReadAll(io.LimitReader(p.Body, remaining+1))
		if e != nil {
			return d, "", "", "", e
		}
		decoded += int64(len(b))
		if decoded > maxDecodedMessage {
			return d, "", "", "", fmt.Errorf("decoded draft exceeds 32 MB")
		}
		switch h := p.Header.(type) {
		case *messagemail.InlineHeader:
			kind, params, _ := h.ContentType()
			if kind == "text/plain" {
				plain = append(plain, Clean(string(b)))
			} else if kind == "text/html" {
				html = append(html, string(b))
			} else {
				name := params["name"]
				if name == "" {
					name = "inline"
				}
				d.Attachments = append(d.Attachments, Attachment{Name: Clean(name), Data: b, ContentType: draftAttachmentType(kind, params), ContentID: strings.Trim(h.Get("Content-ID"), "<> ")})
			}
		case *messagemail.AttachmentHeader:
			name, _ := h.Filename()
			if name == "" {
				name = "attachment"
			}
			kind, params, _ := h.ContentType()
			d.Attachments = append(d.Attachments, Attachment{Name: Clean(name), Data: b, ContentType: draftAttachmentType(kind, params), ContentID: strings.Trim(h.Get("Content-ID"), "<> ")})
		}
	}
	d.Body = strings.ReplaceAll(strings.Join(plain, "\n"), "\r\n", "\n")
	warning := ""
	if strings.TrimSpace(d.Body) == "" && len(html) > 0 {
		converted := htmlText(strings.Join(html, "\n"))
		if strings.TrimSpace(converted) != "" {
			d.Body = converted
			warning = htmlDraftWarning
		}
	}
	return d, r.Header.Get("X-Poste-Draft"), r.Header.Get("X-Poste-Operation"), warning, nil
}
