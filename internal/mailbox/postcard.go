package mailbox

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"sync"
)

// Each demo owns its bytes, but generating the same synthetic postcard for
// every demo account (and every UI test fixture) is needless work.
func postcard() []byte { return bytes.Clone(postcardPNG()) }

var postcardPNG = sync.OnceValue(func() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 640, 320))
	for y := 0; y < 320; y++ {
		for x := 0; x < 640; x++ {
			c := color.RGBA{221, 208, 177, 255}
			if math.Pow(float64(x-460), 2)+math.Pow(float64(y-80), 2) < 40*40 {
				c = color.RGBA{205, 136, 95, 255}
			}
			if float64(y) > 150+35*math.Sin(float64(x)/110) {
				c = color.RGBA{131, 157, 144, 255}
			}
			if float64(y) > 206+30*math.Sin(float64(x)/92+2) {
				c = color.RGBA{77, 111, 104, 255}
			}
			if float64(y) > 260+23*math.Sin(float64(x)/140) {
				c = color.RGBA{43, 74, 73, 255}
			}
			img.SetRGBA(x, y, c)
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
})
