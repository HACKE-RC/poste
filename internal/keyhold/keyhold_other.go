//go:build !linux

// Package keyhold provides the hold-Space contract where Linux input polling
// is available and an actionable unavailable error elsewhere.
package keyhold

import "errors"

var errUnavailable = errors.New("keyhold: physical Space polling is unavailable on this platform; use the Alt+D dictation shortcut")

// SpaceKey is the unavailable-platform implementation of the Space poller.
type SpaceKey struct{}

// New creates a SpaceKey. Pressed returns an unavailable-platform error.
func New() *SpaceKey {
	return &SpaceKey{}
}

// Pressed reports that physical Space polling is unavailable on this platform.
func (*SpaceKey) Pressed() (bool, error) {
	return false, errUnavailable
}

// Close is a no-op on platforms without Linux evdev polling.
func (*SpaceKey) Close() error {
	return nil
}
