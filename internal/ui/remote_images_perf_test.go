package ui

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
)

func BenchmarkNormalizeRemoteImagePreview(b *testing.B) {
	img := image.NewRGBA(image.Rect(0, 0, 640, 400))
	var noise uint32 = 1
	for y := range 400 {
		for x := range 640 {
			noise = noise*1664525 + 1013904223
			n := int(noise >> 28)
			img.SetRGBA(x, y, color.RGBA{uint8(40 + x/4%160 + n), uint8(30 + y/3%160 + n), uint8(50 + (x+y)/5%140 + n), 255})
		}
	}
	var input bytes.Buffer
	if err := jpeg.Encode(&input, img, &jpeg.Options{Quality: 90}); err != nil {
		b.Fatal(err)
	}
	data := input.Bytes()
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		normalized, err := normalizeRemoteImage(data)
		if err != nil {
			b.Fatal(err)
		}
		if _, _, err := previewImage(normalized); err != nil {
			b.Fatal(err)
		}
	}
}
