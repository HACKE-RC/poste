package background

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestServiceUnitUsesExactExecutableAndDefaultTarget(t *testing.T) {
	unit, err := serviceUnit(`/home/me/Poste 100%/poste`)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{`ExecStart="/home/me/Poste 100%%/poste" --background-sync`, "Restart=on-failure", "WantedBy=default.target", "UMask=0077"} {
		if !strings.Contains(unit, text) {
			t.Fatalf("unit missing %q\n%s", text, unit)
		}
	}
}

func TestInstalledUsesUserSystemdDirectory(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if Installed() {
		t.Fatal("fresh config unexpectedly has a service")
	}
	path, err := servicePath()
	wantSuffix := "/systemd/user/" + ServiceName
	if runtime.GOOS == "darwin" {
		wantSuffix = "/Library/LaunchAgents/" + LaunchAgentLabel + ".plist"
	}
	if err != nil || !strings.HasSuffix(filepath.ToSlash(path), wantSuffix) {
		t.Fatalf("path=%q err=%v wantSuffix=%q", path, err, wantSuffix)
	}
}

func TestSystemdQuoteEscapesDollarAndRejectsRelativePath(t *testing.T) {
	got, err := systemdQuote(`/home/me/$USER/poste`)
	if err != nil || got != `"/home/me/$$USER/poste"` {
		t.Fatalf("systemdQuote = %q, err=%v", got, err)
	}
	if _, err := systemdQuote(`relative/poste`); err == nil {
		t.Fatal("systemdQuote accepted relative path")
	}
}

func TestInstallServiceRestoresPreviousUnitOnFailure(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	path, err := servicePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	original := "[Unit]\nDescription=previous working unit\n"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}

	// Failure on daemon-reload restores original unit.
	err = installService("/usr/local/bin/poste", func(args ...string) error {
		return errors.New("reload failed")
	})
	if err == nil {
		t.Fatal("expected installService error on daemon-reload failure")
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != original {
		t.Fatalf("unit after reload failure = %q, err=%v, want %q", string(got), err, original)
	}

	// Failure on enable --now restores original unit.
	err = installService("/usr/local/bin/poste", func(args ...string) error {
		if len(args) > 0 && args[0] == "enable" {
			return errors.New("enable failed")
		}
		return nil
	})
	if err == nil {
		t.Fatal("expected installService error on enable failure")
	}
	got, err = os.ReadFile(path)
	if err != nil || string(got) != original {
		t.Fatalf("unit after enable failure = %q, err=%v, want %q", string(got), err, original)
	}

	// Fresh install failure removes the newly written unit file.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	err = installService("/usr/local/bin/poste", func(args ...string) error {
		return errors.New("reload failed")
	})
	if err == nil {
		t.Fatal("expected fresh installService error")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("fresh install failure left unit file behind: %v", err)
	}
}
