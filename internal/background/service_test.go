package background

import (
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
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if Installed() {
		t.Fatal("fresh config unexpectedly has a service")
	}
	path, err := servicePath()
	if err != nil || !strings.HasSuffix(path, "/systemd/user/"+ServiceName) {
		t.Fatalf("path=%q err=%v", path, err)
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
