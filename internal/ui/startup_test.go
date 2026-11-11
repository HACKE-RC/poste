package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"poste/internal/mailbox"
)

func savedStartup(t *testing.T) Model {
	t.Helper()
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	if err := os.MkdirAll(filepath.Join(root, "poste"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "poste", "account.json"), []byte(`{"email":"you@gmail.com"}`), 0600); err != nil {
		t.Fatal(err)
	}
	return New(false)
}
func TestSavedAccountNeverFlashesLogin(t *testing.T) {
	m := savedStartup(t)
	if m.mode != modeConnecting || !m.busy || m.email != "you@gmail.com" {
		t.Fatal("saved account did not start restoring")
	}
	view := m.View()
	if strings.Contains(view, "APP PASSWORD") || strings.Contains(view, "EMAIL ADDRESS") || !strings.Contains(view, "Opening your inbox") {
		t.Fatal("startup rendered login form")
	}
	service := mailbox.NewDemo()
	folders, _ := service.Folders()
	n, cmd := m.Update(connected{service: service, email: m.email, folders: folders})
	m = n.(Model)
	if m.mode != modeMail || cmd == nil || strings.Contains(m.View(), "APP PASSWORD") {
		t.Fatal("restore did not go directly to mailbox")
	}
}
func TestConnectionFailureDoesNotRequestPassword(t *testing.T) {
	m := savedStartup(t)
	n, _ := m.Update(connected{email: m.email, err: fmt.Errorf("network unavailable")})
	m = n.(Model)
	if m.mode != modeConnecting || strings.Contains(m.View(), "APP PASSWORD") {
		t.Fatal("network error turned into login form")
	}
	m, cmd := key(m, "enter")
	if !m.busy || cmd == nil {
		t.Fatal("retry unavailable")
	}
}
func TestInvalidSavedCredentialsShowSignIn(t *testing.T) {
	m := savedStartup(t)
	n, _ := m.Update(connected{email: m.email, signInRequired: true, err: mailbox.ErrAuthentication})
	m = n.(Model)
	if m.mode != modeSetup || m.field != 1 || m.inputs[0].Value() != "you@gmail.com" {
		t.Fatal("sign-in recovery not initialized")
	}
}
func TestFirstRunStillShowsSetup(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := New(false)
	if m.mode != modeSetup || !strings.Contains(m.View(), "APP PASSWORD") {
		t.Fatal("first-run setup missing")
	}
}
