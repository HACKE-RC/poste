package htmlmail

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hacke-rc/poste/internal/mailbox"
	"golang.org/x/net/html"
)

func TestDocumentKeepsCSSAndCIDButBlocksActiveContent(t *testing.T) {
	var b bytes.Buffer
	_ = png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 2, 2)))
	l := mailbox.Letter{HTML: `<head><meta http-equiv="refresh" content="0;url=https://tracker.test"><base href="file:///tmp/"><style>p{font-weight:bold}</style></head><body onload="alert(1)"><p>Hello</p><img src="cid:picture"><img src="https://tracker.test/pixel"><img src="file:///private.png"><script>evil()</script><iframe srcdoc="unsafe"></iframe><svg onload="evil()"></svg><blockquote>old quote</blockquote></body>`, Attachments: []mailbox.Attachment{{ContentID: "picture", Data: b.Bytes()}}}
	doc, err := Document(l, true, Colors{"#123456", "#eeeeee"})
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"onload", "evil()", "https://tracker.test", "file:///", "<iframe", "<svg", "http-equiv=\"refresh\"", "old quote"} {
		if strings.Contains(doc, bad) {
			t.Fatalf("unsafe or folded content survived: %s", bad)
		}
	}
	for _, want := range []string{"font-weight:bold", "Hello", "data:image/png;base64,", "Content-Security-Policy", "script-src &#39;none&#39;"} {
		if !strings.Contains(doc, want) {
			t.Fatalf("missing %s", want)
		}
	}
}

func TestHiddenReadsStyleDeclarationsWhateverTheirSpacing(t *testing.T) {
	for element, want := range map[string]bool{
		`<p hidden>`:                               true,
		`<p aria-hidden="true">`:                   true,
		`<p aria-hidden="false">`:                  false,
		`<p style="display:none">`:                 true,
		`<p style="color:red; DISPLAY : None ;">`:  true,
		`<p style="d i s p l a y : n o n e">`:      true,
		`<p style="visibility: hidden">`:           true,
		`<p style="mso-hide: all">`:                true,
		`<p style="max-height:0;mso-hide:all">`:    true,
		`<p>`:                                      false,
		`<p style="">`:                             false,
		`<p style="display:block">`:                false,
		`<p style="border:none;overflow:hidden">`:  false,
		`<p style="display:none-such">`:            true,
		`<p style="padding:0;display:">`:           false,
		`<p style="text-decoration:none;display">`: false,
		`<p style="dd display:non display:none">`:  true,
	} {
		root, err := Parse(element + "text</p>")
		if err != nil {
			t.Fatal(err)
		}
		var found *html.Node
		var find func(*html.Node)
		find = func(n *html.Node) {
			if n.Type == html.ElementNode && n.Data == "p" {
				found = n
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				find(c)
			}
		}
		find(root)
		if found == nil {
			t.Fatalf("%s did not parse to a paragraph", element)
		}
		if got := Hidden(found); got != want {
			t.Fatalf("Hidden(%s) = %v, want %v", element, got, want)
		}
	}
}

func TestLocalBrowserBlocksRequestsAndPreservesDesign(t *testing.T) {
	if _, err := exec.LookPath("chromium"); err != nil {
		t.Skip("Chromium unavailable")
	}
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); w.Write([]byte("blocked")) }))
	defer server.Close()
	l := mailbox.Letter{HTML: `<style>@import url("` + server.URL + `/style");body{margin:0!important;background:#123456!important}p{background-image:url("` + server.URL + `/css")}</style><body><script>document.body.style.background='red';fetch('` + server.URL + `')</script><table bgcolor="#f4f4f4" style="width:600px;height:500px;background:#fff!important;color:#222!important"><tr><td style="background:linear-gradient(white,#eee)!important"><div style="height:450px;background:#fafafa!important;color:black!important"><p>Offline rendering</p><img src="` + server.URL + `/pixel"></div></td></tr></table></body>`}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	r := &Renderer{}
	defer r.Close()
	snap, err := r.Render(ctx, l, sixty, false, Colors{"#242738", "#eeeeee"})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Tiles) != 1 {
		t.Fatalf("a short document came as %d tiles", len(snap.Tiles))
	}
	img, err := png.Decode(bytes.NewReader(snap.Tiles[0].PNG))
	if err != nil {
		t.Fatal(err)
	}
	pixel := color.NRGBAModel.Convert(img.At(400, 300)).(color.NRGBA)
	if pixel.R != 0x24 || pixel.G != 0x27 || pixel.B != 0x38 {
		t.Fatalf("theme background lost: %+v", pixel)
	}
	if requests.Load() != 0 {
		t.Fatal("HTML preview contacted a server")
	}
	if snap.Width != 600 || snap.Height > 12000 || img.Bounds().Dx() != 600 {
		t.Fatal("screenshot sizing failed")
	}
	// A cancelled context can still retrieve the already-rendered preview.
	cancel()
	cached, err := r.Render(ctx, l, sixty, false, Colors{"#242738", "#eeeeee"})
	if err != nil || len(cached.Tiles) != 1 || !bytes.Equal(cached.Tiles[0].PNG, snap.Tiles[0].PNG) {
		t.Fatal("preview was not cached")
	}
	if _, err := r.Render(ctx, l, sixty, false, Colors{"#ffffff", "#222222"}); err == nil {
		t.Fatal("different theme reused the old snapshot with a cancelled render context")
	}
}

func TestUnsizedImagesAreMarkedSmall(t *testing.T) {
	var b bytes.Buffer
	_ = png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 400, 300)))
	src := "data:image/png;base64," + base64.StdEncoding.EncodeToString(b.Bytes())
	l := mailbox.Letter{HTML: `<body><img alt="plain" src="` + src + `"><img alt="attr" width="600" src="` + src + `"><img alt="styled" style="max-width: 300px" src="` + src + `"><img alt="remote" src="https://example.com/x.png"></body>`}
	doc, err := Document(l, false, Colors{"#123456", "#eeeeee"})
	if err != nil {
		t.Fatal(err)
	}
	root, err := html.Parse(strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	unsized := map[string]bool{}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "img" {
			_, marked := attrOf(n, "data-unsized")
			unsized[Attr(n, "alt")] = marked
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	want := map[string]bool{"plain": true, "attr": false, "styled": false, "remote": false}
	for alt, marked := range want {
		if unsized[alt] != marked {
			t.Fatalf("%s image: data-unsized = %v, want %v (%v)", alt, unsized[alt], marked, unsized)
		}
	}
}

func attrOf(n *html.Node, key string) (string, bool) {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val, true
		}
	}
	return "", false
}
