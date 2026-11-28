package ui

import (
	"image/color"
	"math"
	"regexp"
	"strconv"
	"testing"

	"charm.land/lipgloss/v2"
)

// Every colour the footer writes its text in stands out from the band it
// sits on, in every theme: a divider colour on the band is unreadable.
func TestFooterTextIsReadableOnTheBand(t *testing.T) {
	foreground := regexp.MustCompile(`38;2;(\d+);(\d+);(\d+)`)
	luminance := func(c color.Color) float64 {
		r, g, b, _ := c.RGBA()
		channel := func(v uint32) float64 {
			x := float64(v) / 65535
			if x <= 0.03928 {
				return x / 12.92
			}
			return math.Pow((x+0.055)/1.055, 2.4)
		}
		return 0.2126*channel(r) + 0.7152*channel(g) + 0.0722*channel(b)
	}
	defer func() { _ = SetTheme("poste") }()
	for _, theme := range themes {
		if err := SetTheme(theme.ID); err != nil {
			t.Fatal(err)
		}
		m := fixture(t)
		m.width, m.height = 140, 34
		m.setStatus("1 queued change needs review · Z shows it", true)
		band := luminance(lipgloss.Color(theme.Colors[12]))
		for _, match := range foreground.FindAllStringSubmatch(m.footerView(), -1) {
			rgb := [3]uint8{}
			for i := range rgb {
				v, _ := strconv.Atoi(match[i+1])
				rgb[i] = uint8(v)
			}
			text := luminance(color.RGBA{rgb[0], rgb[1], rgb[2], 255})
			ratio := (max(text, band) + 0.05) / (min(text, band) + 0.05)
			if ratio < 2 {
				t.Errorf("%s: footer text %v on the band has contrast %.2f", theme.ID, rgb, ratio)
			}
		}
	}
}
