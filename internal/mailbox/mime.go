package mailbox

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
	_ "github.com/emersion/go-message/charset"
	"github.com/emersion/go-message/mail"
	"golang.org/x/net/html"
)

// Clean keeps remote mail from emitting terminal control sequences or bidi overrides.
func Clean(s string) string {
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < ' ' || c > '~') && c != '\n' && c != '\t' {
			return clean(s)
		}
	}
	// Plain printable text, as most of a mail's pieces are: nothing to take out.
	return s
}

func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) || r == 0x7f || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) {
			return -1
		}
		return r
	}, ansi.Strip(s))
}

func Parse(r io.Reader, msg Message) (Letter, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxMessage+1))
	if err != nil {
		return Letter{}, err
	}
	if len(data) > maxMessage {
		return Letter{}, fmt.Errorf("message exceeds 25 MB")
	}
	mr, err := mail.CreateReader(bytes.NewReader(data))
	if err != nil {
		return Letter{}, fmt.Errorf("decode mail: %w", err)
	}
	defer mr.Close()
	var content mailContent
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return Letter{}, fmt.Errorf("decode mail part: %w", err)
		}
		if err = content.add(p); err != nil {
			return Letter{}, err
		}
	}
	out := Letter{Message: msg, HTMLKnown: true, Attachments: content.attachments}
	if out.Size == 0 {
		out.Size = uint32(len(data))
	}
	out.Body = strings.TrimSpace(strings.Join(content.plain, "\n\n"))
	out.HTML = strings.TrimSpace(strings.Join(content.html, "\n"))
	if out.Body == "" {
		out.Body = strings.TrimSpace(htmlText(out.HTML))
	}
	if out.Body == "" {
		out.Body = "This message has no readable text body."
	}
	out.Body = readableText(out.Body)
	return out, nil
}

// mailContent gathers a message's parts in MIME order.
type mailContent struct {
	plain, html []string
	attachments []Attachment
}

func (m *mailContent) add(p *mail.Part) error {
	switch h := p.Header.(type) {
	case *mail.InlineHeader:
		kind, params, _ := h.ContentType()
		data, err := io.ReadAll(p.Body)
		if err != nil {
			return err
		}
		switch {
		case kind == "text/plain":
			m.plain = append(m.plain, Clean(string(data)))
		case kind == "text/html":
			m.html = append(m.html, string(data))
		case strings.HasPrefix(kind, "image/"):
			name := params["name"]
			if name == "" {
				name = "embedded-image." + strings.TrimPrefix(kind, "image/")
			}
			m.attachments = append(m.attachments, receivedAttachment(name, data, kind, h.Get("Content-ID")))
		}
	case *mail.AttachmentHeader:
		name, _ := h.Filename()
		if name == "" {
			name = "attachment"
		}
		data, err := io.ReadAll(p.Body)
		if err != nil {
			return err
		}
		kind, _, _ := h.ContentType()
		m.attachments = append(m.attachments, receivedAttachment(name, data, kind, h.Get("Content-ID")))
	}
	return nil
}

func receivedAttachment(name string, data []byte, kind, contentID string) Attachment {
	return Attachment{Name: Clean(name), Data: data, ContentID: strings.Trim(contentID, "<> "), ContentType: kind}
}

func htmlText(raw string) string {
	root, err := html.Parse(strings.NewReader(raw))
	if err != nil {
		return "Unable to render HTML message."
	}
	var b strings.Builder
	quoteDepth := 0
	newline := func() { b.WriteByte('\n'); b.WriteString(strings.Repeat("> ", quoteDepth)) }
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "script", "style", "head", "svg":
				return
			case "br", "p", "div", "li", "tr", "h1", "h2", "h3":
				newline()
			case "blockquote":
				quoteDepth++
				newline()
			}
		}
		if n.Type == html.TextNode {
			b.WriteString(strings.Join(strings.Fields(n.Data), " "))
			b.WriteByte(' ')
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
		if n.Type == html.ElementNode && n.Data == "a" {
			for _, a := range n.Attr {
				if a.Key == "href" && (strings.HasPrefix(a.Val, "https://") || strings.HasPrefix(a.Val, "http://")) {
					b.WriteString(" <" + a.Val + "> ")
				}
			}
		}
		if n.Type == html.ElementNode {
			switch n.Data {
			case "p", "div", "li", "tr":
				newline()
			case "blockquote":
				quoteDepth--
				newline()
			}
		}
	}
	walk(root)
	return Clean(b.String())
}

// Keep paragraph and code indentation, but collapse email-template spacer lines.
func readableText(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	blank := true
	for _, line := range lines {
		line = strings.TrimRight(line, " \t\r")
		if strings.TrimSpace(line) == "" {
			if !blank {
				out = append(out, "")
			}
			blank = true
			continue
		}
		out = append(out, line)
		blank = false
	}
	return strings.Trim(strings.Join(out, "\n"), "\n")
}
