package ui

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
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
	if len(doc.links) != 1 {
		t.Fatalf("image link was not kept: %#v", doc.links)
	}
	plain := doc.destinations.expand(doc.text)
	for _, want := range []string{"Before", "[1]", "After"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("missing %q in %q", want, plain)
		}
	}
	if strings.Contains(plain, "ASUS logo") {
		t.Fatalf("image alt text shown in %q", plain)
	}
	imageOnly := styledHTML(`<p>Before</p><img src="https://cdn.example.com/logo.png" alt="Logo"><img src="cid:logo" alt="Embedded logo"><p>After</p>`, 80, false)
	if strings.Contains(imageOnly, "Logo") || strings.Contains(imageOnly, "Embedded logo") || strings.Contains(imageOnly, "\n\n\n") {
		t.Fatalf("hidden images left labels or excessive space: %q", imageOnly)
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

func TestNormalizedRemoteImagePreviewPassThrough(t *testing.T) {
	for _, transparent := range []bool{false, true} {
		img := image.NewNRGBA(image.Rect(0, 0, 40, 20))
		alpha := uint8(255)
		wantFormat := "png"
		if transparent {
			alpha = 127
		}
		for y := range 20 {
			for x := range 40 {
				img.SetNRGBA(x, y, color.NRGBA{R: 90, G: 140, B: 190, A: alpha})
			}
		}
		var input bytes.Buffer
		if err := png.Encode(&input, img); err != nil {
			t.Fatal(err)
		}
		normalized, err := normalizeRemoteImage(input.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		preview, format, err := previewImage(normalized)
		if err != nil || format != wantFormat {
			t.Fatalf("transparent=%v: format=%q err=%v", transparent, format, err)
		}
		if len(preview) == 0 || &preview[0] != &normalized[0] {
			t.Fatalf("transparent=%v: preview re-encoded normalized image", transparent)
		}
		decoded, _, err := image.Decode(bytes.NewReader(preview))
		if err != nil {
			t.Fatal(err)
		}
		for y := range 20 {
			for x := range 40 {
				if got, want := color.NRGBAModel.Convert(decoded.At(x, y)), img.NRGBAAt(x, y); got != want {
					t.Fatalf("transparent=%v pixel (%d,%d) = %v, want %v", transparent, x, y, got, want)
				}
			}
		}
	}
}

func TestNormalizedRemoteImageOrientation(t *testing.T) {
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 40, 20)), nil); err != nil {
		t.Fatal(err)
	}
	// JPEG APP1: little-endian TIFF, orientation 6 (rotate 90 CW).
	exif := []byte{'E', 'x', 'i', 'f', 0, 0, 'I', 'I', 42, 0, 8, 0, 0, 0, 1, 0, 0x12, 1, 3, 0, 1, 0, 0, 0, 6, 0, 0, 0, 0, 0, 0, 0}
	data := append([]byte{}, encoded.Bytes()[:2]...)
	data = append(data, 0xff, 0xe1, 0, byte(len(exif)+2))
	data = append(data, exif...)
	data = append(data, encoded.Bytes()[2:]...)
	normalized, err := normalizeRemoteImage(data)
	if err != nil {
		t.Fatal(err)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(normalized))
	if err != nil || format != "jpeg" || cfg.Width != 20 || cfg.Height != 40 {
		t.Fatalf("oriented image = %s %dx%d %v", format, cfg.Width, cfg.Height, err)
	}
	preview, previewFormat, err := previewImage(normalized)
	if err != nil || previewFormat != "jpeg" || len(preview) == 0 || &preview[0] != &normalized[0] {
		t.Fatalf("normalized JPEG did not pass through: format=%q err=%v", previewFormat, err)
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
