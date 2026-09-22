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

	"golang.org/x/net/html"
	"poste/internal/mailbox"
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
	style := strings.ReplaceAll(strings.ToLower(Attr(n, "style")), " ", "")
	return strings.Contains(style, "display:none") || strings.Contains(style, "visibility:hidden") || strings.Contains(style, "mso-hide:all")
}

// Only passive document elements survive. CSP applies even to URLs hidden in CSS.
const tags = " html head body title style p div span br hr h1 h2 h3 h4 h5 h6 strong b em i u s small sub sup pre code blockquote ul ol li dl dt dd table thead tbody tfoot tr td th caption col colgroup a img center section article header footer main font "
const attributes = " class id style title lang dir align valign width height bgcolor color face size border cellpadding cellspacing colspan rowspan start type "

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
	assets := make(map[string]string)
	for _, a := range l.Attachments {
		if a.ContentID != "" {
			assets[strings.Trim(a.ContentID, "<> ")] = rasterURL(a.Data)
		}
	}
	var clean func(*html.Node, int)
	clean = func(n *html.Node, depth int) {
		for child := n.FirstChild; child != nil; {
			next := child.NextSibling
			remove := depth > 100 || child.Type == html.CommentNode
			if child.Type == html.ElementNode {
				remove = remove || !strings.Contains(tags, " "+child.Data+" ") || (folded && Quoted(child))
				if !remove {
					var attrs []html.Attribute
					for _, a := range child.Attr {
						if a.Namespace == "" && strings.Contains(attributes, " "+a.Key+" ") {
							attrs = append(attrs, a)
						}
					}
					if child.Data == "img" {
						src := Attr(child, "src")
						imageURL := ""
						if strings.HasPrefix(strings.ToLower(src), "cid:") {
							cid, _ := url.PathUnescape(src[4:])
							imageURL = assets[strings.Trim(cid, "<> ")]
						} else if strings.HasPrefix(src, "data:image/") {
							if parts := strings.SplitN(src, ",", 2); len(parts) == 2 && strings.HasSuffix(parts[0], ";base64") {
								if data, e := base64.StdEncoding.DecodeString(parts[1]); e == nil {
									imageURL = rasterURL(data)
								}
							}
						}
						alt := mailbox.Clean(Attr(child, "alt"))
						if imageURL == "" && alt == "" {
							alt = "[image blocked]"
						}
						attrs = append(attrs, html.Attribute{Key: "alt", Val: alt})
						if imageURL != "" {
							attrs = append(attrs, html.Attribute{Key: "src", Val: imageURL})
						}
					}
					child.Attr = attrs
					if child.Data != "head" && child.Data != "style" && child.Data != "title" {
						// Email layouts commonly paint nested tables and cells white.
						// Override every surface and its text together for contrast;
						// embedded image pixels themselves remain untouched.
						style := Attr(child, "style") + fmt.Sprintf(";background:%s!important;color:%s!important;-webkit-text-fill-color:%s!important", colors.Background, colors.Foreground, colors.Foreground)
						for i := range child.Attr {
							if child.Attr[i].Key == "style" {
								child.Attr[i].Val = style
								style = ""
								break
							}
						}
						if style != "" {
							child.Attr = append(child.Attr, html.Attribute{Key: "style", Val: style})
						}
					}
				}
			}
			if remove {
				n.RemoveChild(child)
			} else {
				clean(child, depth+1)
			}
			child = next
		}
	}
	clean(root, 0)
	// Install the policy as the first head child, before any sender styles.
	var head *html.Node
	var find func(*html.Node)
	find = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "head" {
			head = n
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			find(c)
		}
	}
	find(root)
	if head == nil {
		return "", fmt.Errorf("HTML document has no head")
	}
	policy := &html.Node{Type: html.ElementNode, Data: "meta", Attr: []html.Attribute{
		{Key: "http-equiv", Val: "Content-Security-Policy"},
		{Key: "content", Val: "default-src 'none'; script-src 'none'; style-src 'unsafe-inline'; img-src data:; font-src 'none'; connect-src 'none'; frame-src 'none'; object-src 'none'; base-uri 'none'; form-action 'none'"},
	}}
	head.InsertBefore(policy, head.FirstChild)
	style := &html.Node{Type: html.ElementNode, Data: "style"}
	style.AppendChild(&html.Node{Type: html.TextNode, Data: `html{font:18px/1.5 sans-serif}body{margin:16px;overflow-wrap:anywhere}img{max-width:100%;height:auto}pre{white-space:pre-wrap}a{text-decoration:underline}*{animation:none!important;transition:none!important;caret-color:transparent!important}`})
	head.InsertBefore(style, policy.NextSibling)
	var out documentBuffer
	err = html.Render(&out, root)
	return out.String(), err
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
