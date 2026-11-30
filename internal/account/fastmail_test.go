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
	"strings"
	"testing"
	"time"

	"github.com/hacke-rc/poste/internal/mailbox"
)

type fastmailRoundTripper func(*http.Request) (*http.Response, error)

func (f fastmailRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func fastmailTestResponse(status int, value any) *http.Response {
	data, _ := json.Marshal(value)
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(data)))}
}

func fastmailTestMetadata() fastmailMetadata {
	return fastmailMetadata{Issuer: fastmailIssuer, Registration: fastmailIssuer + "/oauth/register", Authorization: fastmailIssuer + "/oauth/authorize", Token: fastmailTokenURL,
		Revocation: fastmailIssuer + "/oauth/revoke", RevocationAuth: []string{"none"}, Scopes: []string{fastmailMailScope, "offline_access"}, ResponseTypes: []string{"code"},
		GrantTypes: []string{"authorization_code", "refresh_token"}, AuthMethods: []string{"none"}, ChallengeMethods: []string{"S256"}, IssuerResponse: true,
		Resources: []string{"imap.fastmail.com", "smtp.fastmail.com"}}
}

func fastmailTestClient(t *testing.T, token func(*http.Request) (*http.Response, error), registration func(*fastmailRegistration)) *http.Client {
	t.Helper()
	return &http.Client{Transport: fastmailRoundTripper(func(r *http.Request) (*http.Response, error) {
		if r.URL.Scheme != "https" || r.URL.Host != "api.fastmail.com" || r.Header.Get("Authorization") != "" {
			t.Errorf("unsafe endpoint or client authentication: %s", r.URL)
		}
		switch r.URL.Path {
		case "/.well-known/oauth-authorization-server":
			return fastmailTestResponse(http.StatusOK, fastmailTestMetadata()), nil
		case "/oauth/register":
			if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
				t.Error("registration is not JSON POST")
			}
			data, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatal(err)
			}
			var requested fastmailRegistration
			if err := json.Unmarshal(data, &requested); err != nil {
				t.Fatal(err)
			}
			for _, absent := range []string{"client_secret", "client_uri", "logo_uri", "tos_uri", "policy_uri"} {
				if strings.Contains(string(data), `"`+absent+`"`) {
					t.Errorf("invented branding or public client secret: %s", absent)
				}
			}
			if len(requested.Redirects) != 1 || requested.Redirects[0] != fastmailRedirect || requested.AuthMethod != "none" || requested.Name != "Poste" || requested.Version == "" || requested.SoftwareID == "" || requested.DPoP {
				t.Error("invalid public native registration")
			}
			requested.ClientID = "synthetic-fastmail-client"
			if registration != nil {
				registration(&requested)
			}
			return fastmailTestResponse(http.StatusCreated, requested), nil
		case "/oauth/refresh":
			if token == nil {
				t.Error("unexpected token exchange")
				return fastmailTestResponse(http.StatusBadRequest, map[string]string{"error": "invalid_grant"}), nil
			}
			return token(r)
		default:
			t.Errorf("unexpected endpoint: %s", r.URL)
			return fastmailTestResponse(http.StatusNotFound, nil), nil
		}
	})}
}

func fastmailTestTokenResponse(refresh string) map[string]any {
	return map[string]any{"access_token": "synthetic-access", "refresh_token": refresh, "token_type": "Bearer", "expires_in": 3600, "username": "person@example.com", "scope": fastmailMailScope + " offline_access"}
}

func fastmailTestLogin(t *testing.T, token func(*http.Request) (*http.Response, error)) *FastmailLogin {
	t.Helper()
	login, err := beginFastmail(context.Background(), fastmailTestClient(t, token, nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(login.Close)
	return login
}

func fastmailCallbackRequest(login *FastmailLogin, query url.Values) *http.Request {
	r := httptest.NewRequest(http.MethodGet, login.config.RedirectURL+"?"+query.Encode(), nil)
	r.Host = login.listener.Addr().String()
	return r
}

func acceptFastmailCode(t *testing.T, login *FastmailLogin) {
	t.Helper()
	response := httptest.NewRecorder()
	login.callback(response, fastmailCallbackRequest(login, url.Values{"state": {login.state}, "iss": {fastmailIssuer}, "code": {"synthetic-code"}}))
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), "synthetic-code") {
		t.Fatal("callback rejected or exposed code", response.Code)
	}
}

func readyFastmailLogin(t *testing.T) *FastmailLogin {
	t.Helper()
	login := fastmailTestLogin(t, func(r *http.Request) (*http.Response, error) {
		return fastmailTestResponse(http.StatusOK, fastmailTestTokenResponse("synthetic-refresh")), nil
	})
	acceptFastmailCode(t, login)
	return login
}

func TestFastmailDiscoveryPinsSecurityAndEndpoints(t *testing.T) {
	for name, change := range map[string]func(*fastmailMetadata){
		"issuer":                    func(m *fastmailMetadata) { m.Issuer += "/" },
		"registration":              func(m *fastmailMetadata) { m.Registration = "https://attacker.invalid/register" },
		"authorization":             func(m *fastmailMetadata) { m.Authorization = "http://api.fastmail.com/oauth/authorize" },
		"token":                     func(m *fastmailMetadata) { m.Token = "https://api.fastmail.com.attacker.invalid/token" },
		"revocation":                func(m *fastmailMetadata) { m.Revocation += "?redirect=attacker" },
		"revocation authentication": func(m *fastmailMetadata) { m.RevocationAuth = nil },
		"issuer response":           func(m *fastmailMetadata) { m.IssuerResponse = false },
		"PKCE":                      func(m *fastmailMetadata) { m.ChallengeMethods = []string{"plain"} },
		"public":                    func(m *fastmailMetadata) { m.AuthMethods = []string{"client_secret_post"} },
		"offline":                   func(m *fastmailMetadata) { m.Scopes = []string{fastmailMailScope} },
		"mail":                      func(m *fastmailMetadata) { m.Scopes = []string{"offline_access"} },
		"response":                  func(m *fastmailMetadata) { m.ResponseTypes = []string{"token"} },
		"refresh":                   func(m *fastmailMetadata) { m.GrantTypes = []string{"authorization_code"} },
		"authorization grant":       func(m *fastmailMetadata) { m.GrantTypes = []string{"refresh_token"} },
		"resource":                  func(m *fastmailMetadata) { m.Resources = []string{"imap.fastmail.com"} },
	} {
		t.Run(name, func(t *testing.T) {
			metadata := fastmailTestMetadata()
			change(&metadata)
			client := &http.Client{Transport: fastmailRoundTripper(func(r *http.Request) (*http.Response, error) {
				return fastmailTestResponse(http.StatusOK, metadata), nil
			})}
			if _, err := fastmailDiscover(context.Background(), client); !errors.Is(err, mailbox.ErrAuthentication) {
				t.Fatal("accepted insecure discovery", err)
			}
		})
	}
}

func TestFastmailDiscoveryFallbackAndNoRedirect(t *testing.T) {
	calls := 0
	base := fastmailTestClient(t, nil, nil)
	client := &http.Client{Transport: fastmailRoundTripper(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Path == "/.well-known/oauth-authorization-server" {
			response := fastmailTestResponse(http.StatusFound, nil)
			response.Header.Set("Location", "https://attacker.invalid/metadata")
			return response, nil
		}
		if r.URL.Path == "/oauth/register" {
			return base.Transport.RoundTrip(r)
		}
		if r.URL.Host != "api.fastmail.com" || r.URL.Path != "/.well-known/openid-configuration" {
			t.Error("followed untrusted redirect")
		}
		return fastmailTestResponse(http.StatusOK, fastmailTestMetadata()), nil
	})}
	login, err := beginFastmail(context.Background(), client)
	if err != nil || calls != 3 {
		t.Fatal("missing secure metadata fallback", err, calls)
	}
	defer login.Close()
}

func TestFastmailRegistrationHonorsReturnedConstraints(t *testing.T) {
	for name, change := range map[string]func(*fastmailRegistration){
		"redirect":              func(r *fastmailRegistration) { r.Redirects = []string{"http://127.0.0.1:1234/other"} },
		"mail":                  func(r *fastmailRegistration) { r.Scope = "offline_access" },
		"offline":               func(r *fastmailRegistration) { r.Scope = fastmailMailScope },
		"secret authentication": func(r *fastmailRegistration) { r.AuthMethod = "client_secret_post" },
		"DPoP":                  func(r *fastmailRegistration) { r.DPoP = true },
		"no ID":                 func(r *fastmailRegistration) { r.ClientID = "" },
		"no refresh":            func(r *fastmailRegistration) { r.Grants = []string{"authorization_code"} },
		"no code":               func(r *fastmailRegistration) { r.Responses = []string{"token"} },
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := beginFastmail(context.Background(), fastmailTestClient(t, nil, change)); !errors.Is(err, mailbox.ErrAuthentication) {
				t.Fatal("accepted incompatible registration", err)
			}
		})
	}
	client := fastmailTestClient(t, nil, func(r *fastmailRegistration) { r.Scope += " urn:ietf:params:oauth:scope:contacts" })
	login, err := beginFastmail(context.Background(), client)
	if err != nil {
		t.Fatal(err)
	}
	defer login.Close()
	authorize, _ := url.Parse(login.URL)
	if strings.Contains(authorize.Query().Get("scope"), "contacts") {
		t.Fatal("requested unneeded permission returned by registration")
	}
}

func TestFastmailPKCEIssuerCallbackAndSingleUse(t *testing.T) {
	login := fastmailTestLogin(t, nil)
	authorize, _ := url.Parse(login.URL)
	q := authorize.Query()
	challenge := sha256.Sum256([]byte(login.verifier))
	if q.Get("code_challenge") != base64.RawURLEncoding.EncodeToString(challenge[:]) || q.Get("code_challenge_method") != "S256" || q.Get("state") == "" || q.Get("state") == login.verifier || q.Get("prompt") != "consent" || q.Get("client_secret") != "" {
		t.Fatal("missing state, exact PKCE or consent")
	}
	if len(q["resource"]) != 2 || !fastmailContains(q["resource"], "imap.fastmail.com") || !fastmailContains(q["resource"], "smtp.fastmail.com") {
		t.Fatal("missing mail resource indicators")
	}
	redirect, _ := url.Parse(q.Get("redirect_uri"))
	if redirect.Hostname() != "127.0.0.1" || redirect.Port() == "" || redirect.Path != fastmailCallbackPath {
		t.Fatal("not a random-port loopback callback")
	}
	for _, change := range []func(*http.Request){
		func(r *http.Request) { r.Host = "attacker.invalid" }, func(r *http.Request) { r.Method = http.MethodPost },
		func(r *http.Request) { r.URL.Path = "/oauth2/callback" }, func(r *http.Request) { r.URL.RawPath = "/oauth2/fastmail%2fcallback" },
		func(r *http.Request) { r.URL.RawQuery += "&state=duplicate" }, func(r *http.Request) { r.URL.RawQuery += "&iss=duplicate" },
		func(r *http.Request) {
			r.URL.RawQuery = "state=wrong&iss=" + url.QueryEscape(fastmailIssuer) + "&code=synthetic-code"
		},
		func(r *http.Request) {
			r.URL.RawQuery = "state=" + login.state + "&iss=https%3A%2F%2Fattacker.invalid&code=synthetic-code"
		},
		func(r *http.Request) { r.URL.RawQuery = "state=" + login.state + "&code=synthetic-code" },
		func(r *http.Request) { r.URL.RawQuery += "&ignored=" + strings.Repeat("a", 8192) },
		func(r *http.Request) { r.URL.RawQuery += "&bad=%" },
	} {
		r := fastmailCallbackRequest(login, url.Values{"state": {login.state}, "iss": {fastmailIssuer}, "code": {"synthetic-code"}})
		change(r)
		response := httptest.NewRecorder()
		login.callback(response, r)
		if response.Code != http.StatusBadRequest || login.accepted {
			t.Fatal("invalid callback accepted or consumed valid state")
		}
	}
	acceptFastmailCode(t, login)
	duplicate := httptest.NewRecorder()
	login.callback(duplicate, fastmailCallbackRequest(login, url.Values{"state": {login.state}, "iss": {fastmailIssuer}, "code": {"synthetic-code"}}))
	if duplicate.Code != http.StatusConflict {
		t.Fatal("duplicate callback accepted")
	}
	if _, err := http.Get(login.config.RedirectURL); err == nil {
		t.Fatal("listener remained open")
	}
}

func TestFastmailCallbackDenialAndCancellation(t *testing.T) {
	for _, query := range []url.Values{{"error": {"access_denied"}}, {"code": {"a", "b"}}, {"code": {"a"}, "error": {"access_denied"}}, {"error": {"synthetic-private-provider-error"}}} {
		login := fastmailTestLogin(t, nil)
		query.Set("state", login.state)
		query.Set("iss", fastmailIssuer)
		login.callback(httptest.NewRecorder(), fastmailCallbackRequest(login, query))
		if _, _, err := login.Complete(context.Background()); !errors.Is(err, mailbox.ErrAuthentication) || strings.Contains(err.Error(), "synthetic-private") {
			t.Fatal("unsafe callback error", err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	login, err := beginFastmail(ctx, fastmailTestClient(t, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if _, _, err := login.Complete(context.Background()); !errors.Is(err, context.Canceled) {
		t.Fatal("ignored cancellation", err)
	}
	login.Close()
	login.Close()
	var empty FastmailLogin
	empty.Close()
	empty.Close()
	if _, err := http.Get(login.config.RedirectURL); err == nil {
		t.Fatal("cancelled listener remained open")
	}
	if _, err := BeginFastmail(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled begin performed network access", err)
	}
}

func TestFastmailExchangePublicPKCEAndAuthoritativeUsername(t *testing.T) {
	var login *FastmailLogin
	login = fastmailTestLogin(t, func(r *http.Request) (*http.Response, error) {
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		if r.Method != http.MethodPost || len(r.PostForm) != 5 || r.Form.Get("client_id") != login.config.ClientID || r.Form.Get("code") != "synthetic-code" || r.Form.Get("code_verifier") != login.verifier || r.Form.Get("redirect_uri") != login.config.RedirectURL || r.Form.Get("grant_type") != "authorization_code" || r.Form.Get("client_secret") != "" || r.Header.Get("Authorization") != "" {
			t.Error("incorrect public PKCE exchange")
		}
		return fastmailTestResponse(http.StatusOK, fastmailTestTokenResponse("synthetic-refresh")), nil
	})
	acceptFastmailCode(t, login)
	identity, token, err := login.Complete(context.Background())
	if err != nil || identity.Provider != FastmailProvider || identity.Auth != FastmailAuth || identity.Email != "person@example.com" || identity.RemoteID != identity.Email || identity.ClientID != "synthetic-fastmail-client" || token.RefreshToken != "synthetic-refresh" {
		t.Fatal("identity did not come from token username", err)
	}
	if _, _, err := login.Complete(context.Background()); err == nil {
		t.Fatal("exchanged the code twice")
	}
}

func TestFastmailTokenResponseValidation(t *testing.T) {
	for name, change := range map[string]func(map[string]any){
		"no user":         func(m map[string]any) { delete(m, "username"); m["id_token"] = "unverified.jwt" },
		"display name":    func(m map[string]any) { m["username"] = "Person <person@example.com>" },
		"no mail":         func(m map[string]any) { m["scope"] = "offline_access" },
		"no refresh":      func(m map[string]any) { delete(m, "refresh_token") },
		"no access":       func(m map[string]any) { delete(m, "access_token") },
		"non Bearer":      func(m map[string]any) { m["token_type"] = "DPoP" },
		"no type":         func(m map[string]any) { delete(m, "token_type") },
		"no expiry":       func(m map[string]any) { delete(m, "expires_in") },
		"negative expiry": func(m map[string]any) { m["expires_in"] = -1 },
		"overflow expiry": func(m map[string]any) { m["expires_in"] = int64(1<<63 - 1) },
	} {
		t.Run(name, func(t *testing.T) {
			login := fastmailTestLogin(t, func(r *http.Request) (*http.Response, error) {
				response := fastmailTestTokenResponse("synthetic-refresh")
				change(response)
				return fastmailTestResponse(http.StatusOK, response), nil
			})
			acceptFastmailCode(t, login)
			if _, _, err := login.Complete(context.Background()); !errors.Is(err, mailbox.ErrAuthentication) {
				t.Fatal("accepted unsafe token response", err)
			}
		})
	}
	response := fastmailTestTokenResponse("synthetic-refresh")
	response["token_type"] = "bearer"
	data, _ := json.Marshal(response)
	var raw map[string]json.RawMessage
	_ = json.Unmarshal(data, &raw)
	if _, err := fastmailParseToken(raw, "", true); err != nil {
		t.Fatal("Bearer type must be case insensitive", err)
	}
	if _, err := fastmailParseToken(raw, "different@example.com", false); !errors.Is(err, mailbox.ErrAuthentication) {
		t.Fatal("changed refresh username accepted", err)
	}
}

func TestFastmailExchangeCancellation(t *testing.T) {
	started := make(chan struct{})
	login := fastmailTestLogin(t, func(r *http.Request) (*http.Response, error) {
		close(started)
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	acceptFastmailCode(t, login)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, _, err := login.Complete(ctx); done <- err }()
	<-started
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("exchange ignored cancellation")
	}
}

func TestFastmailServerSecretIgnoredAndRedirectsRefused(t *testing.T) {
	base := fastmailTestClient(t, func(r *http.Request) (*http.Response, error) {
		if err := r.ParseForm(); err != nil {
			return nil, err
		}
		if r.Form.Get("client_secret") != "" || r.Header.Get("Authorization") != "" {
			t.Error("used a secret issued to a public client")
		}
		return fastmailTestResponse(http.StatusOK, fastmailTestTokenResponse("synthetic-refresh")), nil
	}, nil)
	client := &http.Client{Transport: fastmailRoundTripper(func(r *http.Request) (*http.Response, error) {
		response, err := base.Transport.RoundTrip(r)
		if err != nil || r.URL.Path != "/oauth/register" {
			return response, err
		}
		var registration map[string]any
		err = json.NewDecoder(response.Body).Decode(&registration)
		response.Body.Close()
		if err != nil {
			return nil, err
		}
		registration["client_secret"] = "synthetic-ignored-secret"
		registration["client_secret_expires_at"] = 0
		return fastmailTestResponse(http.StatusCreated, registration), nil
	})}
	login, err := beginFastmail(context.Background(), client)
	if err != nil {
		t.Fatal(err)
	}
	defer login.Close()
	if login.config.ClientSecret != "" {
		t.Fatal("retained a secret returned for a public registration")
	}
	deadline, ok := login.ctx.Deadline()
	if !ok || time.Until(deadline) > 15*time.Minute || time.Until(deadline) < 14*time.Minute {
		t.Fatal("human sign-in is not bounded to fifteen minutes")
	}
	acceptFastmailCode(t, login)
	if _, _, err := login.Complete(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, endpoint := range []string{"/oauth/register", "/oauth/refresh"} {
		t.Run(endpoint, func(t *testing.T) {
			redirects := 0
			base := fastmailTestClient(t, nil, nil)
			client := &http.Client{Transport: fastmailRoundTripper(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host != "api.fastmail.com" {
					t.Fatal("followed redirect carrying a code or registration")
				}
				if r.URL.Path == endpoint {
					redirects++
					response := fastmailTestResponse(http.StatusTemporaryRedirect, nil)
					response.Header.Set("Location", "https://attacker.invalid/steal")
					return response, nil
				}
				return base.Transport.RoundTrip(r)
			})}
			login, err := beginFastmail(context.Background(), client)
			if endpoint == "/oauth/register" {
				if err == nil || redirects != 1 {
					t.Fatal("followed registration redirect", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer login.Close()
			acceptFastmailCode(t, login)
			if _, _, err := login.Complete(context.Background()); !errors.Is(err, mailbox.ErrAuthentication) || redirects != 1 {
				t.Fatal("followed token redirect", err)
			}
		})
	}
}

func TestFastmailRegistrationErrorsAreSafeAndActionable(t *testing.T) {
	for _, code := range []string{"invalid_client_metadata", "synthetic-private-server-error"} {
		base := fastmailTestClient(t, nil, nil)
		client := &http.Client{Transport: fastmailRoundTripper(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/oauth/register" {
				return fastmailTestResponse(http.StatusBadRequest, map[string]string{"error": code, "error_description": "synthetic-private-diagnostics"}), nil
			}
			return base.Transport.RoundTrip(r)
		})}
		_, err := beginFastmail(context.Background(), client)
		if !errors.Is(err, mailbox.ErrAuthentication) || !strings.Contains(err.Error(), "HTTP 400") || strings.Contains(err.Error(), "synthetic-private") {
			t.Fatal("registration error leaked diagnostics or lost status", err)
		}
		if code == "invalid_client_metadata" && !strings.Contains(err.Error(), code) {
			t.Fatal("lost useful standard registration error code", err)
		}
	}
}
