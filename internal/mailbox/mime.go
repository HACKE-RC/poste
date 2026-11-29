package mailbox

import (
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	_ "github.com/emersion/go-message/charset"
	"github.com/emersion/go-message/mail"
	"golang.org/x/net/html"
)

// Clean keeps remote mail from emitting terminal control sequences or bidi overrides.
func Clean(s string) string {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < utf8.RuneSelf {
			if (c < ' ' && c != '\n' && c != '\t') || c == 0x7f {
				return clean(s)
			}
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			return clean(s)
		}
		if r <= 0x9f || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) {
			return clean(s)
		}
		i += size - 1
	}
	// Printable UTF-8 with no control sequences or bidi overrides: nothing to take out.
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

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

func Parse(r io.Reader, msg Message) (Letter, error) {
	cr := &countingReader{r: io.LimitReader(r, maxMessage+1)}
	mr, err := mail.CreateReader(cr)
	if err != nil {
		if cr.n > maxMessage {
			return Letter{}, fmt.Errorf("message exceeds 25 MB")
		}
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
			if cr.n > maxMessage {
				return Letter{}, fmt.Errorf("message exceeds 25 MB")
			}
			return Letter{}, fmt.Errorf("decode mail part: %w", err)
		}
		if err = content.add(p); err != nil {
			if cr.n > maxMessage {
				return Letter{}, fmt.Errorf("message exceeds 25 MB")
			}
			return Letter{}, err
		}
		if cr.n > maxMessage {
			return Letter{}, fmt.Errorf("message exceeds 25 MB")
		}
	}
	// Drain any trailing bytes up to maxMessage+1 so size checks and Size
	// reporting match full-message reads without buffering the raw MIME stream.
	if cr.n <= maxMessage {
		if _, err := io.Copy(io.Discard, cr); err != nil {
			return Letter{}, err
		}
	}
	if cr.n > maxMessage {
		return Letter{}, fmt.Errorf("message exceeds 25 MB")
	}
	out := Letter{Message: msg, HTMLKnown: true, Attachments: content.attachments}
	if out.Size == 0 {
		out.Size = uint32(cr.n)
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
		switch {
		case kind == "text/plain":
			data, err := io.ReadAll(p.Body)
			if err != nil {
				return err
			}
			m.plain = append(m.plain, Clean(string(data)))
		case kind == "text/html":
			data, err := io.ReadAll(p.Body)
			if err != nil {
				return err
			}
			m.html = append(m.html, string(data))
		case strings.HasPrefix(kind, "image/"):
			data, err := io.ReadAll(p.Body)
			if err != nil {
				return err
			}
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
	b.Grow(min(len(raw)/2, 64<<10))
	quoteDepth := 0
	newline := func() {
		b.WriteByte('\n')
		for range quoteDepth {
			b.WriteString("> ")
		}
	}
	writeCollapsed := func(s string) {
		inSpace := true
		wrote := false
		for _, r := range s {
			if unicode.IsSpace(r) {
				inSpace = true
				continue
			}
			if wrote && inSpace {
				b.WriteByte(' ')
			}
			b.WriteRune(r)
			wrote = true
			inSpace = false
		}
		b.WriteByte(' ')
	}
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
			writeCollapsed(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
		if n.Type == html.ElementNode && n.Data == "a" {
			for _, a := range n.Attr {
				if a.Key == "href" && (strings.HasPrefix(a.Val, "https://") || strings.HasPrefix(a.Val, "http://")) {
					b.WriteString(" <")
					b.WriteString(a.Val)
					b.WriteString("> ")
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
	var b strings.Builder
	b.Grow(len(s))
	blank := true
	pendingBlank := false
	for len(s) > 0 {
		var line string
		if nl := strings.IndexByte(s, '\n'); nl >= 0 {
			line = s[:nl]
			s = s[nl+1:]
		} else {
			line = s
			s = ""
		}
		line = strings.TrimRight(line, " \t\r")
		if strings.TrimSpace(line) == "" {
			if !blank {
				pendingBlank = true
			}
			blank = true
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
			if pendingBlank {
				b.WriteByte('\n')
			}
		}
		b.WriteString(line)
		blank = false
		pendingBlank = false
	}
	return b.String()
}
