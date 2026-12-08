package background

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/hacke-rc/poste/internal/localfs"
)

const LaunchAgentLabel = "com.hacke-rc.poste.sync"

type launchctlRunner func(context.Context, ...string) ([]byte, error)
type executableResolver func(context.Context, int) (string, error)

func launchdDomain() string {
	return fmt.Sprintf("gui/%d", os.Getuid())
}

func launchdServiceTarget() string {
	return fmt.Sprintf("%s/%s", launchdDomain(), LaunchAgentLabel)
}

func launchAgentPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", LaunchAgentLabel+".plist"), nil
}

func launchAgentPlist(executable string) (string, error) {
	if !filepath.IsAbs(executable) || strings.ContainsAny(executable, "\n\r\x00") {
		return "", fmt.Errorf("executable path contains an unsupported character")
	}
	var escaped bytes.Buffer
	if err := xml.EscapeText(&escaped, []byte(executable)); err != nil {
		return "", err
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + LaunchAgentLabel + `</string>
	<key>ProgramArguments</key>
	<array>
		<string>` + escaped.String() + `</string>
		<string>--background-sync</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<dict>
		<key>SuccessfulExit</key>
		<false/>
	</dict>
	<key>ThrottleInterval</key>
	<integer>15</integer>
	<key>ExitTimeOut</key>
	<integer>45</integer>
	<key>Umask</key>
	<integer>63</integer>
</dict>
</plist>
`, nil
}

func installLaunchAgent(executable string, run func(...string) error) error {
	path, err := launchAgentPath()
	if err != nil {
		return err
	}
	return installLaunchAgentAt(path, executable, launchdDomain(), run)
}

func installLaunchAgentAt(path, executable, domain string, run func(...string) error) error {
	plist, err := launchAgentPlist(executable)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	previous, readErr := os.ReadFile(path)
	hadPrevious := readErr == nil
	if readErr != nil && !os.IsNotExist(readErr) {
		return readErr
	}
	restore := func() {
		if hadPrevious {
			_ = localfs.AtomicWrite(path, ".poste-sync-", previous, localfs.PrivateMode)
		} else {
			_ = os.Remove(path)
		}
	}
	if err = localfs.AtomicWrite(path, ".poste-sync-", []byte(plist), localfs.PrivateMode); err != nil {
		return err
	}
	// Ignore bootout failure when the agent is not currently loaded.
	_ = run("bootout", domain, path)
	if err = run("bootstrap", domain, path); err != nil {
		restore()
		if hadPrevious {
			_ = run("bootstrap", domain, path)
		}
		return err
	}
	return nil
}

func removeLaunchAgent(run func(...string) error) error {
	path, err := launchAgentPath()
	if err != nil {
		return err
	}
	if Installed() {
		// Ignore bootout failure when the agent is not currently loaded.
		_ = run("bootout", launchdDomain(), path)
	}
	if err = os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func launchctl(args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := runLaunchctl(ctx, args...)
	if err == nil {
		return nil
	}
	text := strings.TrimSpace(string(out))
	if text == "" {
		text = err.Error()
	}
	return fmt.Errorf("launchctl %s: %s", strings.Join(args, " "), text)
}

func runLaunchctl(ctx context.Context, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, "launchctl", args...).CombinedOutput()
}

func launchdCommand(ctx context.Context, run launchctlRunner, args ...string) (string, error) {
	if ctx == nil {
		return "", fmt.Errorf("background service operation requires a context")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	raw, err := run(ctx, args...)
	out := strings.TrimSpace(string(raw))
	if err == nil {
		return out, nil
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	command := "launchctl " + strings.Join(args, " ")
	if out == "" {
		return "", fmt.Errorf("%s: %w", command, err)
	}
	return "", fmt.Errorf("%s: %s: %w", command, out, err)
}

func isLaunchctlNotFound(text string) bool {
	return strings.Contains(text, "Could not find service")
}

func parseLaunchctlPrint(out string) (DaemonState, error) {
	var state DaemonState
	var rawState string
	depth := 0
	for line := range strings.Lines(out) {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if trimmed == "}" {
			if depth > 0 {
				depth--
			}
			continue
		}
		if strings.HasSuffix(trimmed, "{") {
			depth++
			continue
		}
		if depth > 1 {
			continue
		}
		key, value, ok := strings.Cut(trimmed, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		switch key {
		case "state":
			rawState = value
		case "pid":
			pid, err := strconv.Atoi(value)
			if err != nil || pid < 0 {
				return state, fmt.Errorf("invalid background service pid %q", value)
			}
			state.PID = pid
		}
	}
	if rawState == "" {
		return state, fmt.Errorf("launchctl print omitted background service state")
	}
	switch rawState {
	case "running":
		state.State = "active"
		state.SubState = "running"
	case "spawning":
		state.State = "activating"
		state.SubState = "spawning"
	default:
		state.State = "inactive"
		state.SubState = rawState
	}
	return state, nil
}

func resolveDarwinExecutable(ctx context.Context, pid int) (string, error) {
	out, err := exec.CommandContext(ctx, "ps", "-o", "comm=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("%w: %v", os.ErrNotExist, err)
	}
	exe := strings.TrimSpace(string(out))
	if exe == "" {
		return "", os.ErrNotExist
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return exe, nil
}

func inspectLaunchdDaemon(ctx context.Context, run launchctlRunner, resolveExe executableResolver) (DaemonState, error) {
	if !Installed() {
		return DaemonState{State: "not installed"}, nil
	}
	out, err := launchdCommand(ctx, run, "print", launchdServiceTarget())
	if err != nil {
		if ctx != nil && ctx.Err() == nil && isLaunchctlNotFound(err.Error()) {
			return DaemonState{State: "inactive", SubState: "dead"}, nil
		}
		return DaemonState{}, err
	}
	state, err := parseLaunchctlPrint(out)
	if err != nil {
		return state, err
	}
	if state.PID > 0 {
		state.Executable, err = resolveExe(ctx, state.PID)
		if err != nil {
			return state, fmt.Errorf("read background process %d executable: %w", state.PID, err)
		}
	}
	return state, nil
}

func restartLaunchdDaemon(ctx context.Context, run launchctlRunner, resolveExe executableResolver) error {
	if !Installed() {
		return fmt.Errorf("background service is not installed")
	}
	if _, err := launchdCommand(ctx, run, "kickstart", "-k", launchdServiceTarget()); err != nil {
		return err
	}
	ready := time.NewTimer(5 * time.Second)
	defer ready.Stop()
	poll := time.NewTimer(50 * time.Millisecond)
	defer poll.Stop()
	for {
		state, err := inspectLaunchdDaemon(ctx, run, resolveExe)
		if err == nil {
			if state.running() && state.Executable != "" {
				return nil
			}
			if state.State != "activating" && state.State != "active" {
				return fmt.Errorf("background service is not running after restart: state=%s substate=%s pid=%d", state.State, state.SubState, state.PID)
			}
		} else {
			executablePending := errors.Is(err, os.ErrPermission) || errors.Is(err, os.ErrNotExist)
			if !state.running() || !executablePending {
				return fmt.Errorf("verify restarted background service: %w", err)
			}
		}
		if !poll.Stop() {
			select {
			case <-poll.C:
			default:
			}
		}
		poll.Reset(50 * time.Millisecond)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ready.C:
			if err != nil {
				return fmt.Errorf("daemon executable did not become accessible: %w", err)
			}
			return fmt.Errorf("background service is not running after restart: state=%s substate=%s pid=%d", state.State, state.SubState, state.PID)
		case <-poll.C:
		}
	}
}
