//go:build linux

package keyhold

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"sync"
	"testing"
)

type testEntry struct{ name string }

func (e testEntry) Name() string               { return e.name }
func (e testEntry) IsDir() bool                { return false }
func (e testEntry) Type() fs.FileMode          { return 0 }
func (e testEntry) Info() (fs.FileInfo, error) { return nil, nil }

func testAccess(entries func() []string, open func(string) (int, error), supports func(int) bool, read func(int, uint, []byte) error, close func(int) error) deviceAccess {
	return deviceAccess{
		readDir: func(string) ([]os.DirEntry, error) {
			names := entries()
			result := make([]os.DirEntry, len(names))
			for i, name := range names {
				result[i] = testEntry{name: name}
			}
			return result, nil
		},
		open:          open,
		supportsSpace: supports,
		readState:     read,
		closeDevice:   close,
	}
}

func state(space bool) func(int, uint, []byte) error {
	return func(_ int, _ uint, bits []byte) error {
		if space {
			bits[keySpace/8] |= 1 << uint(keySpace%8)
		}
		return nil
	}
}

func TestPressedNoReadableKeyboardReportsActionableError(t *testing.T) {
	s := newSpaceKey(testAccess(
		func() []string { return []string{"event0"} },
		func(string) (int, error) { return -1, errors.New("permission denied") },
		func(int) bool { return true }, state(false), func(int) error { return nil },
	))

	_, err := s.Pressed()
	if err == nil || !strings.Contains(err.Error(), "input-group permissions") {
		t.Fatalf("Pressed error = %v, want actionable input-group guidance", err)
	}
}

func TestPressedFiltersUnsupportedDevicesAndClosesThem(t *testing.T) {
	var closed []int
	s := newSpaceKey(testAccess(
		func() []string { return []string{"event0", "event1", "mouse"} },
		func(path string) (int, error) {
			if path == "/dev/input/event0" {
				return 10, nil
			}
			return 11, nil
		},
		func(fd int) bool { return fd == 11 },
		state(true),
		func(fd int) error { closed = append(closed, fd); return nil },
	))

	pressed, err := s.Pressed()
	if err != nil || !pressed {
		t.Fatalf("Pressed = (%v, %v), want pressed without error", pressed, err)
	}
	if len(closed) != 1 || closed[0] != 10 {
		t.Fatalf("closed unsupported devices = %v, want [10]", closed)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if len(closed) != 2 || closed[1] != 11 {
		t.Fatalf("closed devices after Close = %v, want [10 11]", closed)
	}
}

func TestPressedORsSpaceAcrossReadableDevices(t *testing.T) {
	read := func(fd int, _ uint, bits []byte) error {
		if fd == 2 {
			bits[keySpace/8] = 1 << uint(keySpace%8)
		}
		return nil
	}
	s := newSpaceKey(testAccess(
		func() []string { return []string{"event0", "event1"} },
		func(path string) (int, error) {
			if strings.HasSuffix(path, "event0") {
				return 1, nil
			}
			return 2, nil
		},
		func(int) bool { return true }, read, func(int) error { return nil },
	))

	pressed, err := s.Pressed()
	if err != nil || !pressed {
		t.Fatalf("Pressed = (%v, %v), want OR=true", pressed, err)
	}
}

func TestPressedDiscoversReplacementWhileKeepingSurvivor(t *testing.T) {
	var mu sync.Mutex
	entries := []string{"event0", "event1"}
	readCalls := 0
	dirCalls := 0
	var closed []int
	read := func(fd int, _ uint, bits []byte) error {
		mu.Lock()
		defer mu.Unlock()
		readCalls++
		if fd == 1 && readCalls > 2 {
			return errors.New("unplugged")
		}
		if fd == 3 {
			bits[keySpace/8] = 1 << uint(keySpace%8)
		}
		return nil
	}
	s := newSpaceKey(testAccess(
		func() []string {
			mu.Lock()
			defer mu.Unlock()
			dirCalls++
			if dirCalls > 1 {
				return []string{"event1", "event2"}
			}
			return append([]string(nil), entries...)
		},
		func(path string) (int, error) {
			switch {
			case strings.HasSuffix(path, "event0"):
				return 1, nil
			case strings.HasSuffix(path, "event1"):
				return 2, nil
			default:
				return 3, nil
			}
		},
		func(int) bool { return true }, read,
		func(fd int) error { closed = append(closed, fd); return nil },
	))

	if pressed, err := s.Pressed(); err != nil || pressed {
		t.Fatalf("initial Pressed = (%v, %v), want false", pressed, err)
	}
	pressed, err := s.Pressed()
	if err != nil || !pressed {
		t.Fatalf("replacement Pressed = (%v, %v), want true", pressed, err)
	}
	if dirCalls != 2 {
		t.Fatalf("directory scans = %d, want one initial scan and one topology refresh", dirCalls)
	}
	if len(closed) != 1 || closed[0] != 1 {
		t.Fatalf("refresh closed descriptors = %v, want only failed fd 1", closed)
	}
}

func TestPressedReportsReleaseAfterUnplugAndReplacement(t *testing.T) {
	entries := []string{"event0"}
	var closed []int
	readCalls := 0
	s := newSpaceKey(testAccess(
		func() []string {
			if len(closed) > 0 {
				return []string{"event1"}
			}
			return entries
		},
		func(path string) (int, error) {
			if strings.HasSuffix(path, "event0") {
				return 1, nil
			}
			return 2, nil
		},
		func(int) bool { return true },
		func(fd int, _ uint, bits []byte) error {
			if fd == 1 {
				readCalls++
				if readCalls == 1 {
					bits[keySpace/8] = 1 << uint(keySpace%8)
					return nil
				}
				return errors.New("unplugged")
			}
			return nil
		},
		func(fd int) error { closed = append(closed, fd); return nil },
	))

	pressed, err := s.Pressed()
	if err != nil || !pressed {
		t.Fatalf("initial Pressed = (%v, %v), want true", pressed, err)
	}
	pressed, err = s.Pressed()
	if err != nil || pressed {
		t.Fatalf("after unplug Pressed = (%v, %v), want release false", pressed, err)
	}
}

func TestCloseIsIdempotentAndPressedAfterCloseFails(t *testing.T) {
	closeCalls := 0
	s := newSpaceKey(testAccess(
		func() []string { return []string{"event0"} },
		func(string) (int, error) { return 1, nil },
		func(int) bool { return true }, state(false),
		func(int) error { closeCalls++; return nil },
	))
	if _, err := s.Pressed(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if closeCalls != 1 {
		t.Fatalf("close calls = %d, want one", closeCalls)
	}
	if _, err := s.Pressed(); !errors.Is(err, errClosed) {
		t.Fatalf("Pressed after Close error = %v, want errClosed", err)
	}
}

func TestKeyBitSetHandlesBoundaries(t *testing.T) {
	bits := []byte{0, 0}
	bits[0] = 1 << 7
	bits[1] = 1
	for _, test := range []struct {
		key  int
		want bool
	}{
		{7, true},
		{8, true},
		{6, false},
		{16, false},
		{-1, false},
	} {
		if got := keyBitSet(bits, test.key); got != test.want {
			t.Errorf("keyBitSet(%d)=%v, want %v", test.key, got, test.want)
		}
	}
}
