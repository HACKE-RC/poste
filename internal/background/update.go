package background

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/hacke-rc/poste/internal/buildinfo"
)

// DaemonState describes the service and its currently running executable.
type DaemonState struct {
	State      string
	SubState   string
	PID        int
	Executable string
}

func (s DaemonState) running() bool {
	return s.State == "active" && s.SubState == "running" && s.PID > 0
}

type systemctlRunner func(context.Context, ...string) ([]byte, error)

// InspectDaemon reads the service manager's runtime state rather than the configured ExecStart.
func InspectDaemon(ctx context.Context) (DaemonState, error) {
	if runtime.GOOS == "darwin" {
		return inspectLaunchdDaemon(ctx, runLaunchctl, resolveDarwinExecutable)
	}
	return inspectDaemon(ctx, runSystemctl)
}

func inspectDaemon(ctx context.Context, run systemctlRunner) (DaemonState, error) {
	if !Installed() {
		return DaemonState{State: "not installed"}, nil
	}
	out, err := daemonCommand(ctx, run, "show", ServiceName, "--property=LoadState,ActiveState,SubState,MainPID")
	if err != nil {
		return DaemonState{}, err
	}

	var state DaemonState
	var loadState, mainPID string
	for line := range strings.Lines(out) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return state, fmt.Errorf("invalid systemctl show property %q", line)
		}
		switch key {
		case "LoadState":
			loadState = value
		case "ActiveState":
			state.State = value
		case "SubState":
			state.SubState = value
		case "MainPID":
			mainPID = value
		}
	}
	if loadState == "not-found" {
		return DaemonState{State: "not installed"}, nil
	}
	if loadState != "loaded" && loadState != "masked" {
		return state, fmt.Errorf("background service has unexpected LoadState %q", loadState)
	}
	if state.State == "" || state.SubState == "" || mainPID == "" {
		return state, fmt.Errorf("systemctl show omitted background service state or MainPID")
	}
	state.PID, err = strconv.Atoi(mainPID)
	if err != nil || state.PID < 0 {
		return state, fmt.Errorf("invalid background service MainPID %q", mainPID)
	}
	if state.PID > 0 {
		state.Executable, err = os.Readlink(fmt.Sprintf("/proc/%d/exe", state.PID))
		if err != nil {
			return state, fmt.Errorf("read background process %d executable: %w", state.PID, err)
		}
		state.Executable = strings.TrimSuffix(state.Executable, " (deleted)")
	}
	return state, nil
}

// RestartDaemon waits for the service manager's restart job and verifies the running process.
// The caller owns the deadline, which must allow for the unit's 45-second stop grace.
func RestartDaemon(ctx context.Context) error {
	if runtime.GOOS == "darwin" {
		return restartLaunchdDaemon(ctx, runLaunchctl, resolveDarwinExecutable)
	}
	return restartDaemon(ctx, runSystemctl)
}

func restartDaemon(ctx context.Context, run systemctlRunner) error {
	if !Installed() {
		return fmt.Errorf("background service is not installed")
	}
	if _, err := daemonCommand(ctx, run, "restart", ServiceName); err != nil {
		return err
	}
	ready := time.NewTimer(5 * time.Second)
	defer ready.Stop()
	poll := time.NewTimer(50 * time.Millisecond)
	defer poll.Stop()
	for {
		state, err := inspectDaemon(ctx, run)
		if err == nil {
			if !state.running() {
				return fmt.Errorf("background service is not running after restart: state=%s substate=%s pid=%d", state.State, state.SubState, state.PID)
			}
			return nil
		}
		// Type=simple can report running before the child has completed exec.
		// During systemd's setup /proc/PID/exe may be absent or inaccessible.
		executablePending := errors.Is(err, os.ErrPermission) || errors.Is(err, os.ErrNotExist)
		if !state.running() || !executablePending {
			return fmt.Errorf("verify restarted background service: %w", err)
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
			return fmt.Errorf("daemon executable did not become accessible: %w", err)
		case <-poll.C:
		}
	}
}

// ProcessExecutablePath returns the path used to inspect a running daemon's
// executable binary: /proc/<pid>/exe on Linux and state.Executable on macOS.
func ProcessExecutablePath(state DaemonState) string {
	if runtime.GOOS == "linux" && state.PID > 0 {
		return fmt.Sprintf("/proc/%d/exe", state.PID)
	}
	return state.Executable
}

// DetailedStatus reports the live executable's identity, even after its file was replaced.
func DetailedStatus(ctx context.Context) (string, error) {
	state, err := InspectDaemon(ctx)
	if err != nil {
		return "", err
	}
	status := state.State
	if state.SubState != "" {
		status += " (" + state.SubState + ")"
	}
	if state.PID == 0 {
		return status, nil
	}
	status += fmt.Sprintf("\nPID: %d\nExecutable: %s", state.PID, state.Executable)
	processPath := ProcessExecutablePath(state)
	info, err := buildinfo.ReadBinary(processPath)
	if err != nil {
		return status, fmt.Errorf("read background process %d build identity: %w", state.PID, err)
	}
	status += "\nBuild: " + info.String()
	versionCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(versionCtx, processPath, "--version").Output()
	if err != nil {
		if versionCtx.Err() != nil {
			err = versionCtx.Err()
		}
		return status, fmt.Errorf("read background process %d release: %w", state.PID, err)
	}
	version := strings.TrimSpace(string(out))
	if version == "" {
		return status, fmt.Errorf("background process %d returned no release identity", state.PID)
	}
	return status + "\nReported version: " + version, nil
}

func runSystemctl(ctx context.Context, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, "systemctl", args...).CombinedOutput()
}

// userSystemctl is the one place that addresses the user's service manager. It
// returns systemctl's trimmed output even on failure, because Install/Remove and
// the daemon operations word that failure differently.
func userSystemctl(ctx context.Context, run systemctlRunner, args ...string) (string, error) {
	out, err := run(ctx, append([]string{"--user"}, args...)...)
	return strings.TrimSpace(string(out)), err
}

func daemonCommand(ctx context.Context, run systemctlRunner, args ...string) (string, error) {
	if ctx == nil {
		return "", fmt.Errorf("background service operation requires a context")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	out, err := userSystemctl(ctx, run, args...)
	if err == nil {
		return out, nil
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	command := "systemctl --user " + strings.Join(args, " ")
	if out == "" {
		return "", fmt.Errorf("%s: %w", command, err)
	}
	return "", fmt.Errorf("%s: %s: %w", command, out, err)
}
