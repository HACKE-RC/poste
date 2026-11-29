// Package htmlmail prepares untrusted email HTML for local, offline rendering.
package htmlmail

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"net/url"
	"strconv"
	"strings"

	"github.com/hacke-rc/poste/internal/mailbox"
	"golang.org/x/net/html"
)

func Parse(raw string) (*html.Node, error) {
	if len(raw) > 2<<20 {
		return nil, fmt.Errorf("HTML is too large to preview; showing the text version")
	}
	return html.Parse(strings.NewReader(raw))
}

func Attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func Quoted(n *html.Node) bool {
	if n.Data == "blockquote" {
		return true
	}
	for _, c := range strings.Fields(Attr(n, "class")) {
		if c == "gmail_quote" || c == "yahoo_quoted" || c == "protonmail_quote" {
			return true
		}
	}
	return false
}

func Hidden(n *html.Node) bool {
	for _, a := range n.Attr {
		if a.Key == "hidden" || (a.Key == "aria-hidden" && a.Val == "true") {
			return true
		}
	}
	style := strings.ToLower(Attr(n, "style"))
	return declares(style, "display:none") || declares(style, "visibility:hidden") || declares(style, "mso-hide:all")
}

// declares reports whether style holds declaration when its spaces are
// ignored. Most elements carry a style and almost none hides anything, so
// this looks in place instead of at a copy without the spaces.
func declares(style, declaration string) bool {
	for start := 0; start < len(style); start++ {
		next := strings.IndexByte(style[start:], declaration[0])
		if next < 0 {
			return false
		}
		start += next
		matched := 0
		for at := start; at < len(style) && matched < len(declaration); at++ {
			if style[at] == ' ' {
				continue
			}
			if style[at] != declaration[matched] {
				break
			}
			matched++
		}
		if matched == len(declaration) {
			return true
		}
	}
	return false
}

// Only passive document elements survive. CSP applies even to URLs hidden in CSS.
var (
	allowedTags = wordSet(`html head body title style
		p div span br hr h1 h2 h3 h4 h5 h6
		strong b em i u s small sub sup pre code blockquote
		ul ol li dl dt dd
		table thead tbody tfoot tr td th caption col colgroup
		a img center section article header footer main font`)
	allowedAttributes = wordSet(`class id style title lang dir align valign width height
		bgcolor color face size border cellpadding cellspacing colspan rowspan start type`)
)

func wordSet(words string) map[string]bool {
	set := make(map[string]bool)
	for _, word := range strings.Fields(words) {
		set[word] = true
	}
	return set
}

var contentSecurityPolicy = strings.Join([]string{
	"default-src 'none'",
	"script-src 'none'",
	"style-src 'unsafe-inline'",
	"img-src data:",
	"font-src 'none'",
	"connect-src 'none'",
	"frame-src 'none'",
	"object-src 'none'",
	"base-uri 'none'",
	"form-action 'none'",
}, "; ")

const baseStyle = `html{font:18px/1.5 sans-serif}` +
	`body{margin:16px;overflow-wrap:anywhere}` +
	`img{max-width:100%;height:auto}` +
	// Images the sender gave no size stay small, as icons and logos usually are.
	`img[data-unsized]{max-width:min(100%,` + UnsizedImagePixels + `px);max-height:` + UnsizedImagePixels + `px;width:auto}` +
	`pre{white-space:pre-wrap}` +
	`a{text-decoration:underline}` +
	`*{animation:none!important;transition:none!important;caret-color:transparent!important}`

type Colors struct {
	Background, Foreground string
}

func (c Colors) valid() bool {
	for _, value := range []string{c.Background, c.Foreground} {
		if len(value) != 7 || value[0] != '#' {
			return false
		}
		if _, err := strconv.ParseUint(value[1:], 16, 24); err != nil {
			return false
		}
	}
	return true
}

func Document(l mailbox.Letter, folded bool, colors Colors) (string, error) {
	if !colors.valid() {
		return "", fmt.Errorf("invalid HTML theme colors")
	}
	root, err := Parse(l.HTML)
	if err != nil {
		return "", err
	}
	rawAssets := make(map[string][]byte, len(l.Attachments))
	for _, a := range l.Attachments {
		if a.ContentID != "" {
			rawAssets[strings.Trim(a.ContentID, "<> ")] = a.Data
		}
	}
	override := fmt.Sprintf(";background:%s!important;color:%s!important;-webkit-text-fill-color:%s!important",
		colors.Background, colors.Foreground, colors.Foreground)
	s := &sanitizer{
		folded:    folded,
		colors:    colors,
		override:  override,
		rawAssets: rawAssets,
		assets:    make(map[string]string, len(rawAssets)),
	}
	s.clean(root, 0)
	head := lastHead(root)
	if head == nil {
		return "", fmt.Errorf("HTML document has no head")
	}
	installPolicy(head)
	var out documentBuffer
	out.b.Grow(len(l.HTML) + s.inlinedBytes + 2048)
	err = html.Render(&out, root)
	return out.String(), err
}

type sanitizer struct {
	folded   bool
	colors   Colors
	override string
	// rawAssets maps a Content-ID to raw bytes; assets lazily caches the
	// encoded data: URL only for Content-IDs actually referenced by <img>.
	rawAssets    map[string][]byte
	assets       map[string]string
	inlinedBytes int
}

func (s *sanitizer) clean(n *html.Node, depth int) {
	for child := n.FirstChild; child != nil; {
		next := child.NextSibling
		if s.unwanted(child, depth) {
			n.RemoveChild(child)
		} else {
			if child.Type == html.ElementNode {
				s.rewriteAttributes(child)
			}
			s.clean(child, depth+1)
		}
		child = next
	}
}

func (s *sanitizer) unwanted(n *html.Node, depth int) bool {
	if depth > 100 || n.Type == html.CommentNode {
		return true
	}
	if n.Type != html.ElementNode {
		return false
	}
	return !allowedTags[n.Data] || (s.folded && Quoted(n))
}

func (s *sanitizer) rewriteAttributes(element *html.Node) {
	var attrs []html.Attribute
	for _, a := range element.Attr {
		if a.Namespace == "" && allowedAttributes[a.Key] {
			attrs = append(attrs, a)
		}
	}
	if element.Data == "img" {
		attrs = append(attrs, s.imageAttributes(element)...)
	}
	if href := Attr(element, "href"); element.Data == "a" && followable(href) {
		attrs = append(attrs, html.Attribute{Key: linkAttribute, Val: strings.TrimSpace(href)})
	}
	element.Attr = attrs
	if element.Data != "head" && element.Data != "style" && element.Data != "title" {
		s.forceColors(element)
	}
}

// UnsizedImagePixels bounds, in CSS pixels, an image with no width or height
// of its own.
const UnsizedImagePixels = "160"

// imageAttributes shows an image only when its pixels already travelled with
// the message, or the caller fetched them into a data: URL; anything that
// would need a fetch is reduced to its alt text.
func (s *sanitizer) imageAttributes(img *html.Node) []html.Attribute {
	imageURL := s.embeddedImage(Attr(img, "src"))
	alt := mailbox.Clean(Attr(img, "alt"))
	if imageURL == "" && alt == "" {
		alt = "[image blocked]"
	}
	attrs := []html.Attribute{{Key: "alt", Val: alt}}
	if imageURL != "" {
		s.inlinedBytes += len(imageURL)
		attrs = append(attrs, html.Attribute{Key: "src", Val: imageURL})
		if sized(img) {
			return attrs
		}
		attrs = append(attrs, html.Attribute{Key: "data-unsized"})
	}
	return attrs
}

// sized reports whether the sender set the image's width or height, in an
// attribute or its inline style.
func sized(img *html.Node) bool {
	if Attr(img, "width") != "" || Attr(img, "height") != "" {
		return true
	}
	style := strings.ToLower(Attr(img, "style"))
	return declares(style, "width:") || declares(style, "height:")
}

func (s *sanitizer) embeddedImage(src string) string {
	if len(src) >= 4 && strings.EqualFold(src[:4], "cid:") {
		// A malformed escape leaves an empty ID, which matches no attachment.
		cid, _ := url.PathUnescape(src[4:])
		key := strings.Trim(cid, "<> ")
		if cached, ok := s.assets[key]; ok {
			return cached
		}
		raw, ok := s.rawAssets[key]
		if !ok {
			return ""
		}
		encoded := rasterURL(raw)
		s.assets[key] = encoded
		return encoded
	}
	if !strings.HasPrefix(src, "data:image/") {
		return ""
	}
	header, payload, found := strings.Cut(src, ",")
	if !found || !strings.HasSuffix(header, ";base64") {
		return ""
	}
	data, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return ""
	}
	return rasterURL(data)
}

// Email layouts commonly paint nested tables and cells white. Override every
// surface and its text together for contrast; embedded image pixels themselves
// remain untouched.
func (s *sanitizer) forceColors(element *html.Node) {
	for i := range element.Attr {
		if element.Attr[i].Key == "style" {
			element.Attr[i].Val += s.override
			return
		}
	}
	element.Attr = append(element.Attr, html.Attribute{Key: "style", Val: s.override})
}

func lastHead(n *html.Node) *html.Node {
	var head *html.Node
	if n.Type == html.ElementNode && n.Data == "head" {
		head = n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if nested := lastHead(c); nested != nil {
			head = nested
		}
	}
	return head
}

// installPolicy puts the policy first in head, before any sender styles.
func installPolicy(head *html.Node) {
	policy := &html.Node{Type: html.ElementNode, Data: "meta", Attr: []html.Attribute{
		{Key: "http-equiv", Val: "Content-Security-Policy"},
		{Key: "content", Val: contentSecurityPolicy},
	}}
	head.InsertBefore(policy, head.FirstChild)
	style := &html.Node{Type: html.ElementNode, Data: "style"}
	style.AppendChild(&html.Node{Type: html.TextNode, Data: baseStyle})
	head.InsertBefore(style, policy.NextSibling)
}

type documentBuffer struct{ b strings.Builder }

func (b *documentBuffer) String() string { return b.b.String() }

func (b *documentBuffer) Write(p []byte) (int, error) {
	if b.b.Len()+len(p) > 16<<20 {
		return 0, fmt.Errorf("Expanded HTML is too large to preview")
	}
	return b.b.Write(p)
}

func rasterURL(data []byte) string {
	if len(data) > 8<<20 {
		return ""
	}
	cfg, kind, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > 16_000_000 {
		return ""
	}
	return "data:image/" + kind + ";base64," + base64.StdEncoding.EncodeToString(data)
}
