// Package localfs owns Poste's local directories and atomic file replacement.
// Callers retain directory-creation, validation, locking, and rollback policies.
package localfs

import (
	"errors"
	"os"
	"path/filepath"
)

func ConfigRoot() (string, error) {
	if root := os.Getenv("XDG_CONFIG_HOME"); root != "" {
		return root, nil
	}
	return os.UserConfigDir()
}

func ConfigDir() (string, error) {
	root, err := ConfigRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "poste"), nil
}

func CacheDir() (string, error) {
	if root := os.Getenv("XDG_CACHE_HOME"); root != "" {
		return filepath.Join(root, "poste"), nil
	}
	root, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "poste"), nil
}

// WriteFlags express the different guarantees of cache, journal, service, and
// installation-receipt writes. With no flags, replacement is atomic but unsynced.
type WriteFlags uint8

const (
	SyncData WriteFlags = 1 << iota
	SyncDirectory
	// PrivateMode sets 0600 explicitly, independent of the process umask.
	PrivateMode
	// JoinCloseErrors retains both write and close errors during receipt rollback.
	JoinCloseErrors
)

// tempFile is the part of *os.File a replacement writes through.
type tempFile interface {
	Name() string
	Chmod(os.FileMode) error
	Write([]byte) (int, error)
	Sync() error
	Close() error
}

// fileSystem holds the operating-system steps of a replacement, so tests can
// fail each one. Production code only ever uses osFileSystem.
type fileSystem struct {
	createTemp func(directory, pattern string) (tempFile, error)
	rename     func(from, to string) error
	syncPath   func(path string) error
}

var osFileSystem = fileSystem{
	createTemp: func(directory, pattern string) (tempFile, error) {
		file, err := os.CreateTemp(directory, pattern)
		if err != nil {
			return nil, err
		}
		return file, nil
	},
	rename:   os.Rename,
	syncPath: Sync,
}

// AtomicWrite replaces path only after writing and closing a same-directory
// temporary file. The parent must already exist. New files use 0600 subject to
// umask unless PrivateMode is set. A directory-sync failure occurs after rename;
// callers that need rollback must retain the old content themselves.
func AtomicWrite(path, pattern string, data []byte, flags WriteFlags) error {
	return osFileSystem.atomicWrite(path, pattern, data, flags)
}

func (fs fileSystem) atomicWrite(path, pattern string, data []byte, flags WriteFlags) error {
	directory := filepath.Dir(path)
	file, err := fs.createTemp(directory, pattern)
	if err != nil {
		return err
	}
	renamed := false
	defer func() {
		if !renamed {
			_ = os.Remove(file.Name())
		}
	}()
	if flags&PrivateMode != 0 {
		if err = file.Chmod(0600); err != nil {
			file.Close()
			return err
		}
	}
	_, err = file.Write(data)
	if err == nil && flags&SyncData != 0 {
		err = file.Sync()
	}
	closeErr := file.Close()
	if flags&JoinCloseErrors != 0 {
		err = errors.Join(err, closeErr)
	} else if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = fs.rename(file.Name(), path); err != nil {
		return err
	}
	renamed = true
	if flags&SyncDirectory != 0 {
		return fs.syncPath(directory)
	}
	return nil
}

// Sync flushes an existing file or directory without changing its contents.
func Sync(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	return file.Sync()
}
