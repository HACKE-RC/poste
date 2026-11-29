package ui

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/hacke-rc/poste/internal/mailbox"
)

func previewTestPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	canvas := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			canvas.SetNRGBA(x, y, color.NRGBA{R: uint8(x), G: uint8(y), B: 80, A: 180})
		}
	}
	var output bytes.Buffer
	if err := png.Encode(&output, canvas); err != nil {
		t.Fatal(err)
	}
	return output.Bytes()
}

func previewTestPayload(t *testing.T, protocol string) []byte {
	t.Helper()
	var encoded strings.Builder
	for _, command := range graphicsEscape.FindAllString(protocol, -1) {
		_, payload, ok := strings.Cut(command, ";")
		if !ok {
			t.Fatal("image command has no payload")
		}
		encoded.WriteString(strings.TrimSuffix(payload, "\x1b\\"))
	}
	decoded, err := base64.RawStdEncoding.DecodeString(encoded.String())
	if err != nil {
		t.Fatal(err)
	}
	return decoded
}

func TestStaticPreviewPNGPassesThroughWithoutKitten(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	data := previewTestPNG(t, 40, 30)
	result := renderImagePart(context.Background(), mailbox.Attachment{Name: "picture.png", Data: data}, graphicsID, 80, 12)
	if result.err != nil {
		t.Fatal(result.err)
	}
	if !bytes.Equal(previewTestPayload(t, result.protocol), data) {
		t.Fatal("a fitting PNG was re-encoded")
	}
	cw, ch, ok := terminalCell()
	if !ok {
		cw, ch = 10, 20
	}
	cols, rows := (40+cw-1)/cw, (30+ch-1)/ch
	_, lines, err := placePicture(data, graphicsID, cols, rows)
	if err != nil {
		t.Fatal(err)
	}
	if result.content != "picture.png\n"+strings.Join(lines, "\n") {
		t.Fatal("filename or independently colored placeholder rows changed")
	}
}

func TestStaticPreviewResizesAndPreservesAlpha(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	data := previewTestPNG(t, 160, 120)
	result := renderImagePart(context.Background(), mailbox.Attachment{Data: data}, graphicsID, 4, 2)
	if result.err != nil {
		t.Fatal(result.err)
	}
	decoded, err := png.Decode(bytes.NewReader(previewTestPayload(t, result.protocol)))
	if err != nil {
		t.Fatal(err)
	}
	cw, ch, ok := terminalCell()
	if !ok {
		cw, ch = 10, 20
	}
	w, h := fitPreviewPixels(160, 120, 4, 2, cw, ch)
	if decoded.Bounds().Dx() != w || decoded.Bounds().Dy() != h {
		t.Fatalf("scaled dimensions = %v, want %dx%d", decoded.Bounds(), w, h)
	}
	_, _, _, alpha := decoded.At(0, 0).RGBA()
	if alpha != 180*257 {
		t.Fatalf("scaled alpha = %d, want %d", alpha, 180*257)
	}
}

func TestStaticPreviewJPEGOrientation(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 40, 20)), nil); err != nil {
		t.Fatal(err)
	}
	// JPEG APP1: little-endian TIFF, one SHORT orientation tag (rotate 90 CW).
	exif := []byte{'E', 'x', 'i', 'f', 0, 0, 'I', 'I', 42, 0, 8, 0, 0, 0, 1, 0, 0x12, 1, 3, 0, 1, 0, 0, 0, 6, 0, 0, 0, 0, 0, 0, 0}
	data := append([]byte{}, encoded.Bytes()[:2]...)
	data = append(data, 0xff, 0xe1, 0, byte(len(exif)+2))
	data = append(data, exif...)
	data = append(data, encoded.Bytes()[2:]...)
	result := renderImagePart(context.Background(), mailbox.Attachment{Data: data}, graphicsID, 80, 12)
	if result.err != nil {
		t.Fatal(result.err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(previewTestPayload(t, result.protocol)))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Width != 20 || cfg.Height != 40 {
		t.Fatalf("oriented JPEG = %dx%d, want 20x40", cfg.Width, cfg.Height)
	}
}

func TestPreviewPixelFit(t *testing.T) {
	for _, test := range []struct {
		w, h, cols, rows, cw, ch, wantW, wantH int
	}{
		{1600, 1200, 80, 12, 10, 20, 320, 240},
		{400, 240, 80, 12, 10, 20, 400, 240},
		{400, 240, 80, 12, 9, 18, 360, 216},
		{1001, 810, 10, 5, 10, 20, 100, 81},
		{1, 16000, 80, 12, 10, 20, 1, 240},
		{16000, 1, 80, 12, 10, 20, 800, 1},
	} {
		w, h := fitPreviewPixels(test.w, test.h, test.cols, test.rows, test.cw, test.ch)
		if w != test.wantW || h != test.wantH {
			t.Errorf("fit %+v = %dx%d", test, w, h)
		}
	}
}

func TestNativePreviewKeepsKittenRowBoundaries(t *testing.T) {
	if _, err := exec.LookPath("kitten"); err != nil {
		t.Skip("kitten unavailable")
	}
	data := previewTestPNG(t, 1001, 810)
	cw, ch, ok := terminalCell()
	if !ok {
		cw, ch = 10, 20
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	native := renderImagePart(ctx, mailbox.Attachment{Data: data}, graphicsID, 10, 5)
	kitten := renderImagePartKitten(ctx, mailbox.Attachment{Data: data}, graphicsID, 10, 5, cw, ch)
	if native.err != nil || kitten.err != nil {
		t.Fatalf("native/kitten errors: %v / %v", native.err, kitten.err)
	}
	if native.content != kitten.content {
		t.Fatal("native fitting changed the occupied image rows or columns")
	}
}

func TestStaticPreviewRejectsInvalidAndCanceledImages(t *testing.T) {
	data := previewTestPNG(t, 40, 30)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if result := renderImagePart(ctx, mailbox.Attachment{Data: data}, graphicsID, 80, 12); !errors.Is(result.err, context.Canceled) || result.protocol != "" {
		t.Fatalf("canceled image produced graphics or wrong error: %v", result.err)
	}
	for _, test := range []struct {
		name          string
		data          []byte
		width, height int
	}{
		{"truncated", data[:33], 80, 12},
		{"zero-width", data, 0, 12},
		{"zero-height", data, 80, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			result := renderImagePart(context.Background(), mailbox.Attachment{Data: test.data}, graphicsID, test.width, test.height)
			if result.err == nil || result.protocol != "" || result.content != "" {
				t.Fatal("invalid image produced graphics or no error")
			}
		})
	}
	result := renderImagePartConfigured(context.Background(), mailbox.Attachment{}, image.Config{Width: 4001, Height: 4000}, "png", graphicsID, 80, 12)
	if result.err == nil || !strings.Contains(result.err.Error(), "too large") {
		t.Fatalf("pixel allocation guard: %v", result.err)
	}
}

func TestPreviewKeepsAnimationAndExtendedWebPOnKitten(t *testing.T) {
	pngData := previewTestPNG(t, 2, 2)
	chunk := make([]byte, 20)
	binary.BigEndian.PutUint32(chunk, 8)
	copy(chunk[4:], "acTL")
	binary.BigEndian.PutUint32(chunk[8:], 2)
	binary.BigEndian.PutUint32(chunk[16:], crc32.ChecksumIEEE(chunk[4:16]))
	apng := append(append(append([]byte{}, pngData[:33]...), chunk...), pngData[33:]...)
	for _, test := range []struct {
		format string
		data   []byte
		static bool
	}{
		{"png", pngData, true},
		{"png", apng, false},
		{"gif", []byte("GIF89a"), false},
		{"webp", []byte("RIFF\x00\x00\x00\x00WEBPVP8X"), false},
		{"webp", []byte("RIFF\x00\x00\x00\x00WEBPVP8L"), true},
		{"webp", []byte("RIFF\x00\x00\x00\x00WEBPVP8 "), true},
		{"tiff", nil, false},
		{"jpeg", []byte("\xff\xd8\xff\xd9"), true},
		{"jpeg", []byte("\xff\xd8ICC_PROFILE\x00"), false},
		{"png", []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x00eXIf\x00\x00\x00\x00"), false},
		{"png", []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x00iCCP\x00\x00\x00\x00"), false},
	} {
		if got := staticPreviewImage(test.data, test.format); got != test.static {
			t.Errorf("static %s = %v, want %v", test.format, got, test.static)
		}
	}
}

func TestPreviewIOStopsAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	reader := imageContextReader{ctx, bytes.NewReader([]byte("image"))}
	buffer := imageContextBuffer{ctx: ctx}
	var data [1]byte
	if _, err := reader.Read(data[:]); err != nil {
		t.Fatal(err)
	}
	cancel()
	if n, err := reader.Read(data[:]); n != 0 || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled decoder read = %d, %v", n, err)
	}
	if n, err := buffer.Write(data[:]); n != 0 || !errors.Is(err, context.Canceled) || buffer.Len() != 0 {
		t.Fatalf("canceled encoder write = %d, %v", n, err)
	}
}

func TestPreviewGIFRetainsFrames(t *testing.T) {
	if _, err := exec.LookPath("kitten"); err != nil {
		t.Skip("kitten unavailable")
	}
	palette := color.Palette{color.Black, color.White}
	first := image.NewPaletted(image.Rect(0, 0, 20, 20), palette)
	second := image.NewPaletted(first.Bounds(), palette)
	for i := range second.Pix {
		second.Pix[i] = 1
	}
	var encoded bytes.Buffer
	if err := gif.EncodeAll(&encoded, &gif.GIF{Image: []*image.Paletted{first, second}, Delay: []int{10, 20}, LoopCount: 0}); err != nil {
		t.Fatal(err)
	}
	result := renderImagePart(context.Background(), mailbox.Attachment{Data: encoded.Bytes()}, graphicsID, 80, 12)
	if result.err != nil {
		t.Fatal(result.err)
	}
	if !strings.Contains(result.protocol, "a=f") || !strings.Contains(result.protocol, "a=a") || result.content == "" {
		t.Fatal("animated GIF lost its frame or animation-control commands")
	}
}

func TestFastResizeImageHandlesFormatsSubImagesAndSubsampling(t *testing.T) {
	// NRGBA sub-image with non-zero Rect.Min and uniform semi-transparent alpha.
	full := image.NewNRGBA(image.Rect(0, 0, 80, 60))
	for y := 0; y < 60; y++ {
		for x := 0; x < 80; x++ {
			full.SetNRGBA(x, y, color.NRGBA{R: 120, G: 80, B: 40, A: 200})
		}
	}
	sub := full.SubImage(image.Rect(10, 10, 70, 50)).(*image.NRGBA)
	resized := fastResizeImage(sub, 15, 10).(*image.NRGBA)
	if resized.Bounds() != image.Rect(0, 0, 15, 10) {
		t.Fatalf("NRGBA sub-image bounds = %v", resized.Bounds())
	}
	if px := resized.NRGBAAt(7, 5); px != (color.NRGBA{120, 80, 40, 200}) {
		t.Fatalf("NRGBA sub-image pixel = %+v", px)
	}

	// RGBA downscale.
	rgba := image.NewRGBA(image.Rect(0, 0, 63, 47))
	for y := 0; y < 47; y++ {
		for x := 0; x < 63; x++ {
			rgba.SetRGBA(x, y, color.RGBA{R: 10, G: 200, B: 50, A: 255})
		}
	}
	rRGBA := fastResizeImage(rgba, 17, 13).(*image.RGBA)
	if rRGBA.Bounds() != image.Rect(0, 0, 17, 13) || rRGBA.RGBAAt(8, 6) != (color.RGBA{10, 200, 50, 255}) {
		t.Fatalf("RGBA downscale = %v %+v", rRGBA.Bounds(), rRGBA.RGBAAt(8, 6))
	}

	// YCbCr across all standard JPEG subsample ratios with odd dimensions.
	for _, ratio := range []image.YCbCrSubsampleRatio{
		image.YCbCrSubsampleRatio444,
		image.YCbCrSubsampleRatio422,
		image.YCbCrSubsampleRatio420,
		image.YCbCrSubsampleRatio440,
	} {
		ycbcr := image.NewYCbCr(image.Rect(0, 0, 65, 49), ratio)
		for i := range ycbcr.Y {
			ycbcr.Y[i] = 180
		}
		for i := range ycbcr.Cb {
			ycbcr.Cb[i] = 128
			ycbcr.Cr[i] = 128
		}
		out := fastResizeImage(ycbcr, 19, 13).(*image.RGBA)
		if out.Bounds() != image.Rect(0, 0, 19, 13) {
			t.Fatalf("ratio %v bounds = %v", ratio, out.Bounds())
		}
		px := out.RGBAAt(9, 6)
		if px.R < 175 || px.R > 185 || px.A != 255 {
			t.Fatalf("ratio %v pixel = %+v", ratio, px)
		}
	}
}
