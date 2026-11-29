package ui

import (
	"image"
	"image/color"

	"github.com/disintegration/imaging"
)

// fastResizeImage resizes img to w x h. For strictly-downscaled NRGBA, RGBA,
// and YCbCr images (the vast majority of email photos and PNGs), it performs
// direct integer box/area averaging straight into the destination buffer,
// avoiding full-frame float conversions and intermediate allocations.
func fastResizeImage(img image.Image, w, h int) image.Image {
	b := img.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw == w && sh == h {
		return img
	}
	if w < sw && h < sh {
		switch src := img.(type) {
		case *image.YCbCr:
			if dst := downscaleYCbCr(src, w, h); dst != nil {
				return dst
			}
		case *image.NRGBA:
			return downscaleNRGBA(src, w, h)
		case *image.RGBA:
			return downscaleRGBA(src, w, h)
		}
	}
	filter := imaging.Box
	if w > sw || h > sh {
		filter = imaging.Linear
	}
	return imaging.Resize(img, w, h, filter)
}

// fastFitImage shrinks img to fit within maxW x maxH while preserving aspect
// ratio, returning img untouched if it already fits.
func fastFitImage(img image.Image, maxW, maxH int) image.Image {
	b := img.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw <= maxW && sh <= maxH {
		return img
	}
	w, h := sw, sh
	if w > maxW {
		h = max(1, int(float64(h)*float64(maxW)/float64(w)+0.5))
		w = maxW
	}
	if h > maxH {
		w = max(1, int(float64(w)*float64(maxH)/float64(h)+0.5))
		h = maxH
	}
	return fastResizeImage(img, w, h)
}

func downscaleNRGBA(src *image.NRGBA, w, h int) *image.NRGBA {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	xBounds := make([]int, w+1)
	for dx := 0; dx <= w; dx++ {
		xBounds[dx] = dx * sw / w
	}
	baseOff := src.PixOffset(b.Min.X, b.Min.Y)
	for dy := 0; dy < h; dy++ {
		y0 := dy * sh / h
		y1 := (dy + 1) * sh / h
		dstOff := dy * dst.Stride
		for dx := 0; dx < w; dx++ {
			x0, x1 := xBounds[dx], xBounds[dx+1]
			var sr, sg, sb, sa uint64
			count := uint64((y1 - y0) * (x1 - x0))
			for sy := y0; sy < y1; sy++ {
				rowOff := baseOff + sy*src.Stride + x0*4
				for sx := x0; sx < x1; sx++ {
					a := uint64(src.Pix[rowOff+3])
					sr += uint64(src.Pix[rowOff+0]) * a
					sg += uint64(src.Pix[rowOff+1]) * a
					sb += uint64(src.Pix[rowOff+2]) * a
					sa += a
					rowOff += 4
				}
			}
			di := dstOff + dx*4
			if sa > 0 {
				half := sa / 2
				dst.Pix[di+0] = uint8((sr + half) / sa)
				dst.Pix[di+1] = uint8((sg + half) / sa)
				dst.Pix[di+2] = uint8((sb + half) / sa)
				dst.Pix[di+3] = uint8((sa + count/2) / count)
			}
		}
	}
	return dst
}

func downscaleRGBA(src *image.RGBA, w, h int) *image.RGBA {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	xBounds := make([]int, w+1)
	for dx := 0; dx <= w; dx++ {
		xBounds[dx] = dx * sw / w
	}
	baseOff := src.PixOffset(b.Min.X, b.Min.Y)
	for dy := 0; dy < h; dy++ {
		y0 := dy * sh / h
		y1 := (dy + 1) * sh / h
		dstOff := dy * dst.Stride
		for dx := 0; dx < w; dx++ {
			x0, x1 := xBounds[dx], xBounds[dx+1]
			var sr, sg, sb, sa uint32
			count := uint32((y1 - y0) * (x1 - x0))
			for sy := y0; sy < y1; sy++ {
				rowOff := baseOff + sy*src.Stride + x0*4
				for sx := x0; sx < x1; sx++ {
					sr += uint32(src.Pix[rowOff+0])
					sg += uint32(src.Pix[rowOff+1])
					sb += uint32(src.Pix[rowOff+2])
					sa += uint32(src.Pix[rowOff+3])
					rowOff += 4
				}
			}
			half := count / 2
			di := dstOff + dx*4
			dst.Pix[di+0] = uint8((sr + half) / count)
			dst.Pix[di+1] = uint8((sg + half) / count)
			dst.Pix[di+2] = uint8((sb + half) / count)
			dst.Pix[di+3] = uint8((sa + half) / count)
		}
	}
	return dst
}

func downscaleYCbCr(src *image.YCbCr, w, h int) *image.RGBA {
	var xShift, yShift uint
	switch src.SubsampleRatio {
	case image.YCbCrSubsampleRatio444:
		xShift, yShift = 0, 0
	case image.YCbCrSubsampleRatio422:
		xShift, yShift = 1, 0
	case image.YCbCrSubsampleRatio420:
		xShift, yShift = 1, 1
	case image.YCbCrSubsampleRatio440:
		xShift, yShift = 0, 1
	default:
		return nil
	}
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	xBounds := make([]int, w+1)
	for dx := 0; dx <= w; dx++ {
		xBounds[dx] = dx * sw / w
	}
	minX, minY := b.Min.X, b.Min.Y
	maxCX := ((minX + sw - 1) >> xShift) + 1
	maxCY := ((minY + sh - 1) >> yShift) + 1
	baseCX := minX >> xShift
	baseCY := minY >> yShift
	for dy := 0; dy < h; dy++ {
		y0 := dy * sh / h
		y1 := (dy + 1) * sh / h
		cy0 := (minY + y0) >> yShift
		cy1 := min(maxCY, max(cy0+1, (minY+y1)>>yShift))
		dstOff := dy * dst.Stride
		for dx := 0; dx < w; dx++ {
			x0, x1 := xBounds[dx], xBounds[dx+1]
			var sumY uint32
			countY := uint32((y1 - y0) * (x1 - x0))
			for sy := y0; sy < y1; sy++ {
				rowOff := sy*src.YStride + x0
				for sx := x0; sx < x1; sx++ {
					sumY += uint32(src.Y[rowOff])
					rowOff++
				}
			}
			cx0 := (minX + x0) >> xShift
			cx1 := min(maxCX, max(cx0+1, (minX+x1)>>xShift))
			var sumCb, sumCr uint32
			countC := uint32((cy1 - cy0) * (cx1 - cx0))
			for cy := cy0; cy < cy1; cy++ {
				rowOff := (cy-baseCY)*src.CStride + (cx0 - baseCX)
				for cx := cx0; cx < cx1; cx++ {
					sumCb += uint32(src.Cb[rowOff])
					sumCr += uint32(src.Cr[rowOff])
					rowOff++
				}
			}
			yy := uint8((sumY + countY/2) / countY)
			cb := uint8((sumCb + countC/2) / countC)
			cr := uint8((sumCr + countC/2) / countC)
			r, g, bl := color.YCbCrToRGB(yy, cb, cr)
			di := dstOff + dx*4
			dst.Pix[di+0] = r
			dst.Pix[di+1] = g
			dst.Pix[di+2] = bl
			dst.Pix[di+3] = 255
		}
	}
	return dst
}
