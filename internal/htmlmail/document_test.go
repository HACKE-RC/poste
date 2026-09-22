package htmlmail

import (
	"bytes"
	"context"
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

	"poste/internal/mailbox"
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
	snap, err := r.Render(ctx, l, 600, false, Colors{"#242738", "#eeeeee"})
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(snap.PNG))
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
	cached, err := r.Render(ctx, l, 600, false, Colors{"#242738", "#eeeeee"})
	if err != nil || !bytes.Equal(cached.PNG, snap.PNG) {
		t.Fatal("preview was not cached")
	}
	if _, err := r.Render(ctx, l, 600, false, Colors{"#ffffff", "#222222"}); err == nil {
		t.Fatal("different theme reused the old snapshot with a cancelled render context")
	}
}
