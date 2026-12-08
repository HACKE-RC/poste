package account

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"strings"

	"github.com/hacke-rc/poste/internal/mailbox"
	"golang.org/x/oauth2"
)

const GoogleAuth = "google"
const googleMailScope = "https://mail.google.com/"
const googleUserinfoURL = "https://openidconnect.googleapis.com/v1/userinfo"
const googleClientFile = "google.json"

// Only installed-client credentials are retained; downloaded endpoints never
// control where Poste sends authorization codes or client credentials.
type googleClient struct {
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
}

func parseGoogleClient(data []byte) (googleClient, error) {
	var document struct {
		Installed *googleClient   `json:"installed"`
		Web       json.RawMessage `json:"web"`
	}
	if len(data) > 1<<20 || json.Unmarshal(data, &document) != nil || document.Installed == nil || len(document.Web) != 0 {
		return googleClient{}, errors.New("choose the downloaded Google Desktop app client JSON, not a Web application client")
	}
	c := *document.Installed
	prefix := strings.TrimSuffix(c.ClientID, ".apps.googleusercontent.com")
	for _, ch := range prefix {
		if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '_' || ch == '.') {
			return googleClient{}, errors.New("Google Desktop app client ID is invalid")
		}
	}
	if prefix == c.ClientID || prefix == "" || len(c.ClientID) > 512 || len(c.ClientSecret) == 0 || len(c.ClientSecret) > 8192 {
		return googleClient{}, errors.New("Google Desktop app client credentials are missing or invalid")
	}
	for _, field := range []string{prefix, c.ClientSecret} {
		for _, ch := range field {
			if ch > 126 || ch < 33 || strings.ContainsRune("\"'<>\\", ch) {
				return googleClient{}, errors.New("Google Desktop app client credentials are invalid")
			}
		}
	}
	return c, nil
}

func ConfigureGoogle(data []byte) error {
	c, err := parseGoogleClient(data)
	if err != nil {
		return err
	}
	return writeJSON(googleClientFile, struct {
		Installed googleClient `json:"installed"`
	}{c})
}

func googleConfig() (*oauth2.Config, error) {
	data, err := readFile(googleClientFile)
	if err != nil {
		return nil, errors.New("configure Google once with poste --google-client /path/to/client.json (Google Desktop app client)")
	}
	c, err := parseGoogleClient(data)
	if err != nil {
		return nil, err
	}
	return &oauth2.Config{
		ClientID: c.ClientID, ClientSecret: c.ClientSecret,
		Scopes:   []string{"openid", "email", googleMailScope},
		Endpoint: oauth2.Endpoint{AuthURL: "https://accounts.google.com/o/oauth2/v2/auth", TokenURL: "https://oauth2.googleapis.com/token", AuthStyle: oauth2.AuthStyleInParams},
	}, nil
}

type GoogleLogin struct {
	URL      string
	config   *oauth2.Config
	userinfo string
	client   *http.Client
	*oauthLoopback
}

func BeginGoogle(ctx context.Context) (*GoogleLogin, error) {
	config, err := googleConfig()
	if err != nil {
		return nil, err
	}
	return beginGoogle(ctx, config, googleUserinfoURL, authContext(ctx).Value(oauth2.HTTPClient).(*http.Client))
}

// beginGoogle is the test seam; production always supplies the fixed endpoints.
func beginGoogle(ctx context.Context, config *oauth2.Config, userinfo string, client *http.Client) (*GoogleLogin, error) {
	loopback, redirectURL, err := newOAuthLoopback(ctx, oauthLoopbackConfig{provider: "Google", path: "/oauth2/callback"})
	if err != nil {
		return nil, err
	}
	copyConfig := *config
	copyConfig.RedirectURL = redirectURL
	l := &GoogleLogin{config: &copyConfig, userinfo: userinfo, client: client, oauthLoopback: loopback}
	l.URL = l.config.AuthCodeURL(l.state, oauth2.AccessTypeOffline, oauth2.SetAuthURLParam("prompt", "consent select_account"), oauth2.S256ChallengeOption(l.verifier))
	return l, nil
}

func (l *GoogleLogin) Close() {
	if l != nil {
		l.oauthLoopback.Close()
	}
}

func googleAuthError(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var response *oauth2.RetrieveError
	if errors.As(err, &response) && response.ErrorCode == "invalid_grant" {
		return fmt.Errorf("%w: Google sign-in expired or was revoked; sign in again (Testing apps may expire after seven days)", mailbox.ErrAuthentication)
	}
	return fmt.Errorf("%w: Google sign-in failed; check your connection and Desktop app configuration, then sign in again", mailbox.ErrAuthentication)
}
func hasGoogleMailScope(token *oauth2.Token) bool {
	scope, _ := token.Extra("scope").(string)
	for _, value := range strings.Fields(scope) {
		if value == googleMailScope {
			return true
		}
	}
	return false
}

func (l *GoogleLogin) Complete(ctx context.Context) (Identity, *oauth2.Token, error) {
	if l == nil {
		return Identity{}, nil, errors.New("Google sign-in is already complete; start a new sign-in")
	}
	code, closeLogin, err := l.wait(ctx)
	if err != nil {
		return Identity{}, nil, err
	}
	defer closeLogin()
	exchangeCtx, cancel := l.exchangeContext(ctx)
	defer cancel()
	exchangeCtx = context.WithValue(exchangeCtx, oauth2.HTTPClient, l.client)
	token, err := l.config.Exchange(exchangeCtx, code, oauth2.VerifierOption(l.verifier))
	if err != nil {
		return Identity{}, nil, googleAuthError(err)
	}
	if token.AccessToken == "" || !hasGoogleMailScope(token) {
		return Identity{}, nil, fmt.Errorf("%w: allow full Gmail access when signing in with Google", mailbox.ErrAuthentication)
	}
	req, err := http.NewRequestWithContext(exchangeCtx, http.MethodGet, l.userinfo, nil)
	if err != nil {
		return Identity{}, nil, googleAuthError(err)
	}
	token.SetAuthHeader(req)
	response, err := l.client.Do(req)
	if err != nil {
		return Identity{}, nil, googleAuthError(err)
	}
	defer response.Body.Close()
	var profile struct {
		Subject  string `json:"sub"`
		Email    string `json:"email"`
		Verified bool   `json:"email_verified"`
	}
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&profile) != nil {
		return Identity{}, nil, fmt.Errorf("%w: could not verify your Google mailbox identity", mailbox.ErrAuthentication)
	}
	parsed, parseErr := mail.ParseAddress(profile.Email)
	if !profile.Verified || profile.Subject == "" || parseErr != nil || parsed.Address != profile.Email || !strings.Contains(profile.Email, "@") {
		return Identity{}, nil, fmt.Errorf("%w: Google did not return a verified usable mailbox address", mailbox.ErrAuthentication)
	}
	return Identity{Email: profile.Email, Auth: GoogleAuth, ClientID: l.config.ClientID, RemoteID: profile.Subject}, token, nil
}
