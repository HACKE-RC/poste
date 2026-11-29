// Package update installs a build from a local Poste checkout. It never fetches
// Git history or changes the selected branch, and never touches account data.
package update

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/hacke-rc/poste/internal/background"
	"github.com/hacke-rc/poste/internal/buildinfo"
	"github.com/hacke-rc/poste/internal/localfs"

	"github.com/gofrs/flock"
)

type Options struct {
	Source string
	Target string
	Output io.Writer
}

type Receipt struct {
	Source      string         `json:"source"`
	Target      string         `json:"target"`
	Build       buildinfo.Info `json:"build"`
	SHA256      string         `json:"sha256"`
	InstalledAt time.Time      `json:"installed_at"`
}

func receiptPath() (string, error) {
	root, err := localfs.ConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "installation.json"), nil
}

// sourceDirectory prefers an explicit checkout, then the checkout recorded by
// the previous installation, and falls back to the working directory only on a
// first install so running --update inside an unrelated checkout cannot hijack
// an existing installation.
func sourceDirectory(explicit string) (string, error) {
	source := explicit
	if source == "" {
		var err error
		if source, err = recordedSource(); err != nil {
			return "", err
		}
	}
	if source == "" {
		cwd, err := os.Getwd()
		if err == nil && isPosteCheckout(cwd) {
			source = cwd
		}
	}
	if source == "" {
		return "", errors.New("no Poste checkout found. A release install updates by running the installer again:\n  curl -fsSL https://hacke-rc.github.io/poste/install.sh | sh\nA checkout updates with poste --update --source /path/to/poste")
	}
	source, err := filepath.Abs(source)
	if err != nil {
		return "", err
	}
	source, err = filepath.EvalSymlinks(source)
	if err != nil {
		return "", err
	}
	if !isPosteCheckout(source) {
		return "", fmt.Errorf("%s is not a Poste Git checkout (module %s required)", source, buildinfo.Module)
	}
	return source, nil
}

// recordedSource returns "" when nothing has been installed yet.
func recordedSource() (string, error) {
	path, err := receiptPath()
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var receipt Receipt
	if err = json.Unmarshal(data, &receipt); err != nil {
		return "", fmt.Errorf("read installation record: %w", err)
	}
	return receipt.Source, nil
}

func isPosteCheckout(path string) bool {
	data, err := os.ReadFile(filepath.Join(path, "go.mod"))
	if err != nil {
		return false
	}
	fields := strings.Fields(string(data))
	if len(fields) < 2 || fields[0] != "module" || !buildinfo.IsModule(fields[1]) {
		return false
	}
	_, err = os.Stat(filepath.Join(path, ".git"))
	return err == nil // A worktree has a .git file, not a directory.
}

func Run(ctx context.Context, options Options) error {
	out := options.Output
	if out == nil {
		out = io.Discard
	}
	source, err := sourceDirectory(options.Source)
	if err != nil {
		return err
	}
	target, err := installTarget(options.Target)
	if err != nil {
		return err
	}
	directory := filepath.Dir(target)
	lock := flock.New(filepath.Join(directory, ".poste-update.lock"))
	locked, err := lock.TryLock()
	if err != nil {
		return err
	}
	if !locked {
		return errors.New("another Poste update is running")
	}
	defer lock.Unlock()
	if err = requireReplaceable(target); err != nil {
		return err
	}
	daemon, err := daemonBeforeUpdate(ctx, target)
	if err != nil {
		return err
	}
	active := daemon.State == "active"

	candidate, err := os.CreateTemp(directory, ".poste-build-*")
	if err != nil {
		return err
	}
	defer os.Remove(candidate.Name())
	if err = candidate.Close(); err != nil {
		return err
	}
	fmt.Fprintf(out, "Building %s\n", source)
	if err = build(ctx, source, candidate.Name(), out); err != nil {
		return err
	}
	info, err := verifyBuild(ctx, candidate.Name())
	if err != nil {
		return err
	}
	checksum, err := fileHash(candidate.Name())
	if err != nil {
		return err
	}
	receipt := Receipt{Source: source, Target: target, Build: info, SHA256: checksum, InstalledAt: time.Now().UTC()}
	if err = ctx.Err(); err != nil {
		return err
	}
	previousChecksum, _ := fileHash(target)
	restart := func(expected string) func() error {
		return func() error {
			if !active {
				return nil
			}
			return restartDaemon(ctx, target, expected)
		}
	}
	if err = installWithRollback(candidate.Name(), target, restart(checksum), restart(previousChecksum), func() error { return saveReceipt(receipt) }); err != nil {
		return err
	}
	fmt.Fprintf(out, "Installed %s\n  %s\n", target, info.String())
	if active {
		fmt.Fprintln(out, "Daemon restarted and running the installed build.")
	} else {
		fmt.Fprintf(out, "Daemon %s; left unchanged.\n", daemon.State)
	}
	fmt.Fprintln(out, "Restart any open Poste terminal sessions to use the new build.")
	return nil
}

// installTarget resolves the executable path through its directory's symlinks,
// creating the directory, so the path can be compared with a running daemon's.
func installTarget(explicit string) (string, error) {
	target := explicit
	if target == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		target = filepath.Join(home, ".local", "bin", "poste")
	}
	target, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}
	directory := filepath.Dir(target)
	if err = os.MkdirAll(directory, 0755); err != nil {
		return "", err
	}
	directory, err = filepath.EvalSymlinks(directory)
	if err != nil {
		return "", err
	}
	return filepath.Join(directory, filepath.Base(target)), nil
}

func requireReplaceable(target string) error {
	info, err := os.Lstat(target)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("installation target must be a regular file, not a symlink or directory")
	}
	return nil
}

// daemonBeforeUpdate refuses an update that could not restart the daemon into
// the new build: one mid-transition, or one running some other executable.
func daemonBeforeUpdate(ctx context.Context, target string) (background.DaemonState, error) {
	daemon, err := background.InspectDaemon(ctx)
	if err != nil {
		return daemon, fmt.Errorf("inspect daemon before update: %w", err)
	}
	if daemon.State == "activating" || daemon.State == "deactivating" {
		return daemon, errors.New("daemon is changing state; wait for it to settle before updating")
	}
	if daemon.State == "active" && filepath.Clean(daemon.Executable) != target {
		return daemon, fmt.Errorf("daemon runs %s, not installation target %s; update its service configuration first", daemon.Executable, target)
	}
	return daemon, nil
}

func build(ctx context.Context, source, candidate string, out io.Writer) error {
	command := exec.CommandContext(ctx, "go", "build", "-buildvcs=true", "-trimpath", "-ldflags=-s -w", "-o", candidate, ".")
	command.Dir = source
	command.Stdout = out
	command.Stderr = out
	if err := command.Run(); err != nil {
		return fmt.Errorf("build failed; installed version unchanged: %w", err)
	}
	return os.Chmod(candidate, 0755)
}

// verifyBuild requires the identity the candidate reports when run to match
// the metadata embedded in its file.
func verifyBuild(ctx context.Context, candidate string) (buildinfo.Info, error) {
	embedded, err := buildinfo.ReadBinary(candidate)
	if err != nil {
		return buildinfo.Info{}, fmt.Errorf("validate built executable: %w", err)
	}
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	data, err := exec.CommandContext(probeCtx, candidate, "--version-json").Output()
	cancel()
	if err != nil {
		return buildinfo.Info{}, fmt.Errorf("new build does not support --version-json; installed version unchanged: %w", err)
	}
	var info buildinfo.Info
	if err = json.Unmarshal(data, &info); err != nil {
		return buildinfo.Info{}, fmt.Errorf("invalid version output: %w", err)
	}
	if info.Version == "" || info.Revision == "" || info.Revision != embedded.Revision || info.Dirty != embedded.Dirty {
		return buildinfo.Info{}, errors.New("built executable has missing or inconsistent version metadata")
	}
	return info, nil
}

// restartDaemon outlives a cancelled update: once the executable is replaced,
// the daemon must be brought to a verified state either way.
func restartDaemon(ctx context.Context, target, expectedHash string) error {
	restartCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 120*time.Second)
	defer cancel()
	if err := background.RestartDaemon(restartCtx); err != nil {
		return err
	}
	state, err := background.InspectDaemon(restartCtx)
	if err != nil {
		return err
	}
	loaded, err := fileHash(fmt.Sprintf("/proc/%d/exe", state.PID))
	if err != nil {
		return err
	}
	installed := expectedHash
	if installed == "" {
		installed, err = fileHash(target)
		if err != nil {
			return err
		}
	}
	if loaded != installed {
		return errors.New("daemon is not running the installed executable")
	}
	return nil
}

func fileHash(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	sum := sha256.New()
	if _, err = io.Copy(sum, file); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sum.Sum(nil)), nil
}

// One same-directory rename replaces the executable without truncating a running
// process's inode. Retain the original until daemon verification and receipt save.
func install(candidate, target string, restart, record func() error) error {
	return installWithRollback(candidate, target, restart, restart, record)
}

func installWithRollback(candidate, target string, restart, rollbackRestart, record func() error) error {
	directory := filepath.Dir(target)
	backup, err := preserveInstalled(target)
	if err != nil {
		return err
	}
	// A failed rollback must retain the backup for manual recovery.
	removeBackup := true
	defer func() {
		if removeBackup && backup != "" {
			_ = os.Remove(backup)
		}
	}()
	if err := localfs.Sync(candidate); err != nil {
		return err
	}
	if err := os.Rename(candidate, target); err != nil {
		return err
	}
	err = commitInstall(directory, restart, record)
	if err == nil {
		return nil
	}
	var rollback error
	if backup != "" {
		rollback = os.Rename(backup, target)
	} else {
		rollback = os.Remove(target)
	}
	if rollback != nil {
		removeBackup = false
		return fmt.Errorf("update failed (%v); rollback failed (previous binary at %s): %w", err, backup, rollback)
	}
	rollback = localfs.Sync(directory)
	if backup != "" && rollbackRestart != nil {
		rollback = errors.Join(rollback, rollbackRestart())
	}
	if rollback != nil {
		return fmt.Errorf("update failed (%v); old binary restored but daemon recovery failed: %w", err, rollback)
	}
	return fmt.Errorf("update failed; previous installation restored: %w", err)
}

// preserveInstalled hard-links the current executable under a fresh random name
// without a create-remove-link race, or returns "" when nothing is installed yet.
func preserveInstalled(target string) (string, error) {
	info, err := os.Lstat(target)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("preserve installed executable: %s is not a regular file", target)
	}
	dir := filepath.Dir(target)
	var suffix [12]byte
	for range 16 {
		if _, err := rand.Read(suffix[:]); err != nil {
			return "", fmt.Errorf("preserve installed executable: %w", err)
		}
		backup := filepath.Join(dir, ".poste-previous-"+hex.EncodeToString(suffix[:]))
		err = os.Link(target, backup)
		if err == nil {
			return backup, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("preserve installed executable: %w", err)
		}
	}
	return "", fmt.Errorf("preserve installed executable: could not allocate backup name")
}

func commitInstall(directory string, restart, record func() error) error {
	if err := localfs.Sync(directory); err != nil {
		return err
	}
	if err := restart(); err != nil {
		return err
	}
	return record()
}

func saveReceipt(receipt Receipt) error {
	path, err := receiptPath()
	if err != nil {
		return err
	}
	previous, readErr := os.ReadFile(path)
	if readErr != nil && !os.IsNotExist(readErr) {
		return readErr
	}
	directory := filepath.Dir(path)
	if err = os.MkdirAll(directory, 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(receipt, "", "  ")
	if err != nil {
		return err
	}
	if err = localfs.AtomicWrite(path, ".installation-*", data, localfs.SyncData); err != nil {
		return err
	}
	err = localfs.Sync(directory)
	if err == nil {
		return nil
	}
	// Never retain a receipt for a build whose transaction will roll back.
	if os.IsNotExist(readErr) {
		return errors.Join(err, os.Remove(path))
	}
	return errors.Join(err, localfs.AtomicWrite(path, ".installation-rollback-*", previous, localfs.JoinCloseErrors))
}
