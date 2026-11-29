package htmlmail

import (
	"bytes"
	"image"
	"image/png"
	"strings"
	"testing"

	"github.com/hacke-rc/poste/internal/mailbox"
)

func TestDocumentCapsCIDAmplificationAndDOMNodes(t *testing.T) {
	var pngBuf bytes.Buffer
	_ = png.Encode(&pngBuf, image.NewRGBA(image.Rect(0, 0, 100, 100)))
	// Repeat cid:img thousands of times: must stay within maxExpandedHTML without OOM.
	raw := "<body>" + strings.Repeat(`<img src="cid:big">`, 10000) + "</body>"
	doc, err := Document(mailbox.Letter{
		HTML:        raw,
		Attachments: []mailbox.Attachment{{ContentID: "big", Data: pngBuf.Bytes()}},
	}, false, Colors{"#111111", "#eeeeee"})
	if err != nil {
		t.Fatalf("Document failed: %v", err)
	}
	if len(doc) > maxExpandedHTML {
		t.Fatalf("expanded HTML exceeded cap: %d > %d", len(doc), maxExpandedHTML)
	}

	// Huge flat DOM beyond maxDocumentNodes is safely truncated.
	many := "<body>" + strings.Repeat("<span>x</span>", maxDocumentNodes+5000) + "</body>"
	doc, err = Document(mailbox.Letter{HTML: many}, false, Colors{"#111111", "#eeeeee"})
	if err != nil {
		t.Fatalf("large flat DOM failed: %v", err)
	}
	if strings.Count(doc, "<span>") > maxDocumentNodes {
		t.Fatalf("DOM nodes exceeded cap: %d", strings.Count(doc, "<span>"))
	}
}

func TestDocumentSanitizesCSSURLsImportsAndUnclosedComments(t *testing.T) {
	raw := `<head><style>` +
		`@import url("https://evil.test/a.css");` +
		`p{background-image:url("data:image/svg+xml,<svg/>");content:\75 rl("data:image/png;base64,AAAA")}` +
		`div{background:image-set(url("https://evil.test/x.png") 1x)}` +
		`</style></head>` +
		`<body><p style="color:red;background:url(data:image/svg+xml,boom);/* unclosed">Hello</p></body>`
	doc, err := Document(mailbox.Letter{HTML: raw}, false, Colors{"#123456", "#eeeeee"})
	if err != nil {
		t.Fatalf("Document failed: %v", err)
	}
	for _, bad := range []string{"@import", "evil.test", "data:image/svg+xml", "data:image/png", "/* unclosed"} {
		if strings.Contains(doc, bad) {
			t.Fatalf("unsafe CSS survived sanitization (%q): %s", bad, doc)
		}
	}
	if !strings.Contains(doc, "background:#123456!important") {
		t.Fatalf("theme color override was lost: %s", doc)
	}
}
