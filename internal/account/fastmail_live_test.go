package account

import (
	"context"
	"net/url"
	"os"
	"testing"
	"time"
)

// This check registers a public native client only. It never opens a browser,
// requests consent, exchanges a code, accesses the keyring, or connects to mail.
func TestLiveFastmailRegistration(t *testing.T) {
	if os.Getenv("POSTE_LIVE_FASTMAIL_REGISTRATION") != "1" {
		t.Skip("set POSTE_LIVE_FASTMAIL_REGISTRATION=1 for registration without consent")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	login, err := BeginFastmail(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer login.Close()
	authorize, err := url.Parse(login.URL)
	if err != nil {
		t.Fatal("invalid authorization URL")
	}
	query := authorize.Query()
	redirect, err := url.Parse(query.Get("redirect_uri"))
	if err != nil || authorize.Scheme != "https" || authorize.Host != "api.fastmail.com" || authorize.Path != "/oauth/authorize" ||
		query.Get("client_id") == "" || query.Get("response_type") != "code" || query.Get("code_challenge_method") != "S256" || query.Get("code_challenge") == "" || query.Get("state") == "" || query.Get("prompt") != "consent" ||
		!fastmailContains(login.config.Scopes, fastmailMailScope) || !fastmailContains(login.config.Scopes, "offline_access") ||
		len(query["resource"]) != 2 || !fastmailContains(query["resource"], "imap.fastmail.com") || !fastmailContains(query["resource"], "smtp.fastmail.com") ||
		redirect.Scheme != "http" || redirect.Hostname() != "127.0.0.1" || redirect.Port() == "" || redirect.Path != fastmailCallbackPath || query.Get("client_secret") != "" {
		t.Fatal("registration did not produce the required secure native mail authorization request")
	}
}
