package notify

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const activationLifetime = 24 * time.Hour

type activation struct {
	Target  Target    `json:"target"`
	Expires time.Time `json:"expires"`
}

type presence struct {
	PID  int       `json:"pid"`
	Seen time.Time `json:"seen"`
}

func newToken() (string, error) {
	var bytes [32]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(bytes[:]), nil
}

func tokenPath(directory, kind, token string) (string, error) {
	if len(token) != 64 {
		return "", errors.New("invalid notification token")
	}
	bytes, err := hex.DecodeString(token)
	if err != nil || len(bytes) != 32 || strings.ToLower(token) != token {
		return "", errors.New("invalid notification token")
	}
	directory, err = privateDirectory(filepath.Join(directory, kind))
	if err != nil {
		return "", err
	}
	return filepath.Join(directory, kind+"-"+token+".json"), nil
}

func saveActivation(directory string, target Target) (string, error) {
	if strings.TrimSpace(target.AccountID) == "" || target.Folder == "" || target.Message.Source != nil {
		return "", errors.New("notification target requires an account and provider message")
	}
	if _, err := messageKey(target.Folder, target.Message); err != nil {
		return "", err
	}
	target.Message = identityOnly(target.Message)
	token, err := newToken()
	if err != nil {
		return "", err
	}
	path, err := tokenPath(directory, "target", token)
	if err != nil {
		return "", err
	}
	err = withLock(context.Background(), directory, "activation", func() error {
		entries, err := os.ReadDir(filepath.Dir(path))
		if err != nil {
			return err
		}
		active := 0
		for _, entry := range entries {
			if !strings.HasPrefix(entry.Name(), "target-") || !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			name := filepath.Join(filepath.Dir(path), entry.Name())
			var saved activation
			if readJSON(name, &saved) == nil && time.Now().Before(saved.Expires) {
				active++
			} else {
				_ = os.Remove(name)
				expired := strings.TrimSuffix(strings.TrimPrefix(entry.Name(), "target-"), ".json")
				if request, err := tokenPath(directory, "request", expired); err == nil {
					_ = os.Remove(request)
				}
			}
		}
		if active >= maxDeliveryReceipts {
			return errors.New("too many active notification links")
		}
		return atomicJSON(path, activation{Target: target, Expires: time.Now().Add(activationLifetime)})
	})
	return token, err
}

func loadActivation(directory, token string) (activation, error) {
	var target activation
	path, err := tokenPath(directory, "target", token)
	if err != nil {
		return target, err
	}
	if err := readJSON(path, &target); err != nil {
		return target, err
	}
	if !time.Now().Before(target.Expires) {
		_ = os.Remove(path)
		return target, errors.New("notification link has expired")
	}
	if target.Target.AccountID == "" || target.Target.Folder == "" || target.Target.Message.Source != nil {
		return target, errors.New("invalid notification target")
	}
	if _, err := messageKey(target.Target.Folder, target.Target.Message); err != nil {
		return target, err
	}
	return target, nil
}

// RequestOpen is the --open-message TOKEN entrypoint. It queues a validated
// private request and reports whether an existing TUI can consume it. If false,
// the CLI should continue into its normal TUI startup, not open another terminal.
func RequestOpen(ctx context.Context, token string) (bool, error) {
	directory, err := privateDirectory("")
	if err != nil {
		return false, err
	}
	return requestOpen(ctx, directory, token)
}

func requestOpen(ctx context.Context, directory, token string) (running bool, err error) {
	err = withLock(ctx, directory, "activation", func() error {
		if _, err := loadActivation(directory, token); err != nil {
			return err
		}
		path, err := tokenPath(directory, "request", token)
		if err != nil {
			return err
		}
		if err := atomicJSON(path, struct{ Created time.Time }{time.Now()}); err != nil {
			return err
		}
		running = activeUI(directory)
		return nil
	})
	return running, err
}

// Pulse registers this process as an active TUI. Call approximately once a
// second, only from the interactive process (never the worker or listener).
func Pulse() error {
	directory, err := privateDirectory("")
	if err != nil {
		return err
	}
	directory, err = privateDirectory(filepath.Join(directory, "ui"))
	if err != nil {
		return err
	}
	return atomicJSON(filepath.Join(directory, "ui-"+strconv.Itoa(os.Getpid())+".json"), presence{PID: os.Getpid(), Seen: time.Now()})
}

func ClearPresence() {
	directory, err := privateDirectory("")
	if err == nil {
		_ = os.Remove(filepath.Join(directory, "ui", "ui-"+strconv.Itoa(os.Getpid())+".json"))
	}
}

func activeUI(directory string) bool {
	directory, err := privateDirectory(filepath.Join(directory, "ui"))
	if err != nil {
		return false
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return false
	}
	active := false
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "ui-") || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(directory, entry.Name())
		var p presence
		if readJSON(path, &p) == nil && p.PID > 0 && time.Since(p.Seen) >= 0 && time.Since(p.Seen) < 5*time.Second && syscall.Kill(p.PID, 0) == nil {
			active = true
		} else {
			_ = os.Remove(path)
		}
	}
	return active
}

// PollOpen consumes one clicked target whose account is explicitly allowlisted.
// Tokens are single use. A request for a removed or different account is rejected
// rather than falling back to the current account.
func PollOpen(ctx context.Context, allowedAccounts []string) (*Target, error) {
	directory, err := privateDirectory("")
	if err != nil {
		return nil, err
	}
	return pollOpen(ctx, directory, allowedAccounts)
}

func pollOpen(ctx context.Context, directory string, allowedAccounts []string) (target *Target, err error) {
	err = withLock(ctx, directory, "activation", func() error {
		requests, err := privateDirectory(filepath.Join(directory, "request"))
		if err != nil {
			return err
		}
		entries, err := os.ReadDir(requests)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			name := entry.Name()
			if !strings.HasPrefix(name, "request-") || !strings.HasSuffix(name, ".json") {
				continue
			}
			token := strings.TrimSuffix(strings.TrimPrefix(name, "request-"), ".json")
			path, err := tokenPath(directory, "request", token)
			if err != nil {
				continue
			}
			request, err := loadActivation(directory, token)
			if err != nil {
				_ = os.Remove(path)
				return err
			}
			allowed := false
			for _, account := range allowedAccounts {
				if strings.EqualFold(account, request.Target.AccountID) {
					allowed = true
					break
				}
			}
			if !allowed {
				_ = os.Remove(path)
				return errors.New("notification account is no longer available")
			}
			if err := os.Remove(path); err != nil {
				return err
			}
			targetPath, _ := tokenPath(directory, "target", token)
			if err := os.Remove(targetPath); err != nil {
				return err
			}
			target = &request.Target
			return nil
		}
		return nil
	})
	return target, err
}

func activateClick(ctx context.Context, directory, token string) error {
	running, err := requestOpen(ctx, directory, token)
	if err != nil || running {
		return err
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	return launchTerminal(executable, token)
}

// No shell or command-string interpolation: only installed terminal executables
// with fixed argv conventions. Neither sender data nor account IDs enter argv.
func launchTerminal(executable, token string) error {
	candidates := []struct {
		name string
		args []string
	}{
		{"x-terminal-emulator", []string{"-e"}},
		{"kitty", nil},
		{"foot", nil},
		{"wezterm", []string{"start", "--"}},
		{"gnome-terminal", []string{"--"}},
		{"konsole", []string{"-e"}},
		{"alacritty", []string{"-e"}},
		{"xterm", []string{"-e"}},
	}
	for _, candidate := range candidates {
		path, err := exec.LookPath(candidate.name)
		if err != nil {
			continue
		}
		args := append(candidate.args, executable, "--open-message", token)
		command := exec.Command(path, args...)
		command.Stdin, command.Stdout, command.Stderr = nil, nil, nil
		command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := command.Start(); err != nil {
			continue
		}
		_ = command.Process.Release()
		return nil
	}
	return fmt.Errorf("no supported terminal installed; open Poste to read the notification")
}
