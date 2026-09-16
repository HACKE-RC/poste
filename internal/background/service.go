package background

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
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
	if runtime.GOOS != "linux" {
		return fmt.Errorf("background installation currently requires systemd on Linux")
	}
	if _, err := exec.LookPath("systemctl"); err != nil {
		return fmt.Errorf("systemctl is unavailable")
	}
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
	if err = writeUnit(path, []byte(unit)); err != nil {
		return err
	}
	if err = systemctl("daemon-reload"); err != nil {
		_ = os.Remove(path)
		return err
	}
	if err = systemctl("enable", "--now", ServiceName); err != nil {
		_ = os.Remove(path)
		_ = systemctl("daemon-reload")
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
	if runtime.GOOS != "linux" {
		return fmt.Errorf("background installation currently requires systemd on Linux")
	}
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
}

func Status() string {
	if !Installed() {
		return "not installed"
	}
	cmd := exec.Command("systemctl", "--user", "is-active", ServiceName)
	out, err := cmd.Output()
	state := strings.TrimSpace(string(out))
	if state == "" {
		state = "inactive"
	}
	if err != nil && state == "active" {
		state = "inactive"
	}
	return state
}

func servicePath() (string, error) {
	config, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(config, "systemd", "user", ServiceName), nil
}

func serviceUnit(executable string) (string, error) {
	quoted, err := systemdQuote(executable)
	if err != nil {
		return "", err
	}
	return `[Unit]
Description=Poste background Gmail sync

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
	if strings.ContainsAny(value, "\n\r\x00") {
		return "", fmt.Errorf("executable path contains an unsupported character")
	}
	value = strings.ReplaceAll(value, "%", "%%")
	value = strings.ReplaceAll(value, "\\", "\\\\")
	value = strings.ReplaceAll(value, `"`, `\"`)
	return `"` + value + `"`, nil
}

func writeUnit(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".poste-sync-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err = file.Chmod(0600); err != nil {
		file.Close()
		return err
	}
	if _, err = file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func systemctl(args ...string) error {
	command := append([]string{"--user"}, args...)
	out, err := exec.Command("systemctl", command...).CombinedOutput()
	if err != nil {
		message := strings.TrimSpace(string(out))
		if message == "" {
			message = err.Error()
		}
		return fmt.Errorf("systemctl %s: %s", strings.Join(args, " "), message)
	}
	return nil
}
