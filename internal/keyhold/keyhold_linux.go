//go:build linux

// Package keyhold polls the Linux input subsystem for the physical Space key.
package keyhold

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	inputDirectory = "/dev/input"
	eventPrefix    = "event"

	eventKey = 0x01
	keySpace = 57

	// The bitmaps only need to include KEY_SPACE. Keeping them small also keeps
	// the ioctl request independent of newer key codes in the kernel headers.
	keyBitmapBytes = keySpace/8 + 1

	// Linux's _IOC encoding, as used by the input UAPI on supported Linux
	// architectures. EVIOCGBIT and EVIOCGKEY are _IOR requests.
	iocRead      = 2
	iocTypeShift = 8
	iocSizeShift = 16
)

var errClosed = errors.New("keyhold: SpaceKey is closed")

// SpaceKey reports whether the physical Space key is currently pressed.
//
// A SpaceKey owns cached read-only descriptors for suitable /dev/input/event*
// devices. It is safe to call Pressed and Close from different goroutines.
type SpaceKey struct {
	mu      sync.Mutex
	devices []device
	closed  bool
}

type device struct {
	path string
	fd   int
}

// New creates a SpaceKey. Device access is lazy; Pressed reports an actionable
// error if no readable keyboard device can be found.
func New() *SpaceKey {
	return &SpaceKey{}
}

// Pressed reports the current state of Space. It never consumes input events.
// If cached devices disappear, they are discarded and a fresh device probe is
// attempted. An error is returned when no device can provide a state.
func (s *SpaceKey) Pressed() (bool, error) {
	if s == nil {
		return false, errors.New("keyhold: nil SpaceKey")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return false, errClosed
	}
	if len(s.devices) == 0 {
		if err := s.discoverLocked(); err != nil {
			return false, err
		}
	}

	pressed, usable, err := s.readLocked()
	if usable > 0 {
		return pressed, nil
	}

	// Every cached descriptor failed, which commonly means the keyboard was
	// unplugged. Re-probe before reporting failure so a replacement keyboard is
	// picked up without restarting Poste.
	if probeErr := s.discoverLocked(); probeErr != nil {
		return false, fmt.Errorf("keyhold: input devices became unavailable: %w", probeErr)
	}
	pressed, usable, readErr := s.readLocked()
	if usable > 0 {
		return pressed, nil
	}
	if readErr != nil {
		return false, fmt.Errorf("keyhold: cannot read Space state: %w", readErr)
	}
	if err != nil {
		return false, fmt.Errorf("keyhold: cannot read Space state: %w", err)
	}
	return false, errors.New("keyhold: no input device provided a Space state")
}

// Close releases all cached device descriptors. It is safe to call repeatedly.
func (s *SpaceKey) Close() error {
	if s == nil {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed {
		return nil
	}
	s.closed = true
	return s.closeDevicesLocked()
}

// readLocked samples every cached device. A failed descriptor is removed so a
// later call does not keep retrying a device that was unplugged.
func (s *SpaceKey) readLocked() (pressed bool, usable int, readErr error) {
	remaining := s.devices[:0]
	for _, d := range s.devices {
		var state [keyBitmapBytes]byte
		if err := inputIoctl(d.fd, evioCGKey(len(state)), state[:]); err != nil {
			_ = unix.Close(d.fd)
			if readErr == nil {
				readErr = fmt.Errorf("%s: %w", d.path, err)
			}
			continue
		}

		remaining = append(remaining, d)
		usable++
		if state[keySpace/8]&(1<<uint(keySpace%8)) != 0 {
			pressed = true
		}
	}
	s.devices = remaining
	return pressed, usable, readErr
}

// discoverLocked scans event* nodes, retaining only read-only devices that
// advertise KEY_SPACE. It deliberately does not inspect names, read events,
// grab devices, or alter device configuration.
func (s *SpaceKey) discoverLocked() error {
	entries, err := os.ReadDir(inputDirectory)
	if err != nil {
		return fmt.Errorf("cannot scan %s: %w", inputDirectory, err)
	}

	// A failed read removed all cached devices. Keep this helper defensive in
	// case it is called after a future probe policy change.
	if len(s.devices) != 0 {
		if err := s.closeDevicesLocked(); err != nil {
			return fmt.Errorf("cannot reset input devices: %w", err)
		}
	}

	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, eventPrefix) {
			continue
		}
		path := filepath.Join(inputDirectory, name)
		fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC, 0)
		if err != nil {
			// Individual event nodes can disappear during enumeration or be
			// unreadable. They are intentionally ignored; all-node failure is
			// surfaced below.
			continue
		}

		if !supportsSpace(fd) {
			_ = unix.Close(fd)
			continue
		}
		s.devices = append(s.devices, device{path: path, fd: fd})
	}

	if len(s.devices) == 0 {
		return errors.New("no readable /dev/input/event* device advertises KEY_SPACE; check input-group permissions")
	}
	return nil
}

func (s *SpaceKey) closeDevicesLocked() error {
	var closeErr error
	for _, d := range s.devices {
		if err := unix.Close(d.fd); err != nil && closeErr == nil {
			closeErr = fmt.Errorf("%s: %w", d.path, err)
		}
	}
	s.devices = nil
	return closeErr
}

func supportsSpace(fd int) bool {
	var bits [keyBitmapBytes]byte
	if err := inputIoctl(fd, evioCGBit(eventKey, len(bits)), bits[:]); err != nil {
		return false
	}
	return bits[keySpace/8]&(1<<uint(keySpace%8)) != 0
}

func inputIoctl(fd int, request uint, data []byte) error {
	if len(data) == 0 {
		return errors.New("empty ioctl buffer")
	}
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), uintptr(request), uintptr(unsafe.Pointer(&data[0])))
	if errno != 0 {
		return errno
	}
	return nil
}

func evioCGBit(eventType, size int) uint {
	return ioc(iocRead, int('E'), 0x20+eventType, size)
}

func evioCGKey(size int) uint {
	return ioc(iocRead, int('E'), 0x18, size)
}

func ioc(direction, typ, number, size int) uint {
	return uint(direction<<30 | typ<<iocTypeShift | number | size<<iocSizeShift)
}
