package background

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func installDaemonFixture(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	path, err := servicePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("[Service]\n"), 0644); err != nil {
		t.Fatal(err)
	}
}

func fakeDaemonRunner(properties string) systemctlRunner {
	return func(_ context.Context, args ...string) ([]byte, error) {
		switch strings.Join(args, " ") {
		case "--user show " + ServiceName + " --property=LoadState,ActiveState,SubState,MainPID":
			return []byte(properties), nil
		case "--user restart " + ServiceName:
			return nil, nil
		default:
			return nil, fmt.Errorf("unsupported synthetic systemctl command: %v", args)
		}
	}
}

func TestInspectDaemonNotInstalled(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	state, err := inspectDaemon(context.Background(), nil)
	if err != nil || state != (DaemonState{State: "not installed"}) {
		t.Fatalf("state=%+v err=%v", state, err)
	}
	if err := restartDaemon(context.Background(), nil); err == nil {
		t.Fatal("restart accepted an uninstalled service")
	}
}

func TestInspectDaemonStates(t *testing.T) {
	installDaemonFixture(t)
	for _, tt := range []struct {
		name       string
		properties string
		want       DaemonState
	}{
		{"stopped", "LoadState=loaded\nActiveState=inactive\nSubState=dead\nMainPID=0\n", DaemonState{State: "inactive", SubState: "dead"}},
		{"masked", "LoadState=masked\nActiveState=inactive\nSubState=dead\nMainPID=0\n", DaemonState{State: "inactive", SubState: "dead"}},
		{"missing", "LoadState=not-found\nActiveState=inactive\nSubState=dead\nMainPID=0\n", DaemonState{State: "not installed"}},
		{"failed", "MainPID=0\nSubState=failed\nLoadState=loaded\nActiveState=failed\n", DaemonState{State: "failed", SubState: "failed"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			state, err := inspectDaemon(context.Background(), fakeDaemonRunner(tt.properties))
			if err != nil || state != tt.want {
				t.Fatalf("state=%+v err=%v, want %+v", state, err, tt.want)
			}
		})
	}
}

func TestInspectDaemonReadsRuntimeExecutable(t *testing.T) {
	installDaemonFixture(t)
	executable, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", os.Getpid()))
	if err != nil {
		t.Skipf("runtime executable unavailable: %v", err)
	}
	properties := fmt.Sprintf("LoadState=loaded\nActiveState=active\nSubState=running\nMainPID=%d\n", os.Getpid())
	state, err := inspectDaemon(context.Background(), fakeDaemonRunner(properties))
	if err != nil {
		t.Fatal(err)
	}
	if state.PID != os.Getpid() || state.Executable != strings.TrimSuffix(executable, " (deleted)") {
		t.Fatalf("runtime identity=%+v, want pid=%d executable=%q", state, os.Getpid(), executable)
	}
}

func TestInspectDaemonRejectsInvalidProperties(t *testing.T) {
	installDaemonFixture(t)
	for _, tt := range []struct {
		name       string
		properties string
	}{
		{"malformed", "LoadState=loaded\nnot a property\n"},
		{"missing state", "LoadState=loaded\nSubState=dead\nMainPID=0\n"},
		{"missing pid", "LoadState=loaded\nActiveState=inactive\nSubState=dead\n"},
		{"invalid pid", "LoadState=loaded\nActiveState=active\nSubState=running\nMainPID=oops\n"},
		{"negative pid", "LoadState=loaded\nActiveState=active\nSubState=running\nMainPID=-1\n"},
		{"load error", "LoadState=error\nActiveState=inactive\nSubState=dead\nMainPID=0\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := inspectDaemon(context.Background(), fakeDaemonRunner(tt.properties)); err == nil {
				t.Fatal("invalid systemd response accepted")
			}
		})
	}
}

func TestInspectDaemonPreservesBusError(t *testing.T) {
	installDaemonFixture(t)
	cause := errors.New("exit status 1")
	run := func(context.Context, ...string) ([]byte, error) {
		return []byte("Failed to connect to user scope bus: No medium found\n"), cause
	}
	state, err := inspectDaemon(context.Background(), run)
	if !errors.Is(err, cause) || !strings.Contains(err.Error(), "Failed to connect to user scope bus") {
		t.Fatalf("bus failure lost: state=%+v err=%v", state, err)
	}
	if state.State == "inactive" || state.State == "not installed" {
		t.Fatalf("bus failure misreported as %q", state.State)
	}
}

func TestRestartDaemonRequiresRunningProcess(t *testing.T) {
	installDaemonFixture(t)
	for _, tt := range []struct {
		name       string
		properties string
	}{
		{"stopped", "LoadState=loaded\nActiveState=inactive\nSubState=dead\nMainPID=0\n"},
		{"exited", "LoadState=loaded\nActiveState=active\nSubState=exited\nMainPID=0\n"},
		{"no pid", "LoadState=loaded\nActiveState=active\nSubState=running\nMainPID=0\n"},
		{"failed", "LoadState=loaded\nActiveState=failed\nSubState=failed\nMainPID=0\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if err := restartDaemon(context.Background(), fakeDaemonRunner(tt.properties)); err == nil {
				t.Fatal("restart succeeded without a running process")
			}
		})
	}
}

func TestRestartDaemonAllowsSystemdStopGrace(t *testing.T) {
	installDaemonFixture(t)
	if _, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", os.Getpid())); err != nil {
		t.Skipf("runtime executable unavailable: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	properties := fmt.Sprintf("LoadState=loaded\nActiveState=active\nSubState=running\nMainPID=%d\n", os.Getpid())
	respond := fakeDaemonRunner(properties)
	restarted := false
	run := func(ctx context.Context, args ...string) ([]byte, error) {
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) <= 45*time.Second {
			return nil, fmt.Errorf("restart budget cannot accommodate the 45-second stop grace")
		}
		if len(args) >= 2 && args[1] == "restart" {
			restarted = true
		} else if !restarted {
			return nil, fmt.Errorf("running state was read before the restart job completed")
		}
		return respond(ctx, args...)
	}
	if err := restartDaemon(ctx, run); err != nil {
		t.Fatalf("restart with sufficient stop grace failed: %v", err)
	}
	if !restarted {
		t.Fatal("restart succeeded without completing the systemd restart job")
	}
}

func TestRestartDaemonPreservesRestartFailure(t *testing.T) {
	installDaemonFixture(t)
	cause := errors.New("job failed")
	run := func(ctx context.Context, args ...string) ([]byte, error) {
		if len(args) >= 2 && args[1] == "restart" {
			return []byte("Restart job failed"), cause
		}
		return fakeDaemonRunner("LoadState=loaded\nActiveState=active\nSubState=running\nMainPID=1\n")(ctx, args...)
	}
	if err := restartDaemon(context.Background(), run); !errors.Is(err, cause) {
		t.Fatalf("restart failure lost: %v", err)
	}
}

func TestDaemonOperationsRespectCancellation(t *testing.T) {
	installDaemonFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := inspectDaemon(ctx, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("inspection ignored cancellation: %v", err)
	}
	if err := restartDaemon(ctx, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("restart ignored cancellation: %v", err)
	}

	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	run := func(context.Context, ...string) ([]byte, error) {
		cancel()
		return nil, errors.New("systemctl interrupted")
	}
	if err := restartDaemon(ctx, run); !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted restart lost cancellation: %v", err)
	}
}

func TestRestartWaitsForChildExecutable(t *testing.T) {
	installDaemonFixture(t)
	if _, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", os.Getpid())); err != nil {
		t.Skipf("runtime executable unavailable: %v", err)
	}
	reads := 0
	run := func(ctx context.Context, args ...string) ([]byte, error) {
		if len(args) >= 2 && args[1] == "restart" {
			return nil, nil
		}
		reads++
		pid := 2147483647 // No such Linux PID during the synthetic pre-exec window.
		if reads > 1 {
			pid = os.Getpid()
		}
		return []byte(fmt.Sprintf("LoadState=loaded\nActiveState=active\nSubState=running\nMainPID=%d\n", pid)), nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := restartDaemon(ctx, run); err != nil {
		t.Fatal(err)
	}
	if reads != 2 {
		t.Fatalf("executable readiness reads=%d", reads)
	}
}

func TestProcessExecutablePath(t *testing.T) {
	state := DaemonState{PID: 4242, Executable: "/usr/local/bin/poste"}
	got := ProcessExecutablePath(state)
	if runtime.GOOS == "linux" {
		if got != "/proc/4242/exe" {
			t.Fatalf("ProcessExecutablePath=%q, want /proc/4242/exe", got)
		}
	} else if got != "/usr/local/bin/poste" {
		t.Fatalf("ProcessExecutablePath=%q, want /usr/local/bin/poste", got)
	}
}
