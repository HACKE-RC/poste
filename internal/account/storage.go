package account

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/hacke-rc/poste/internal/localfs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gofrs/flock"
)

// Fixed file names in the config directory. Per-account names are built by the
// functions below, so every file has exactly one spelling.
const (
	registryFile        = "accounts.json"
	legacyAccountFile   = "account.json"
	preferencesFile     = "preferences.json"
	microsoftClientFile = "microsoft.json"
	microsoftTenantFile = "microsoft-tenant"
)

// accountFileKey identifies one account inside file names. The "draft-" prefix
// is historical: the single saved draft was the first per-account file and
// later files embedded its whole name. Changing it would orphan existing files.
func accountFileKey(key string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(key)))
	return fmt.Sprintf("draft-%x", sum[:12])
}

func accountFile(prefix, key string) string { return prefix + accountFileKey(key) + ".json" }

func legacyDraftFile(email string) string    { return accountFile("", email) }
func contactsFile(email string) string       { return accountFile("contacts-", email) }
func searchesFile(email string) string       { return accountFile("searches-", email) }
func recentSearchesFile(email string) string { return accountFile("recent-searches-", email) }
func historyFile(email string) string        { return accountFile("history-", email) }
func operationsFile(key string) string       { return accountFile("operations-", key) }
func draftRecordPrefix(email string) string  { return "compose-" + accountFileKey(email) + "-" }

// Microsoft files are keyed by the bare address, with a longer digest than
// accountFileKey.
func microsoftFile(email, extension string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(email)))
	return fmt.Sprintf("microsoft-%x.%s", sum[:16], extension)
}

// ensureDir returns the config directory after creating it for this user only.
func ensureDir() (string, error) {
	d, err := localfs.ConfigDir()
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(d, 0700); err != nil {
		return "", err
	}
	info, err := os.Lstat(d)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("config directory %s is not a real directory", d)
	}
	if info.Mode().Perm()&0o077 != 0 {
		_ = os.Chmod(d, 0700)
	}
	return d, nil
}

// readFile returns the error of os.ReadFile unwrapped, so callers decide what
// a missing file means with errors.Is(err, os.ErrNotExist).
func readFile(name string) ([]byte, error) {
	d, err := localfs.ConfigDir()
	if err != nil {
		return nil, err
	}
	return os.ReadFile(filepath.Join(d, name))
}

// readJSON decodes one config file into v. Nothing is decoded when the file
// cannot be read; a decode error can leave v partially filled.
func readJSON(name string, v any) error {
	data, err := readFile(name)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

func writeJSON(name string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return write(name, data)
}

// write replaces a config file atomically and durably: the data is synced
// before the rename and the directory after it.
func write(name string, data []byte) error {
	d, err := ensureDir()
	if err != nil {
		return err
	}
	return localfs.AtomicWrite(filepath.Join(d, name), ".poste-*", data, localfs.SyncData|localfs.SyncDirectory)
}

// removeDurable deletes a config file and syncs the directory, so the removal
// survives a crash. A file that is already gone is not an error.
func removeDurable(name string) error {
	d, err := localfs.ConfigDir()
	if err != nil {
		return err
	}
	if err = os.Remove(filepath.Join(d, name)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return localfs.Sync(d)
}

// configFiles lists the files named prefix…suffix in name order. A config
// directory that does not exist yet has none.
func configFiles(prefix, suffix string) ([]string, error) {
	d, err := localfs.ConfigDir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(d)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() && strings.HasPrefix(name, prefix) && strings.HasSuffix(name, suffix) {
			names = append(names, name)
		}
	}
	return names, nil
}

// lockAttempt takes a file lock. It reports false, without an error, when it
// gave up because another holder kept the lock.
type lockAttempt func(*flock.Flock) (bool, error)

func lockNow(lock *flock.Flock) (bool, error) { return lock.TryLock() }

func lockWait(lock *flock.Flock) (bool, error) { return true, lock.Lock() }

// lockPolling retries at the given interval until ctx ends. A deadline that
// passes while another holder keeps the lock is a held lock; a caller that
// cancelled gets ctx.Err().
func lockPolling(ctx context.Context, interval time.Duration) lockAttempt {
	return func(lock *flock.Flock) (bool, error) {
		locked, err := lock.TryLockContext(ctx, interval)
		if errors.Is(err, context.DeadlineExceeded) {
			return false, nil
		}
		return locked, err
	}
}

// lockTimeout starts the acquisition deadline after directory preparation.
func lockTimeout(timeout, interval time.Duration) lockAttempt {
	return func(lock *flock.Flock) (bool, error) {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		return lockPolling(ctx, interval)(lock)
	}
}

// withFileLock runs fn while holding a cross-process lock on a file in the
// config directory. When acquire gives up on a held lock, fn does not run and
// busy is returned; a nil busy therefore makes a held lock a silent skip.
func withFileLock(name string, acquire lockAttempt, busy error, fn func() error) error {
	d, err := ensureDir()
	if err != nil {
		return err
	}
	lock := flock.New(filepath.Join(d, name))
	locked, err := acquire(lock)
	if err != nil {
		return err
	}
	if !locked {
		return busy
	}
	defer lock.Unlock()
	return fn()
}

var accountLocks sync.Map

// withAccountLock serializes goroutines of this process on a per-lock-file
// mutex before taking the cross-process file lock, so only other processes
// are polled.
func withAccountLock(name string, busy error, fn func() error) error {
	local, _ := accountLocks.LoadOrStore(name, &sync.Mutex{})
	mu := local.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	return withFileLock(name, lockTimeout(40*time.Second, 50*time.Millisecond), busy, fn)
}
