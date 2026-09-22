// Package update installs a build from a local Poste checkout. It never fetches
// Git history or changes the selected branch, and never touches account data.
package update

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/gofrs/flock"
	"poste/internal/background"
	"poste/internal/buildinfo"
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
	root, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "poste", "installation.json"), nil
}

func sourceDirectory(explicit string) (string, error) {
	source := explicit
	if source == "" {
		cwd, err := os.Getwd()
		if err == nil && isPosteCheckout(cwd) {
			source = cwd
		}
	}
	if source == "" {
		path, err := receiptPath()
		if err != nil {
			return "", err
		}
		data, err := os.ReadFile(path)
		if err == nil {
			var receipt Receipt
			if err = json.Unmarshal(data, &receipt); err != nil {
				return "", fmt.Errorf("read installation record: %w", err)
			}
			source = receipt.Source
		} else if !os.IsNotExist(err) {
			return "", err
		}
	}
	if source == "" {
		return "", errors.New("no Poste checkout found; use poste --update --source /path/to/poste")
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
		return "", fmt.Errorf("%s is not a Poste Git checkout (module poste required)", source)
	}
	return source, nil
}

func isPosteCheckout(path string) bool {
	data, err := os.ReadFile(filepath.Join(path, "go.mod"))
	if err != nil {
		return false
	}
	fields := strings.Fields(string(data))
	if len(fields) < 2 || fields[0] != "module" || fields[1] != "poste" {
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
	target := options.Target
	if target == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		target = filepath.Join(home, ".local", "bin", "poste")
	}
	target, err = filepath.Abs(target)
	if err != nil {
		return err
	}
	directory := filepath.Dir(target)
	if err = os.MkdirAll(directory, 0755); err != nil {
		return err
	}
	directory, err = filepath.EvalSymlinks(directory)
	if err != nil {
		return err
	}
	target = filepath.Join(directory, filepath.Base(target))
	lock := flock.New(filepath.Join(directory, ".poste-update.lock"))
	locked, err := lock.TryLock()
	if err != nil {
		return err
	}
	if !locked {
		return errors.New("another Poste update is running")
	}
	defer lock.Unlock()
	if info, err := os.Lstat(target); err == nil && !info.Mode().IsRegular() {
		return errors.New("installation target must be a regular file, not a symlink or directory")
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	daemon, err := background.InspectDaemon(ctx)
	if err != nil {
		return fmt.Errorf("inspect daemon before update: %w", err)
	}
	active := daemon.State == "active"
	if daemon.State == "activating" || daemon.State == "deactivating" {
		return errors.New("daemon is changing state; wait for it to settle before updating")
	}
	if active && filepath.Clean(daemon.Executable) != target {
		return fmt.Errorf("daemon runs %s, not installation target %s; update its service configuration first", daemon.Executable, target)
	}
	candidate, err := os.CreateTemp(directory, ".poste-build-*")
	if err != nil {
		return err
	}
	candidatePath := candidate.Name()
	if err = candidate.Close(); err != nil {
		return err
	}
	defer os.Remove(candidatePath)
	fmt.Fprintf(out, "Building %s\n", source)
	command := exec.CommandContext(ctx, "go", "build", "-buildvcs=true", "-trimpath", "-ldflags=-s -w", "-o", candidatePath, ".")
	command.Dir = source
	command.Stdout = out
	command.Stderr = out
	if err = command.Run(); err != nil {
		return fmt.Errorf("build failed; installed version unchanged: %w", err)
	}
	if err = os.Chmod(candidatePath, 0755); err != nil {
		return err
	}
	embedded, err := buildinfo.ReadBinary(candidatePath)
	if err != nil {
		return fmt.Errorf("validate built executable: %w", err)
	}
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	data, err := exec.CommandContext(probeCtx, candidatePath, "--version-json").Output()
	cancel()
	if err != nil {
		return fmt.Errorf("new build does not support --version-json; installed version unchanged: %w", err)
	}
	var info buildinfo.Info
	if err = json.Unmarshal(data, &info); err != nil {
		return fmt.Errorf("invalid version output: %w", err)
	}
	if info.Version == "" || info.Revision == "" || info.Revision != embedded.Revision || info.Dirty != embedded.Dirty {
		return errors.New("built executable has missing or inconsistent version metadata")
	}
	checksum, err := fileHash(candidatePath)
	if err != nil {
		return err
	}
	receipt := Receipt{Source: source, Target: target, Build: info, SHA256: checksum, InstalledAt: time.Now().UTC()}
	if err = ctx.Err(); err != nil {
		return err
	}
	restart := func() error {
		if !active {
			return nil
		}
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
		installed, err := fileHash(target)
		if err != nil {
			return err
		}
		if loaded != installed {
			return errors.New("daemon is not running the installed executable")
		}
		return nil
	}
	if err = install(candidatePath, target, restart, func() error { return saveReceipt(receipt) }); err != nil {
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
	directory := filepath.Dir(target)
	backup := ""
	if _, err := os.Stat(target); err == nil {
		file, err := os.CreateTemp(directory, ".poste-previous-*")
		if err != nil {
			return err
		}
		backup = file.Name()
		file.Close()
		os.Remove(backup)
		if err = os.Link(target, backup); err != nil {
			return fmt.Errorf("preserve installed executable: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	// A failed rollback must retain the backup for manual recovery.
	removeBackup := true
	defer func() {
		if removeBackup && backup != "" {
			_ = os.Remove(backup)
		}
	}()
	if err := syncFile(candidate); err != nil {
		return err
	}
	if err := os.Rename(candidate, target); err != nil {
		return err
	}
	complete := func() error {
		if err := syncFile(directory); err != nil {
			return err
		}
		if err := restart(); err != nil {
			return err
		}
		return record()
	}
	if err := complete(); err != nil {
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
		rollback = syncFile(directory)
		if backup != "" {
			rollback = errors.Join(rollback, restart())
		}
		if rollback != nil {
			return fmt.Errorf("update failed (%v); old binary restored but daemon recovery failed: %w", err, rollback)
		}
		return fmt.Errorf("update failed; previous installation restored: %w", err)
	}
	return nil
}

func syncFile(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	return file.Sync()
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
	file, err := os.CreateTemp(directory, ".installation-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err = file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	if err = os.Rename(file.Name(), path); err != nil {
		return err
	}
	if err = syncFile(directory); err != nil {
		// Never retain a receipt for a build whose transaction will roll back.
		if os.IsNotExist(readErr) {
			return errors.Join(err, os.Remove(path))
		}
		restore, restoreErr := os.CreateTemp(directory, ".installation-rollback-*")
		if restoreErr != nil {
			return errors.Join(err, restoreErr)
		}
		defer os.Remove(restore.Name())
		_, restoreErr = restore.Write(previous)
		restoreErr = errors.Join(restoreErr, restore.Close())
		if restoreErr == nil {
			restoreErr = os.Rename(restore.Name(), path)
		}
		return errors.Join(err, restoreErr)
	}
	return nil
}
