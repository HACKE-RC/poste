//go:build !unix

package ui

func terminalCell() (width, height int, ok bool) { return 0, 0, false }
