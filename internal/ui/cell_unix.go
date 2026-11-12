//go:build unix

package ui

import (
	"math"

	"golang.org/x/sys/unix"
)

// terminalCell asks the terminal for the size of one of its cells in pixels.
// Kitty answers; many terminals answer nothing. A cell is a whole number of
// pixels, so whatever the window's size holds besides its cells is rounded
// away.
func terminalCell() (width, height int, ok bool) {
	for _, descriptor := range []int{unix.Stdout, unix.Stdin, unix.Stderr} {
		size, err := unix.IoctlGetWinsize(descriptor, unix.TIOCGWINSZ)
		if err != nil || size.Col == 0 || size.Row == 0 || size.Xpixel == 0 || size.Ypixel == 0 {
			continue
		}
		width = int(math.Round(float64(size.Xpixel) / float64(size.Col)))
		height = int(math.Round(float64(size.Ypixel) / float64(size.Row)))
		return width, height, width > 0 && height > 0
	}
	return 0, 0, false
}
