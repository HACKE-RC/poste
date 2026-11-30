package account

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hacke-rc/poste/internal/localfs"
	"github.com/hacke-rc/poste/internal/mailbox"
	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"
)

const testGoogleClient = `{"installed":{"client_id":"synthetic-client.apps.googleusercontent.com","client_secret":"synthetic-client-secret","auth_uri":"https://untrusted.invalid/auth","token_uri":"https://untrusted.invalid/token","redirect_uris":["http://localhost"]}}`

func TestGoogleInstalledClientConfiguration(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, input := range []string{`{}`, `{"web":{"client_id":"web"}}`, `{"installed":{},"web":{}}`, `{"installed":{"client_id":"invalid","client_secret":"secret"}}`, `{"installed":{"client_id":"client.apps.googleusercontent.com","client_secret":""}}`, `{"installed":{"client_id":"bad?client.apps.googleusercontent.com","client_secret":"secret"}}`} {
		if err := ConfigureGoogle([]byte(input)); err == nil {
			t.Fatal("accepted invalid or web client")
		}
	}
	if err := ConfigureGoogle([]byte(testGoogleClient)); err != nil {
		t.Fatal(err)
	}
	config, err := googleConfig()
	if err != nil {
		t.Fatal(err)
	}
	if config.Endpoint.TokenURL != "https://oauth2.googleapis.com/token" || config.Endpoint.AuthURL != "https://accounts.google.com/o/oauth2/v2/auth" {
		t.Fatal("downloaded endpoints controlled credential destinations")
	}
	directory, err := localfs.ConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, googleClientFile)
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm()&0077 != 0 {
		t.Fatal("client config is not private", err)
	}
	data, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(data), "untrusted.invalid") {
		t.Fatal("retained downloaded endpoints", err)
	}
}

func googleTestLogin(t *testing.T, tokenHandler http.HandlerFunc, profile string) *GoogleLogin {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/token", tokenHandler)
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer synthetic-access" {
			t.Error("userinfo did not authenticate with access token")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, profile)
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	config := &oauth2.Config{ClientID: "synthetic-client.apps.googleusercontent.com", ClientSecret: "synthetic-client-secret", Scopes: []string{"openid", "email", googleMailScope}, Endpoint: oauth2.Endpoint{AuthURL: server.URL + "/auth", TokenURL: server.URL + "/token", AuthStyle: oauth2.AuthStyleInParams}}
	login, err := beginGoogle(context.Background(), config, server.URL+"/userinfo", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(login.Close)
	return login
}

func googleCallbackRequest(login *GoogleLogin, query url.Values) *http.Request {
	request := httptest.NewRequest(http.MethodGet, login.config.RedirectURL+"?"+query.Encode(), nil)
	request.Host = login.listener.Addr().String()
	return request
}

func acceptGoogleCode(t *testing.T, login *GoogleLogin) {
	t.Helper()
	response := httptest.NewRecorder()
	login.callback(response, googleCallbackRequest(login, url.Values{"state": {login.state}, "code": {"synthetic-code"}}))
	if response.Code != http.StatusOK {
		t.Fatalf("callback failed: %d", response.Code)
	}
	if strings.Contains(response.Body.String(), "synthetic-code") {
		t.Fatal("callback exposed code")
	}
}

func TestGooglePKCECallbackValidationAndSingleUse(t *testing.T) {
	login := googleTestLogin(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected exchange") }, `{}`)
	authorize, err := url.Parse(login.URL)
	if err != nil {
		t.Fatal(err)
	}
	q := authorize.Query()
	challenge := sha256.Sum256([]byte(login.verifier))
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") != base64.RawURLEncoding.EncodeToString(challenge[:]) || q.Get("state") == "" || q.Get("state") == login.verifier || q.Get("access_type") != "offline" || q.Get("prompt") != "consent select_account" {
		t.Fatal("missing state, PKCE or offline consent")
	}
	redirect, _ := url.Parse(q.Get("redirect_uri"))
	if redirect.Hostname() != "127.0.0.1" || redirect.Port() == "" || redirect.Path != "/oauth2/callback" {
		t.Fatal("callback is not a random-port loopback URL")
	}
	for _, change := range []func(*http.Request){
		func(r *http.Request) { r.URL.RawQuery = "state=wrong&code=synthetic-code" },
		func(r *http.Request) { r.Host = "attacker.invalid" },
		func(r *http.Request) { r.Method = http.MethodPost },
		func(r *http.Request) { r.URL.Path = "/other" },
		func(r *http.Request) { r.URL.RawQuery += "&state=duplicate" },
		func(r *http.Request) { r.URL.RawPath = "/oauth2%2fcallback" },
	} {
		request := googleCallbackRequest(login, url.Values{"state": {login.state}, "code": {"synthetic-code"}})
		change(request)
		response := httptest.NewRecorder()
		login.callback(response, request)
		if response.Code != http.StatusBadRequest {
			t.Fatal("invalid callback accepted")
		}
		if login.accepted {
			t.Fatal("invalid state/host/path consumed the real callback")
		}
	}
	acceptGoogleCode(t, login)
	duplicate := httptest.NewRecorder()
	login.callback(duplicate, googleCallbackRequest(login, url.Values{"state": {login.state}, "code": {"synthetic-code"}}))
	if duplicate.Code != http.StatusConflict {
		t.Fatal("accepted duplicate callback")
	}
	if _, err := http.Get(login.config.RedirectURL); err == nil {
		t.Fatal("listener stayed open after accepted callback")
	}
}

func TestGoogleCallbackDenialMalformedAndCancellation(t *testing.T) {
	for _, query := range []url.Values{{"error": {"access_denied"}}, {"code": {"one", "two"}}, {"error": {"provider-secret-details"}}, {"code": {"code"}, "error": {"access_denied"}}} {
		login := googleTestLogin(t, func(http.ResponseWriter, *http.Request) { t.Error("invalid callback exchanged") }, `{}`)
		query.Set("state", login.state)
		response := httptest.NewRecorder()
		login.callback(response, googleCallbackRequest(login, query))
		_, _, err := login.Complete(context.Background())
		if !errors.Is(err, mailbox.ErrAuthentication) || strings.Contains(err.Error(), "provider-secret-details") {
			t.Fatal("unsafe or missing callback error", err)
		}
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := ConfigureGoogle([]byte(testGoogleClient)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	login, err := BeginGoogle(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if _, _, err := login.Complete(context.Background()); !errors.Is(err, context.Canceled) {
		t.Fatal("login ignored cancellation", err)
	}
	login.Close()
	login.Close()
	if _, err := http.Get(login.config.RedirectURL); err == nil {
		t.Fatal("cancelled listener stayed open")
	}
	var empty GoogleLogin
	empty.Close()
	empty.Close()
}

func TestGoogleExchangeChecksVerifierScopeAndVerifiedIdentity(t *testing.T) {
	for _, test := range []struct {
		name, scope, profile string
		allowed              bool
	}{
		{"valid", googleMailScope, `{"sub":"synthetic-subject","email":"person@example.com","email_verified":true}`, true},
		{"missing Gmail scope", "openid email", `{"sub":"synthetic-subject","email":"person@example.com","email_verified":true}`, false},
		{"unverified", googleMailScope, `{"sub":"synthetic-subject","email":"person@example.com","email_verified":false}`, false},
		{"missing subject", googleMailScope, `{"email":"person@example.com","email_verified":true}`, false},
		{"display name", googleMailScope, `{"sub":"synthetic-subject","email":"Person <person@example.com>","email_verified":true}`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			var login *GoogleLogin
			login = googleTestLogin(t, func(w http.ResponseWriter, r *http.Request) {
				if err := r.ParseForm(); err != nil {
					t.Error(err)
				}
				if r.Form.Get("code_verifier") != login.verifier || r.Form.Get("code") != "synthetic-code" || r.Form.Get("redirect_uri") != login.config.RedirectURL || r.Form.Get("grant_type") != "authorization_code" {
					t.Error("missing authorization-code PKCE binding")
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "synthetic-access", "refresh_token": "synthetic-refresh", "token_type": "Bearer", "expires_in": 3600, "scope": test.scope})
			}, test.profile)
			acceptGoogleCode(t, login)
			identity, token, err := login.Complete(context.Background())
			if test.allowed {
				if err != nil || identity.Auth != GoogleAuth || identity.Provider != "" || identity.Key() != "person@example.com" || identity.RemoteID != "synthetic-subject" || token.RefreshToken != "synthetic-refresh" {
					t.Fatal("valid identity not connected", err)
				}
			} else if !errors.Is(err, mailbox.ErrAuthentication) {
				t.Fatal("unsafe scope or identity accepted", err)
			}
			if _, _, err := login.Complete(context.Background()); err == nil {
				t.Fatal("completed login reused")
			}
		})
	}
}

func googleTestIdentity() Identity {
	return Identity{Email: "person@example.com", Auth: GoogleAuth, ClientID: "synthetic-client.apps.googleusercontent.com", RemoteID: "synthetic-subject"}
}
func expiredGoogleToken() *oauth2.Token {
	return &oauth2.Token{AccessToken: "synthetic-expired-access", RefreshToken: "synthetic-refresh", Expiry: time.Now().Add(-time.Hour)}
}

func TestGoogleRefreshSharedConsumersPreserveGrantAndRevoke(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	keyring.MockInit()
	identity := googleTestIdentity()
	if err := SaveGoogle(identity, expiredGoogleToken()); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	var revoked atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if revoked.Load() {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":"invalid_grant","error_description":"synthetic-secret-provider-body"}`)
			return
		}
		_ = r.ParseForm()
		if r.Form.Get("refresh_token") != "synthetic-refresh" {
			t.Error("refresh grant lost")
		}
		_, _ = io.WriteString(w, `{"access_token":"synthetic-renewed","expires_in":3600,"token_type":"Bearer"}`)
	}))
	defer server.Close()
	config := &oauth2.Config{ClientID: identity.ClientID, Endpoint: oauth2.Endpoint{TokenURL: server.URL, AuthStyle: oauth2.AuthStyleInParams}}
	a := &googleTokens{identity: identity, persist: true, config: config}
	b := &googleTokens{identity: identity, persist: true, config: config}
	var group sync.WaitGroup
	for _, source := range []*googleTokens{a, b} {
		group.Add(1)
		go func(source *googleTokens) {
			defer group.Done()
			if _, err := source.Token(); err != nil {
				t.Error(err)
			}
		}(source)
	}
	group.Wait()
	if calls.Load() != 1 {
		t.Fatal("consumers did not share a single refresh")
	}
	saved, err := loadGoogleToken(identity.Email)
	if err != nil || saved.RefreshToken != "synthetic-refresh" {
		t.Fatal("refresh response discarded offline grant", err)
	}
	revoked.Store(true)
	if err := saveGoogleToken(identity.Email, expiredGoogleToken()); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Token(); !errors.Is(err, mailbox.ErrAuthentication) || strings.Contains(err.Error(), "synthetic-secret-provider-body") {
		t.Fatal("revocation did not safely require reauthentication", err)
	}
	if err := Remove(identity.Key()); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Token(); !errors.Is(err, mailbox.ErrAuthentication) {
		t.Fatal("removed account still refreshes", err)
	}
	if _, err := keyring.Get(googleKeyring, identity.Email); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatal("removal retained grant")
	}
}

func TestGoogleRemoveWaitsForInFlightRefresh(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	keyring.MockInit()
	identity := googleTestIdentity()
	if err := SaveGoogle(identity, expiredGoogleToken()); err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"synthetic-renewed","refresh_token":"synthetic-rotated","expires_in":3600,"token_type":"Bearer"}`)
	}))
	defer server.Close()
	source := &googleTokens{identity: identity, persist: true, config: &oauth2.Config{ClientID: identity.ClientID, Endpoint: oauth2.Endpoint{TokenURL: server.URL, AuthStyle: oauth2.AuthStyleInParams}}}
	refreshed := make(chan error, 1)
	go func() { _, err := source.Token(); refreshed <- err }()
	<-started
	removed := make(chan error, 1)
	go func() { removed <- Remove(identity.Key()) }()
	close(release)
	if err := <-refreshed; err != nil {
		t.Fatal(err)
	}
	if err := <-removed; err != nil {
		t.Fatal(err)
	}
	if _, err := source.Token(); !errors.Is(err, mailbox.ErrAuthentication) {
		t.Fatal("refresh resurrected removed account", err)
	}
	if _, err := keyring.Get(googleKeyring, identity.Email); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatal("refresh resurrected removed grant")
	}
}

func TestGooglePasswordUpgradePreservesKeysSettingsDraftsAndOutlook(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	keyring.MockInit()
	old := Identity{Email: "Person@example.com", Name: "Person", Signature: "Synthetic signature"}
	if err := SaveMail(old, "synthetic-password"); err != nil {
		t.Fatal(err)
	}
	old.Name, old.Signature = "Person", "Synthetic signature"
	if err := UpdateIdentity(old); err != nil {
		t.Fatal(err)
	}
	outlook := Identity{Email: old.Email, Provider: MicrosoftProvider, ClientID: "synthetic-outlook"}
	if err := SaveMicrosoft(outlook, &oauth2.Token{AccessToken: "synthetic-outlook-access"}); err != nil {
		t.Fatal(err)
	}
	registry, _ := Accounts()
	registry.Default = old.Key()
	if err := SaveAccounts(registry); err != nil {
		t.Fatal(err)
	}
	draft := DraftRecord{ID: NewDraftID(), Email: old.Key(), Draft: mailbox.Draft{Subject: "Synthetic draft"}, State: DraftStateDraft}
	if err := SaveDraftRecord(draft); err != nil {
		t.Fatal(err)
	}
	identity := googleTestIdentity()
	if err := SaveGoogle(identity, expiredGoogleToken()); err != nil {
		t.Fatal(err)
	}
	saved := IdentityFor(old.Key())
	if saved.Email != old.Email || saved.Key() != old.Key() || saved.Name != old.Name || saved.Signature != old.Signature || saved.Auth != GoogleAuth {
		t.Fatal("upgrade changed account identity or presentation")
	}
	registry, _ = Accounts()
	if len(registry.Accounts) != 2 || registry.Default != old.Key() {
		t.Fatal("upgrade replaced Outlook or lost default")
	}
	records, err := DraftRecords(old.Key())
	if err != nil || len(records) != 1 || records[0].ID != draft.ID {
		t.Fatal("upgrade orphaned draft IDs", err)
	}
	service, err := OpenService(old.Key())
	if err != nil || service.(*mailbox.Gmail).TokenSource == nil || service.(*mailbox.Gmail).Password != "" {
		t.Fatal("saved Google account opened with password", err)
	}
	if _, err := Password(old.Email); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatal("upgrade retained obsolete password")
	}
	if err := SaveGoogle(identity, &oauth2.Token{AccessToken: "synthetic-second-access"}); err != nil {
		t.Fatal("reauthentication lost existing refresh token", err)
	}
	token, err := loadGoogleToken(identity.Email)
	if err != nil || token.RefreshToken != "synthetic-refresh" {
		t.Fatal("reauthentication discarded refresh grant", err)
	}
	source := &googleTokens{identity: saved, persist: true}
	if err := SaveMail(Identity{Email: old.Email}, "synthetic-new-password"); err != nil {
		t.Fatal(err)
	}
	if _, err := source.Token(); !errors.Is(err, mailbox.ErrAuthentication) {
		t.Fatal("old OAuth consumer survived password switch", err)
	}
	if err := Remove(old.Key()); err != nil {
		t.Fatal(err)
	}
	if _, err := loadMicrosoftToken(outlook.Email); err != nil {
		t.Fatal("Google removal deleted same-address Outlook", err)
	}
	directory, _ := localfs.ConfigDir()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(directory, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{"synthetic-refresh", "synthetic-expired-access", "synthetic-second-access", "synthetic-new-password"} {
			if strings.Contains(string(data), secret) {
				t.Fatal("credentials were written to disk")
			}
		}
	}
}

type unavailableGoogleKeyring struct{}

func (unavailableGoogleKeyring) Get(string, string) (string, error) {
	return "", errors.New("synthetic-private-keyring-error")
}
func (unavailableGoogleKeyring) Set(string, string, string) error {
	return errors.New("synthetic-private-keyring-error")
}
func (unavailableGoogleKeyring) Delete(string, string) error { return keyring.ErrNotFound }

func readyGoogleTestLogin(t *testing.T) *GoogleLogin {
	t.Helper()
	login := googleTestLogin(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "synthetic-access", "refresh_token": "synthetic-refresh", "token_type": "Bearer", "expires_in": 3600, "scope": googleMailScope})
	}, `{"sub":"synthetic-subject","email":"person@example.com","email_verified":true}`)
	acceptGoogleCode(t, login)
	return login
}

func TestGoogleConnectionVerificationPersistenceAndSessionOnly(t *testing.T) {
	for _, test := range []struct {
		name                  string
		remember, unavailable bool
		verificationError     error
	}{
		{name: "remembered", remember: true},
		{name: "session"},
		{name: "keyring unavailable", remember: true, unavailable: true},
		{name: "verification failed", remember: true, verificationError: mailbox.ErrAuthentication},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			keyring.MockInit()
			if test.unavailable {
				useKeyring(t, unavailableGoogleKeyring{}, time.Second)
			}
			checked := false
			result, err := connectGoogle(context.Background(), readyGoogleTestLogin(t), test.remember, "", func(service *mailbox.Gmail) ([]mailbox.Folder, error) {
				checked = true
				if service.TokenSource == nil || service.Password != "" {
					t.Error("verification did not use OAuth")
				}
				registry, err := Accounts()
				if err != nil || len(registry.Accounts) != 0 {
					t.Error("connection saved account before verification")
				}
				return []mailbox.Folder{{Name: "INBOX"}}, test.verificationError
			})
			if !checked {
				t.Fatal("connection skipped verification")
			}
			if test.verificationError != nil {
				if !errors.Is(err, test.verificationError) {
					t.Fatal("connection ignored verification failure", err)
				}
			} else {
				if err != nil || result.Service == nil || len(result.Folders) != 1 {
					t.Fatal("connection failed", err)
				}
				defer result.Service.Close()
				source := result.Service.TokenSource.(*googleTokens)
				if source.persist != (test.remember && !test.unavailable) {
					t.Fatal("wrong persistence mode")
				}
				if test.unavailable && (result.Notice == "" || strings.Contains(result.Notice, "synthetic-private")) {
					t.Fatal("missing or unsafe session-only notice")
				}
			}
			registry, err := Accounts()
			if err != nil {
				t.Fatal(err)
			}
			wantSaved := test.remember && !test.unavailable && test.verificationError == nil
			if (len(registry.Accounts) == 1) != wantSaved {
				t.Fatal("unexpected saved accounts")
			}
		})
	}
}

func TestGoogleConnectionRejectsDifferentMailboxAndCancellation(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	keyring.MockInit()
	called := false
	_, err := connectGoogle(context.Background(), readyGoogleTestLogin(t), true, "other@example.com", func(*mailbox.Gmail) ([]mailbox.Folder, error) {
		called = true
		return nil, nil
	})
	if err == nil || called {
		t.Fatal("different mailbox reached verification")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	login := readyGoogleTestLogin(t)
	go func() {
		_, err := connectGoogle(ctx, login, true, "", func(*mailbox.Gmail) ([]mailbox.Folder, error) {
			close(started)
			<-release
			return nil, nil
		})
		done <- err
	}()
	<-started
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal("connection did not return cancellation", err)
		}
	case <-time.After(time.Second):
		close(release)
		t.Fatal("verification blocked cancellation")
	}
	close(release)
	registry, err := Accounts()
	if err != nil || len(registry.Accounts) != 0 {
		t.Fatal("cancelled or mismatched connection was saved", err)
	}
}
