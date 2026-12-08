package localfs

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

const (
	stageChmod         = "chmod"
	stageWrite         = "write"
	stageSync          = "sync"
	stageClose         = "close"
	stageRename        = "rename"
	stageDirectorySync = "directory sync"
)

// failingFile is a real temporary file whose chosen steps report an error.
type failingFile struct {
	*os.File
	failures map[string]error
}

func (f failingFile) Chmod(mode os.FileMode) error {
	if err := f.failures[stageChmod]; err != nil {
		return err
	}
	return f.File.Chmod(mode)
}

// A failed write leaves half the data behind, as a full disk does.
func (f failingFile) Write(data []byte) (int, error) {
	if err := f.failures[stageWrite]; err != nil {
		n, _ := f.File.Write(data[:len(data)/2])
		return n, err
	}
	return f.File.Write(data)
}

func (f failingFile) Sync() error {
	if err := f.failures[stageSync]; err != nil {
		return err
	}
	return f.File.Sync()
}

func (f failingFile) Close() error {
	err := f.File.Close()
	if failure := f.failures[stageClose]; failure != nil {
		return failure
	}
	return err
}

// failing is the real file system with the named steps replaced by failures.
func failing(failures map[string]error) fileSystem {
	fs := osFileSystem
	fs.createTemp = func(directory, pattern string) (tempFile, error) {
		file, err := os.CreateTemp(directory, pattern)
		if err != nil {
			return nil, err
		}
		return failingFile{file, failures}, nil
	}
	if err := failures[stageRename]; err != nil {
		fs.rename = func(string, string) error { return err }
	}
	if err := failures[stageDirectorySync]; err != nil {
		fs.syncPath = func(string) error { return err }
	}
	return fs
}

func requireOnly(t *testing.T, directory string, names ...string) {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, entry := range entries {
		found = append(found, entry.Name())
	}
	if len(found) != len(names) {
		t.Fatalf("directory holds %v, want only %v", found, names)
	}
	for i, name := range names {
		if found[i] != name {
			t.Fatalf("directory holds %v, want only %v", found, names)
		}
	}
}

func TestFailureBeforeRenameKeepsPreviousContent(t *testing.T) {
	for _, stage := range []string{stageChmod, stageWrite, stageSync, stageClose, stageRename} {
		t.Run(stage, func(t *testing.T) {
			directory := t.TempDir()
			existing, absent := filepath.Join(directory, "existing"), filepath.Join(directory, "absent")
			if err := AtomicWrite(existing, ".replacement-*", []byte("previous"), SyncData); err != nil {
				t.Fatal(err)
			}
			failure := errors.New(stage + " failed")
			fs := failing(map[string]error{stage: failure})
			for _, target := range []string{existing, absent} {
				err := fs.atomicWrite(target, ".replacement-*", []byte("replacement"), SyncData|SyncDirectory|PrivateMode)
				if !errors.Is(err, failure) {
					t.Fatalf("write to %s reported %v, want %v", filepath.Base(target), err, failure)
				}
			}
			if data, err := os.ReadFile(existing); err != nil || string(data) != "previous" {
				t.Fatalf("failed replacement left %q, %v", data, err)
			}
			requireOnly(t, directory, "existing")
		})
	}
}

// A directory-sync failure happens after the rename: the caller is told, and
// finds the new content in place when it rolls back.
func TestDirectorySyncFailureIsReportedAfterReplacement(t *testing.T) {
	directory := t.TempDir()
	target := filepath.Join(directory, "target")
	if err := os.WriteFile(target, []byte("previous"), 0600); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("directory sync failed")
	fs := failing(map[string]error{stageDirectorySync: failure})
	if err := fs.atomicWrite(target, ".replacement-*", []byte("replacement"), SyncData|SyncDirectory); !errors.Is(err, failure) {
		t.Fatalf("directory-sync failure reported as %v", err)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "replacement" {
		t.Fatalf("target holds %q, %v after the rename", data, err)
	}
	requireOnly(t, directory, "target")
}

func TestUnsyncedWriteDoesNotDependOnSyncing(t *testing.T) {
	directory := t.TempDir()
	target := filepath.Join(directory, "target")
	failure := errors.New("sync failed")
	fs := failing(map[string]error{stageSync: failure, stageDirectorySync: failure})
	if err := fs.atomicWrite(target, ".replacement-*", []byte("cached"), 0); err != nil {
		t.Fatalf("unsynced write failed: %v", err)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "cached" {
		t.Fatalf("target holds %q, %v", data, err)
	}
}

func TestJoinCloseErrorsReportsWriteAndCloseFailures(t *testing.T) {
	directory := t.TempDir()
	target := filepath.Join(directory, "target")
	writeFailure, closeFailure := errors.New("write failed"), errors.New("close failed")
	fs := failing(map[string]error{stageWrite: writeFailure, stageClose: closeFailure})
	if err := fs.atomicWrite(target, ".replacement-*", []byte("replacement"), 0); !errors.Is(err, writeFailure) {
		t.Fatalf("write failure reported as %v", err)
	}
	err := fs.atomicWrite(target, ".replacement-*", []byte("replacement"), JoinCloseErrors)
	if !errors.Is(err, writeFailure) || !errors.Is(err, closeFailure) {
		t.Fatalf("joined failure reported as %v", err)
	}
	requireOnly(t, directory)
}

func TestPrivateModeOverridesRestrictiveUmask(t *testing.T) {
	target := filepath.Join(t.TempDir(), "unit")
	previous := syscall.Umask(0277)
	t.Cleanup(func() { syscall.Umask(previous) })
	if err := AtomicWrite(target, ".replacement-*", []byte("unit"), PrivateMode); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(target)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("private file mode is %v, %v", info.Mode().Perm(), err)
	}
}

func TestRenameOntoDirectoryKeepsItsContents(t *testing.T) {
	directory := t.TempDir()
	target := filepath.Join(directory, "existing")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	original := filepath.Join(target, "original")
	if err := os.WriteFile(original, []byte("preserve me"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := AtomicWrite(target, ".replacement-*", []byte("replacement"), SyncData|SyncDirectory); err == nil {
		t.Fatal("replaced a nonempty directory with a file")
	}
	if data, err := os.ReadFile(original); err != nil || string(data) != "preserve me" {
		t.Fatalf("failed replacement damaged the target: %q, %v", data, err)
	}
	requireOnly(t, directory, "existing")
}

func TestXDGOverridesConfigAndCacheDirs(t *testing.T) {
	cfgHome := t.TempDir()
	cacheHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	t.Setenv("XDG_CACHE_HOME", cacheHome)

	root, err := ConfigRoot()
	if err != nil || root != cfgHome {
		t.Fatalf("ConfigRoot() = %q, %v; want %q", root, err, cfgHome)
	}
	cfgDir, err := ConfigDir()
	if err != nil || cfgDir != filepath.Join(cfgHome, "poste") {
		t.Fatalf("ConfigDir() = %q, %v; want %q", cfgDir, err, filepath.Join(cfgHome, "poste"))
	}
	cacheDir, err := CacheDir()
	if err != nil || cacheDir != filepath.Join(cacheHome, "poste") {
		t.Fatalf("CacheDir() = %q, %v; want %q", cacheDir, err, filepath.Join(cacheHome, "poste"))
	}
}
