package account

import "testing"

func TestLoadPreferencesCacheIsolatesMapMutations(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	p := DefaultPreferences()
	p.MutedNotificationAccounts = map[string]bool{"a@example.test": true}
	if err := SavePreferences(p); err != nil {
		t.Fatal(err)
	}
	first, err := LoadPreferences()
	if err != nil {
		t.Fatal(err)
	}
	first.MutedNotificationAccounts["b@example.test"] = true

	second, err := LoadPreferences()
	if err != nil {
		t.Fatal(err)
	}
	if second.MutedNotificationAccounts["b@example.test"] {
		t.Fatal("mutating returned Preferences corrupted cached map")
	}
}

func TestConfigureMicrosoftTenantValidatesGUIDPositions(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := ConfigureMicrosoftTenant("------------------------------------"); err == nil {
		t.Fatal("accepted all-hyphens tenant ID")
	}
	if err := ConfigureMicrosoftTenant("12345678-1234-1234-1234-123456789abc"); err != nil {
		t.Fatalf("rejected valid tenant GUID: %v", err)
	}
}
