package ui

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/htmlmail"
	"golang.org/x/net/html"
)

func testRemotePNG(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.Set(x, y, color.RGBA{R: uint8(20 + x), G: uint8(40 + y), B: 90, A: 255})
		}
	}
	var output bytes.Buffer
	if err := png.Encode(&output, img); err != nil {
		t.Fatal(err)
	}
	return output.Bytes()
}

func TestRemoteImageHTMLHidesInformationAndKeepsLink(t *testing.T) {
	raw := `<p>Before</p><a href="https://example.com/product"><img src="https://cdn.example.com/logo.png" alt="ASUS logo"></a><p>After</p>`
	doc := renderStyledHTML(raw, 80, false, false)
	if len(doc.images) != 1 || doc.images[0].URL != "https://cdn.example.com/logo.png" || len(doc.links) != 1 {
		t.Fatalf("remote assets were not extracted: images=%#v links=%#v", doc.images, doc.links)
	}
	plain := resolveRemoteImageTokens(doc.text, doc.images, nil)
	for _, want := range []string{"Before", "[1]", "After"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("missing %q in %q", want, plain)
		}
	}
	for _, unwanted := range []string{"ASUS logo", "blocked", "load once", remoteImageMarker, "\ue000"} {
		if strings.Contains(plain, unwanted) {
			t.Fatalf("hidden image information %q in %q", unwanted, plain)
		}
	}
	imageOnly := styledHTML(`<p>Before</p><img src="https://cdn.example.com/logo.png" alt="Logo"><img src="cid:logo" alt="Embedded logo"><p>After</p>`, 80, false)
	if strings.Contains(imageOnly, "Logo") || strings.Contains(imageOnly, "Embedded logo") || strings.Contains(imageOnly, "\n\n\n") {
		t.Fatalf("hidden images left labels or excessive space: %q", imageOnly)
	}
	loaded := resolveRemoteImageTokens(doc.text, doc.images, map[string]string{doc.images[0].URL: "KITTY IMAGE"})
	if !strings.Contains(loaded, "KITTY IMAGE") || strings.Contains(loaded, remoteImageMarker) || !strings.Contains(loaded, "[1]") {
		t.Fatalf("loaded image did not replace its inline token or keep its link: %q", loaded)
	}
	if doc := renderStyledHTML(`<img src="http://insecure.example/logo.png" alt="fallback">`, 80, false, false); len(doc.images) != 0 {
		t.Fatal("insecure remote image was offered for loading")
	}
}

func TestImagingFrameworkNormalizesAndRejectsTrackingPixels(t *testing.T) {
	normalized, err := normalizeRemoteImage(testRemotePNG(t, 40, 20))
	if err != nil {
		t.Fatal(err)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(normalized))
	if err != nil || format != "png" || cfg.Width != 40 || cfg.Height != 20 {
		t.Fatalf("normalized image = %s %dx%d %v", format, cfg.Width, cfg.Height, err)
	}
	if _, err = normalizeRemoteImage(testRemotePNG(t, 1, 1)); err == nil || !strings.Contains(err.Error(), "tracking pixel") {
		t.Fatal("tracking pixel was accepted")
	}
	if _, err = normalizeRemoteImage([]byte("not an image")); err == nil {
		t.Fatal("non-image bytes were accepted")
	}
}

func TestRemoteImageFetchHasNoEmailContextHeaders(t *testing.T) {
	pngData := testRemotePNG(t, 8, 5)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" || r.Header.Get("Referer") != "" {
			t.Errorf("private request context leaked: %#v", r.Header)
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(pngData)
	}))
	defer server.Close()
	asset, err := fetchRemoteImage(context.Background(), server.Client(), server.URL+"/logo")
	if err != nil || asset.ContentType != "image/png" || len(asset.Data) == 0 {
		t.Fatalf("fetch = %#v %v", asset, err)
	}
	if _, err = fetchRemoteImage(context.Background(), server.Client(), "http://example.com/logo.png"); err == nil {
		t.Fatal("non-HTTPS image URL was accepted")
	}
}

func TestRemoteImageShortcutsLoadOnceAndTrustSender(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("TERM", "xterm-kitty")
	t.Setenv("TMUX", "")
	t.Setenv("POSTE_NO_IMAGES", "")
	m := fixture(t)
	m.prefs.RenderImages = true
	m.letter.HTML = `<p>Hello</p><img src="https://cdn.example.com/logo.png" alt="Logo">`
	m.updateBody()
	if len(m.remoteImages.refs) != 1 {
		t.Fatal("remote image reference missing")
	}
	m, cmd := key(m, "i")
	if cmd == nil || !m.remoteImages.loading || !strings.Contains(m.status, "Loading 1 remote image") {
		t.Fatalf("load-once shortcut failed: cmd=%v loading=%v status=%q", cmd != nil, m.remoteImages.loading, m.status)
	}

	m = fixture(t)
	m.prefs.RenderImages = true
	m.prefs.RemoteImages = account.RemoteImagesAsk
	m.letter.HTML = `<img src="https://cdn.example.com/logo.png" alt="Logo">`
	m.updateBody()
	m, cmd = key(m, "I")
	if cmd == nil || m.prefs.RemoteImages != account.RemoteImagesTrusted || !m.trustedImageSender(m.letter) {
		t.Fatalf("sender trust shortcut did not save and start loading: cmd=%v mode=%q trusted=%v status=%q refs=%d", cmd != nil, m.prefs.RemoteImages, m.trustedImageSender(m.letter), m.status, len(m.remoteImages.refs))
	}
	m, _ = key(m, "I")
	if m.trustedImageSender(m.letter) || !strings.Contains(m.status, "no longer trusted") {
		t.Fatal("sender could not be removed from trust list")
	}

	m.prefs.RemoteImages = account.RemoteImagesNever
	m.remoteImages.loading = false
	m, cmd = key(m, "i")
	if cmd != nil || !strings.Contains(m.status, "disabled") {
		t.Fatal("Never policy did not block manual fetching")
	}
}

func TestPrivateImageAddressesAreBlocked(t *testing.T) {
	for _, raw := range []string{"127.0.0.1", "10.0.0.1", "169.254.169.254", "::1", "fc00::1"} {
		if !unsafeRemoteIP(netParseIP(t, raw)) {
			t.Fatalf("private address accepted: %s", raw)
		}
	}
}

func netParseIP(t *testing.T, raw string) net.IP {
	t.Helper()
	ip := net.ParseIP(raw)
	if ip == nil {
		t.Fatalf("bad test IP %s", raw)
	}
	return ip
}

func TestRemoteImageLoadGatePreservesFeedbackAndCancellation(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("TERM", "xterm-kitty")
	t.Setenv("TMUX", "")
	t.Setenv("POSTE_NO_IMAGES", "")
	for _, tc := range []struct {
		name      string
		prepare   func(*Model)
		notice    bool
		failure   bool
		automatic bool
		manual    bool
		forced    bool
		noKitty   bool
	}{
		{name: "ask", manual: true, forced: true},
		{
			// The text reader loads only on request; trust applies to H.
			name: "trusted sender", automatic: false, manual: true, forced: true,
			prepare: func(m *Model) {
				m.prefs.RemoteImages = "trusted"
				m.prefs.TrustedImageSenders = map[string][]string{strings.ToLower(m.email): {m.letter.Address}}
			},
		},
		{
			name: "untrusted sender", manual: true, forced: true,
			prepare: func(m *Model) { m.prefs.RemoteImages = "trusted" },
		},
		{
			name: "privacy",
			prepare: func(m *Model) {
				m.prefs.HideEmailAddresses = true
				m.prefs.RenderImages = false
			},
			notice: true,
		},
		{
			name:    "rendering disabled",
			prepare: func(m *Model) { m.prefs.RenderImages = false },
			notice:  true,
		},
		{
			name:    "no letter",
			prepare: func(m *Model) { m.letter = nil },
			notice:  true,
		},
		{
			name:    "no references",
			prepare: func(m *Model) { m.remoteImages.refs = nil },
			notice:  true,
		},
		{
			name:    "original HTML",
			prepare: func(m *Model) { m.html.original = true },
			notice:  true,
		},
		{
			name:    "no Kitty",
			noKitty: true,
			prepare: func(m *Model) { m.prefs.RemoteImages = "never" },
			notice:  true,
			failure: true,
		},
		{
			name:    "never",
			prepare: func(m *Model) { m.prefs.RemoteImages = "never" },
			notice:  true,
		},
		{
			name:    "loading",
			prepare: func(m *Model) { m.remoteImages.loading = true },
		},
		{
			name: "already rendered",
			prepare: func(m *Model) {
				m.remoteImages.rendered = map[string]string{"https://cdn.example.com/logo.png": "pixels"}
			},
		},
	} {
		for _, mode := range []struct {
			name          string
			manual, force bool
			allowed       bool
		}{
			{"automatic", false, false, tc.automatic},
			{"manual", true, false, tc.manual},
			{"resize", false, true, tc.forced},
		} {
			t.Run(tc.name+"/"+mode.name, func(t *testing.T) {
				if tc.noKitty {
					t.Setenv("POSTE_NO_IMAGES", "1")
				}
				m := fixture(t)
				m.prefs.RenderImages = true
				m.prefs.RemoteImages = "ask"
				m.prefs.TrustedImageSenders = nil
				m.remoteImages = remoteImageView{
					token: 73,
					width: 80,
					refs:  []remoteImageRef{{URL: "https://cdn.example.com/logo.png"}},
				}
				if tc.prepare != nil {
					tc.prepare(&m)
				}
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				m.remoteImages.cancel = cancel
				m.setStatus("existing status", true)
				sequence, token, loading := m.statusSeq, m.remoteImages.token, m.remoteImages.loading
				cmd := m.startRemoteImageLoad(mode.manual, mode.force)
				if (cmd != nil) != mode.allowed {
					t.Fatalf("load command = %v, want %v", cmd != nil, mode.allowed)
				}
				if ctx.Err() != nil {
					t.Fatal("eligibility check cancelled existing work")
				}
				wantFailure, wantSequence := true, sequence
				if mode.allowed {
					if m.remoteImages.token != token+1 || !m.remoteImages.loading || m.remoteImages.cancel == nil {
						t.Fatal("accepted load did not begin a new generation")
					}
					m.remoteImages.cancel()
					if ctx.Err() != nil {
						t.Fatal("accepted load reused the previous cancellation context")
					}
					if mode.manual {
						wantFailure, wantSequence = false, sequence+1
					}
				} else if m.remoteImages.token != token || m.remoteImages.loading != loading {
					t.Fatal("blocked load changed pending image state")
				}
				if !mode.allowed && mode.manual && tc.notice {
					wantFailure, wantSequence = tc.failure, sequence+1
				}
				if m.failure != wantFailure || m.statusSeq != wantSequence {
					t.Fatalf("feedback failure/sequence = %v/%d, want %v/%d", m.failure, m.statusSeq, wantFailure, wantSequence)
				}
				if wantSequence == sequence && m.status != "existing status" {
					t.Fatal("silent image loading replaced existing feedback")
				}
			})
		}
	}
}

func TestTextReaderLoadsRemoteImagesOnlyWhenAsked(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("TERM", "xterm-kitty")
	t.Setenv("TMUX", "")
	t.Setenv("POSTE_NO_IMAGES", "")
	for _, policy := range []account.RemoteImagePolicy{account.RemoteImagesAlways, account.RemoteImagesTrusted, account.RemoteImagesAsk} {
		m := fixture(t)
		m.prefs.RenderImages, m.prefs.RemoteImages = true, policy
		m.prefs.TrustedImageSenders = map[string][]string{strings.ToLower(m.email): {m.letter.Address}}
		m.letter.HTML = `<table><tr><td><img src="https://cdn.example.com/icon.png" width="24" height="24"></td><td>me@example.com</td></tr></table>`
		m.updateBody()
		if m.loadRemoteImages(false) != nil || m.remoteImages.loading {
			t.Fatalf("policy %q: the text reader loaded images unasked", policy)
		}
		// Unloaded, the icon holds no blank cells before its text.
		if body := ansi.Strip(m.styledBody(m.letter)); !strings.HasPrefix(body, "me@example.com") {
			t.Fatalf("policy %q: unloaded icon left a gap: %q", policy, body)
		}
		if m.loadRemoteImages(true) == nil || !m.remoteImages.loading {
			t.Fatalf("policy %q: i did not load the images", policy)
		}
	}
}

func TestRemoteImagesTakeTheirDeclaredSizeOrStaySmall(t *testing.T) {
	doc, err := htmlmail.Parse(`<img src="https://a.example/1" width="96" height="96">` +
		`<img src="https://a.example/2" style="border:0; width: 64px">` +
		`<img src="https://a.example/3" width="100%" style="max-width:300px">`)
	if err != nil {
		t.Fatal(err)
	}
	var imgs []*html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "img" {
			imgs = append(imgs, n)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	for i, want := range [][2]int{{96, 96}, {64, 0}, {0, 0}} {
		if w, h := declaredPixels(imgs[i], "width"), declaredPixels(imgs[i], "height"); w != want[0] || h != want[1] {
			t.Fatalf("image %d declares %dx%d, want %v", i+1, w, h, want)
		}
	}

	for _, c := range []struct {
		name       string
		ref        remoteImageRef
		pixels     image.Config
		cols, rows int
	}{
		{"2x avatar shown at 96px", remoteImageRef{Width: 96, Height: 96}, image.Config{Width: 192, Height: 192}, 11, 6},
		{"unsized photo", remoteImageRef{}, image.Config{Width: 1200, Height: 600}, 14, 4},
		{"width only keeps the shape", remoteImageRef{Width: 300}, image.Config{Width: 600, Height: 300}, 34, 9},
		{"small unsized icon is not enlarged", remoteImageRef{}, image.Config{Width: 36, Height: 36}, 4, 2},
		{"tall declared image stops at ten rows", remoteImageRef{Width: 100, Height: 900}, image.Config{Width: 100, Height: 900}, 12, 10},
	} {
		if cols, rows := remoteImageCells(c.ref, c.pixels, 80); cols != c.cols || rows != c.rows {
			t.Fatalf("%s: %dx%d cells, want %dx%d", c.name, cols, rows, c.cols, c.rows)
		}
	}
}

func TestIconsSitInTheLineBesideTheirText(t *testing.T) {
	raw := `<table role="presentation"><tr>
		<td> <img src="https://a.example/avatar" width="24" height="24"> </td>
		<td> <a> me@example.com </a> </td>
	</tr></table>
	<table role="presentation"><tr>
		<td><p><img src="https://a.example/info" height="24"></p></td>
		<td><p>First notice line that is long enough to wrap onto a second line here.</p><p>Second paragraph.</p></td>
	</tr></table>
	<div><img src="https://a.example/banner" width="600"></div>`
	doc := renderStyledHTML(raw, 40, false, false)
	if len(doc.images) != 3 || !doc.images[0].Inline || doc.images[0].Cols != 2 || !doc.images[1].Inline || doc.images[2].Inline {
		t.Fatalf("images: %+v", doc.images)
	}
	text := resolveRemoteImageTokens(doc.text, doc.images, map[string]string{
		"https://a.example/avatar": "AV", "https://a.example/info": "IN", "https://a.example/banner": "BANNER"})
	got := strings.Split(ansi.Strip(text), "\n")
	want := []string{
		"AV me@example.com",
		"",
		"IN First notice line that is long enough",
		"   to wrap onto a second line here.",
		"",
		"   Second paragraph.",
		"",
		"BANNER",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// Before the icons load, their cells stay blank and the text keeps its place.
	pending := ansi.Strip(resolveRemoteImageTokens(doc.text, doc.images, nil))
	if !strings.Contains(pending, "\n   First notice line that is long enough\n   to wrap") {
		t.Fatalf("unloaded icon moved its text: %q", pending)
	}
}

func TestLabelAndCaptionRowsStayTogether(t *testing.T) {
	raw := `<table><tr><td> RC </td></tr><tr><td style="font-size: 12px"> Name and profile picture </td></tr></table><p>Next</p>`
	text := renderStyledHTML(raw, 40, false, false).text
	if got := ansi.Strip(text); got != "RC\nName and profile picture\n\nNext" {
		t.Fatalf("got %q", got)
	}
	caption := themeStyles().paints().quiet.render("Name and profile picture")
	if !strings.Contains(text, caption) {
		t.Fatalf("12px caption is not muted: %q", text)
	}
}
