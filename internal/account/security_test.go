package account

import "testing"

func TestParseServerRejectsMalformedHosts(t *testing.T) {
	for _, bad := range []string{
		"",
		"[]",
		"[imap.example.com:bad]",
		"[not-an-ip]",
		"imap.example.com:99999",
		"imap.example.com:0",
		"imap example.com",
		"imap.example.com\r\n",
		"imap.example.com/path",
		"user@imap.example.com",
	} {
		if host, port, err := ParseServer(bad, 993); err == nil {
			t.Fatalf("ParseServer(%q) accepted host=%q port=%d", bad, host, port)
		}
	}
	for _, tc := range []struct {
		in   string
		host string
		port int
	}{
		{"imap.example.com", "imap.example.com", 993},
		{"imap.example.com:143", "imap.example.com", 143},
		{"127.0.0.1:1143", "127.0.0.1", 1143},
		{"[::1]:1143", "::1", 1143},
		{"[::1]", "::1", 993},
	} {
		host, port, err := ParseServer(tc.in, 993)
		if err != nil || host != tc.host || port != tc.port {
			t.Fatalf("ParseServer(%q) = %q:%d err=%v, want %q:%d", tc.in, host, port, err, tc.host, tc.port)
		}
	}
}

func TestMicrosoftTenantRejectsTraversal(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("POSTE_MICROSOFT_TENANT", "..")
	if got := microsoftTenant(); got != "common" {
		t.Fatalf("microsoftTenant accepted traversal env: %q", got)
	}
	t.Setenv("POSTE_MICROSOFT_TENANT", "organizations")
	if got := microsoftTenant(); got != "organizations" {
		t.Fatalf("microsoftTenant = %q, want organizations", got)
	}
}
