package background

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLaunchAgentPlistRendersExpectedFieldsAndEscapesXML(t *testing.T) {
	plist, err := launchAgentPlist(`/Applications/Poste & Co/<bin>/poste`)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"<key>Label</key>",
		"<string>" + LaunchAgentLabel + "</string>",
		"<key>ProgramArguments</key>",
		"<string>/Applications/Poste &amp; Co/&lt;bin&gt;/poste</string>",
		"<string>--background-sync</string>",
		"<key>RunAtLoad</key>",
		"<true/>",
		"<key>KeepAlive</key>",
		"<key>SuccessfulExit</key>",
		"<false/>",
		"<key>ThrottleInterval</key>",
		"<integer>15</integer>",
		"<key>ExitTimeOut</key>",
		"<integer>45</integer>",
		"<key>Umask</key>",
		"<integer>63</integer>",
	} {
		if !strings.Contains(plist, want) {
			t.Fatalf("plist missing %q\n%s", want, plist)
		}
	}
}

func TestLaunchAgentPlistRejectsInvalidExecutable(t *testing.T) {
	for _, bad := range []string{
		"relative/poste",
		"/usr/local/bin/poste\n--extra",
		"/usr/local/bin/poste\r",
		"/usr/local/bin/poste\x00",
	} {
		if _, err := launchAgentPlist(bad); err == nil {
			t.Fatalf("launchAgentPlist accepted %q", bad)
		}
	}
}

func TestInstallLaunchAgentRestoresPreviousPlistOnFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "Library", "LaunchAgents", LaunchAgentLabel+".plist")
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	original := "<plist>previous</plist>\n"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}

	// Failure on bootstrap restores original plist and re-bootstraps it.
	var calls []string
	err := installLaunchAgentAt(path, "/usr/local/bin/poste", "gui/501", func(args ...string) error {
		calls = append(calls, strings.Join(args, " "))
		if len(calls) == 2 && args[0] == "bootstrap" {
			return errors.New("bootstrap failed")
		}
		return nil
	})
	if err == nil {
		t.Fatal("expected installLaunchAgentAt error on bootstrap failure")
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != original {
		t.Fatalf("plist after bootstrap failure = %q, err=%v, want %q", string(got), err, original)
	}
	if len(calls) != 3 || !strings.HasPrefix(calls[0], "bootout gui/501 ") || !strings.HasPrefix(calls[2], "bootstrap gui/501 ") {
		t.Fatalf("unexpected launchctl calls: %v", calls)
	}

	// Fresh install failure removes the newly written plist.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	err = installLaunchAgentAt(path, "/usr/local/bin/poste", "gui/501", func(args ...string) error {
		if len(args) > 0 && args[0] == "bootout" {
			return errors.New("Could not find service")
		}
		return errors.New("bootstrap failed")
	})
	if err == nil {
		t.Fatal("expected fresh installLaunchAgentAt error")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("fresh install failure left plist behind: %v", err)
	}

	// Successful fresh install ignores bootout error and writes plist.
	err = installLaunchAgentAt(path, "/usr/local/bin/poste", "gui/501", func(args ...string) error {
		if len(args) > 0 && args[0] == "bootout" {
			return errors.New("Could not find service")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("fresh installLaunchAgentAt failed: %v", err)
	}
	got, err = os.ReadFile(path)
	if err != nil || !strings.Contains(string(got), "<string>/usr/local/bin/poste</string>") {
		t.Fatalf("installed plist=%q err=%v", string(got), err)
	}
}

func TestParseLaunchctlPrint(t *testing.T) {
	runningOutput := `gui/501/com.hacke-rc.poste.sync = {
	active count = 1
	path = /Users/me/Library/LaunchAgents/com.hacke-rc.poste.sync.plist
	type = LaunchAgent
	state = running

	program = /Users/me/.local/bin/poste
	arguments = {
		/Users/me/.local/bin/poste
		--background-sync
	}
	nested = {
		state = waiting
		pid = 99999
	}
	pid = 12345
	last exit code = 0
}
`
	state, err := parseLaunchctlPrint(runningOutput)
	if err != nil {
		t.Fatal(err)
	}
	want := DaemonState{State: "active", SubState: "running", PID: 12345}
	if state != want {
		t.Fatalf("running state=%+v, want %+v", state, want)
	}

	for _, tt := range []struct {
		name string
		out  string
		want DaemonState
	}{
		{
			name: "spawning",
			out:  "gui/501/com.hacke-rc.poste.sync = {\n\tstate = spawning\n}\n",
			want: DaemonState{State: "activating", SubState: "spawning"},
		},
		{
			name: "not running",
			out:  "gui/501/com.hacke-rc.poste.sync = {\n\tstate = not running\n}\n",
			want: DaemonState{State: "inactive", SubState: "not running"},
		},
		{
			name: "waiting",
			out:  "gui/501/com.hacke-rc.poste.sync = {\n\tstate = waiting\n}\n",
			want: DaemonState{State: "inactive", SubState: "waiting"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseLaunchctlPrint(tt.out)
			if err != nil || got != tt.want {
				t.Fatalf("state=%+v err=%v, want %+v", got, err, tt.want)
			}
		})
	}

	for _, bad := range []string{
		"gui/501/com.hacke-rc.poste.sync = {\n\tpid = 123\n}\n",
		"gui/501/com.hacke-rc.poste.sync = {\n\tstate = running\n\tpid = oops\n}\n",
		"gui/501/com.hacke-rc.poste.sync = {\n\tstate = running\n\tpid = -5\n}\n",
	} {
		if _, err := parseLaunchctlPrint(bad); err == nil {
			t.Fatalf("parseLaunchctlPrint accepted invalid input:\n%s", bad)
		}
	}
}

func TestInspectLaunchdDaemon(t *testing.T) {
	t.Run("not installed", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		state, err := inspectLaunchdDaemon(context.Background(), nil, nil)
		if err != nil || state != (DaemonState{State: "not installed"}) {
			t.Fatalf("state=%+v err=%v", state, err)
		}
	})

	t.Run("not loaded", func(t *testing.T) {
		installDaemonFixture(t)
		run := func(context.Context, ...string) ([]byte, error) {
			return []byte("Could not find service \"com.hacke-rc.poste.sync\" in domain for user gui: 501"), errors.New("exit status 113")
		}
		state, err := inspectLaunchdDaemon(context.Background(), run, nil)
		if err != nil || state != (DaemonState{State: "inactive", SubState: "dead"}) {
			t.Fatalf("state=%+v err=%v", state, err)
		}
	})

	t.Run("running resolves executable", func(t *testing.T) {
		installDaemonFixture(t)
		run := func(_ context.Context, args ...string) ([]byte, error) {
			if len(args) != 2 || args[0] != "print" || args[1] != launchdServiceTarget() {
				return nil, errors.New("unexpected args")
			}
			return []byte("gui/501/com.hacke-rc.poste.sync = {\n\tstate = running\n\tpid = 4321\n}\n"), nil
		}
		resolve := func(_ context.Context, pid int) (string, error) {
			if pid != 4321 {
				return "", errors.New("unexpected pid")
			}
			return "/Users/me/.local/bin/poste", nil
		}
		state, err := inspectLaunchdDaemon(context.Background(), run, resolve)
		if err != nil {
			t.Fatal(err)
		}
		want := DaemonState{State: "active", SubState: "running", PID: 4321, Executable: "/Users/me/.local/bin/poste"}
		if state != want {
			t.Fatalf("state=%+v, want %+v", state, want)
		}
	})
}

func TestRestartLaunchdDaemon(t *testing.T) {
	installDaemonFixture(t)
	kicked := false
	polls := 0
	run := func(_ context.Context, args ...string) ([]byte, error) {
		if len(args) == 3 && args[0] == "kickstart" && args[1] == "-k" && args[2] == launchdServiceTarget() {
			kicked = true
			return nil, nil
		}
		if len(args) == 2 && args[0] == "print" && args[1] == launchdServiceTarget() {
			polls++
			if polls == 1 {
				return []byte("gui/501/com.hacke-rc.poste.sync = {\n\tstate = spawning\n}\n"), nil
			}
			return []byte("gui/501/com.hacke-rc.poste.sync = {\n\tstate = running\n\tpid = 5678\n}\n"), nil
		}
		return nil, errors.New("unexpected launchctl call")
	}
	resolve := func(_ context.Context, pid int) (string, error) {
		if polls == 2 {
			return "", os.ErrNotExist
		}
		return "/Users/me/.local/bin/poste", nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := restartLaunchdDaemon(ctx, run, resolve); err != nil {
		t.Fatalf("restartLaunchdDaemon failed: %v", err)
	}
	if !kicked || polls != 3 {
		t.Fatalf("kicked=%v polls=%d, want true and 3", kicked, polls)
	}
}
