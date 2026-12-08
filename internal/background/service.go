package background

import (
	"context"
	"fmt"
	"github.com/hacke-rc/poste/internal/localfs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const ServiceName = "poste-sync.service"

func Installed() bool {
	path, err := servicePath()
	if err != nil {
		return false
	}
	_, err = os.Stat(path)
	return err == nil
}

func Install(executable string) error {
	switch runtime.GOOS {
	case "linux":
		if _, err := exec.LookPath("systemctl"); err != nil {
			return fmt.Errorf("systemctl is unavailable")
		}
		return installService(executable, systemctl)
	case "darwin":
		if _, err := exec.LookPath("launchctl"); err != nil {
			return fmt.Errorf("launchctl is unavailable")
		}
		return installLaunchAgent(executable, launchctl)
	default:
		return fmt.Errorf("background installation currently requires systemd on Linux or launchd on macOS")
	}
}

func installService(executable string, run func(...string) error) error {
	path, err := servicePath()
	if err != nil {
		return err
	}
	unit, err := serviceUnit(executable)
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
	if err = localfs.AtomicWrite(path, ".poste-sync-", []byte(unit), localfs.PrivateMode); err != nil {
		return err
	}
	if err = run("daemon-reload"); err != nil {
		restore()
		return err
	}
	if err = run("enable", "--now", ServiceName); err != nil {
		restore()
		_ = run("daemon-reload")
		return err
	}
	return nil
}

func InstallCurrent() error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		return err
	}
	return Install(executable)
}

func Remove() error {
	switch runtime.GOOS {
	case "linux":
		path, err := servicePath()
		if err != nil {
			return err
		}
		if Installed() {
			if err = systemctl("disable", "--now", ServiceName); err != nil {
				return err
			}
		}
		if err = os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return systemctl("daemon-reload")
	case "darwin":
		if _, err := exec.LookPath("launchctl"); err != nil {
			return fmt.Errorf("launchctl is unavailable")
		}
		return removeLaunchAgent(launchctl)
	default:
		return fmt.Errorf("background installation currently requires systemd on Linux or launchd on macOS")
	}
}

func servicePath() (string, error) {
	if runtime.GOOS == "darwin" {
		return launchAgentPath()
	}
	config := os.Getenv("XDG_CONFIG_HOME")
	if config == "" {
		var err error
		config, err = os.UserConfigDir()
		if err != nil {
			return "", err
		}
	}
	return filepath.Join(config, "systemd", "user", ServiceName), nil
}

func serviceUnit(executable string) (string, error) {
	quoted, err := systemdQuote(executable)
	if err != nil {
		return "", err
	}
	return `[Unit]
Description=Poste background mail sync

[Service]
Type=simple
ExecStart=` + quoted + ` --background-sync
Restart=on-failure
RestartSec=15
TimeoutStopSec=45
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=full
UMask=0077

[Install]
WantedBy=default.target
`, nil
}

func systemdQuote(value string) (string, error) {
	if !filepath.IsAbs(value) || strings.ContainsAny(value, "\n\r\x00") {
		return "", fmt.Errorf("executable path contains an unsupported character")
	}
	value = strings.ReplaceAll(value, "%", "%%")
	value = strings.ReplaceAll(value, "$", "$$")
	value = strings.ReplaceAll(value, "\\", "\\\\")
	value = strings.ReplaceAll(value, `"`, `\"`)
	return `"` + value + `"`, nil
}

func systemctl(args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := userSystemctl(ctx, runSystemctl, args...)
	if err == nil {
		return nil
	}
	if out == "" {
		out = err.Error()
	}
	return fmt.Errorf("systemctl %s: %s", strings.Join(args, " "), out)
}
