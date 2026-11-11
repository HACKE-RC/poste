// Package localfs owns Poste's local directories and atomic file replacement.
// Callers retain directory-creation, validation, locking, and rollback policies.
package localfs

import (
	"errors"
	"os"
	"path/filepath"
)

func ConfigDir() (string, error) {
	root, err := os.UserConfigDir()
	return filepath.Join(root, "poste"), err
}

func CacheDir() (string, error) {
	root, err := os.UserCacheDir()
	return filepath.Join(root, "poste"), err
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

// AtomicWrite replaces path only after writing and closing a same-directory
// temporary file. The parent must already exist. New files use 0600 subject to
// umask unless PrivateMode is set. A directory-sync failure occurs after rename;
// callers that need rollback must retain the old content themselves.
func AtomicWrite(path, pattern string, data []byte, flags WriteFlags) error {
	directory := filepath.Dir(path)
	file, err := os.CreateTemp(directory, pattern)
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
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
	if err = os.Rename(file.Name(), path); err != nil {
		return err
	}
	if flags&SyncDirectory != 0 {
		return Sync(directory)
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
