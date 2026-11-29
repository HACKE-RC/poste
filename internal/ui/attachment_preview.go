package ui

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/hacke-rc/poste/internal/mailbox"
)

const previewTextLimit = 128 * 1024

type attachmentResult struct {
	token, pages   int
	body, protocol string
	err            error
}

// A converter can produce much more text than the input size suggests.
// Keep draining stdout while retaining only a bounded preview.
type previewBuffer struct {
	buf       bytes.Buffer
	truncated bool
}

func (b *previewBuffer) Len() int       { return b.buf.Len() }
func (b *previewBuffer) String() string { return b.buf.String() }

func (b *previewBuffer) Write(p []byte) (int, error) {
	n := len(p)
	keep := min(n, previewTextLimit-b.Len())
	b.buf.Write(p[:keep])
	b.truncated = b.truncated || keep < n
	return n, nil
}

func attachmentIsPDF(a mailbox.Attachment) bool {
	return bytes.HasPrefix(bytes.TrimSpace(a.Data), []byte("%PDF-")) || strings.EqualFold(filepath.Ext(a.Name), ".pdf")
}

func previewAttachment(ctx context.Context, a mailbox.Attachment, token, page, width, height int, kitty bool) attachmentResult {
	r := attachmentResult{token: token, pages: 1, protocol: ClearImages()}
	if attachmentIsPDF(a) {
		return previewPDF(ctx, a, r, page, width, height, kitty)
	}
	if _, _, err := image.DecodeConfig(bytes.NewReader(a.Data)); err == nil {
		if !kitty {
			r.body = "Image preview requires Image rendering in Settings → Reading and a Kitty terminal.\nPress D to save this file."
			return r
		}
		img := renderImagePartsSized(ctx, []mailbox.Attachment{{Data: a.Data}}, token, width, height)
		r.body, r.protocol, r.err = img.content, img.protocol, img.err
		return r
	}
	data := a.Data
	truncated := len(data) > previewTextLimit
	if truncated {
		data = data[:previewTextLimit]
		// Do not split a UTF-8 codepoint at the preview boundary.
		for len(data) > 0 && !utf8.RuneStart(a.Data[len(data)]) {
			data = data[:len(data)-1]
		}
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		r.body = "No preview for this file type.\nPress D to save this file."
		return r
	}
	r.body = previewText(string(data), truncated)
	return r
}

func previewText(s string, truncated bool) string {
	s = strings.ReplaceAll(mailbox.Clean(s), "\t", "    ")
	if strings.TrimSpace(s) == "" {
		s = "No text to display."
	}
	if truncated {
		s += "\n\nPreview shortened. Press D to save the complete file."
	}
	return s
}

func previewPDF(ctx context.Context, a mailbox.Attachment, r attachmentResult, page, width, height int, kitty bool) attachmentResult {
	for _, tool := range []string{"pdfinfo", "pdftotext"} {
		if _, err := exec.LookPath(tool); err != nil {
			r.err = fmt.Errorf("PDF preview needs Poppler (%s). Press D to save this file", tool)
			return r
		}
	}
	dir, err := os.MkdirTemp("", "poste-preview-")
	if err != nil {
		r.err = err
		return r
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "document.pdf")
	if err = os.WriteFile(path, a.Data, 0600); err != nil {
		r.err = err
		return r
	}
	var info previewBuffer
	cmd := exec.CommandContext(ctx, "pdfinfo", "--", path)
	cmd.Stdout = &info
	if err = cmd.Run(); err != nil {
		r.err = fmt.Errorf("Cannot preview this PDF: it may be damaged or password-protected. Press D to save it")
		return r
	}
	for _, line := range strings.Split(info.String(), "\n") {
		if strings.HasPrefix(line, "Pages:") {
			r.pages, _ = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "Pages:")))
		}
	}
	if r.pages < 1 {
		r.err = fmt.Errorf("This PDF has no readable pages")
		return r
	}
	p := strconv.Itoa(max(1, min(page, r.pages)))
	if kitty {
		prefix := filepath.Join(dir, "page")
		cmd = exec.CommandContext(ctx, "pdftoppm", "-f", p, "-l", p, "-singlefile", "-scale-to", "1600", "-png", "--", path, prefix)
		if err := cmd.Run(); err == nil {
			if data, err := os.ReadFile(prefix + ".png"); err == nil {
				// Fit PDFs to the pane width; let the viewport scroll the page
				// instead of shrinking all of its text into a tiny thumbnail.
				if cfg, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil && cfg.Width > 0 {
					height = max(height, min(200, (width*cfg.Height+2*cfg.Width-1)/(2*cfg.Width)))
				}
				img := renderImagePartsSized(ctx, []mailbox.Attachment{{Name: "", Data: data}}, r.token, width, height)
				if img.err == nil && img.content != "" {
					r.body, r.protocol = img.content, img.protocol
					return r
				}
			}
		}
	}
	var text previewBuffer
	cmd = exec.CommandContext(ctx, "pdftotext", "-f", p, "-l", p, "-layout", "-enc", "UTF-8", "--", path, "-")
	cmd.Stdout = &text
	textErr := cmd.Run()
	if textErr != nil {
		r.err = fmt.Errorf("Could not extract this PDF page. Press D to save the file")
		return r
	}
	r.body = previewText(text.String(), text.truncated)
	if strings.TrimSpace(text.String()) == "" {
		r.body = "This page has no extractable text.\nOpen poste in Kitty for a page image, or press D to save the PDF."
	} else if kitty {
		r.body = "Page image unavailable; showing text.\n\n" + r.body
	}
	return r
}
