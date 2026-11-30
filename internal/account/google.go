package account

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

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

type googleCallback struct {
	code string
	err  error
}

type GoogleLogin struct {
	URL             string
	config          *oauth2.Config
	userinfo        string
	client          *http.Client
	state, verifier string
	ctx             context.Context
	cancel          context.CancelFunc
	server          *http.Server
	listener        net.Listener
	result          chan googleCallback
	mu              sync.Mutex
	accepted        bool
	completed       atomic.Bool
	closeOnce       sync.Once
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
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, errors.New("could not open the local Google sign-in callback")
	}
	loginCtx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	copyConfig := *config
	copyConfig.RedirectURL = "http://" + listener.Addr().String() + "/oauth2/callback"
	l := &GoogleLogin{config: &copyConfig, userinfo: userinfo, client: client, state: oauth2.GenerateVerifier(), verifier: oauth2.GenerateVerifier(), ctx: loginCtx, cancel: cancel, listener: listener, result: make(chan googleCallback, 1)}
	l.URL = l.config.AuthCodeURL(l.state, oauth2.AccessTypeOffline, oauth2.SetAuthURLParam("prompt", "consent select_account"), oauth2.S256ChallengeOption(l.verifier))
	l.server = &http.Server{Handler: http.HandlerFunc(l.callback), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 10 * time.Second, MaxHeaderBytes: 8192}
	go func() { _ = l.server.Serve(listener) }()
	go func() { <-loginCtx.Done(); l.Close() }()
	return l, nil
}

func (l *GoogleLogin) callback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Connection", "close")
	if r.Method != http.MethodGet || r.URL.Path != "/oauth2/callback" || r.URL.RawPath != "" || r.Host != l.listener.Addr().String() || len(r.URL.RawQuery) > 8192 {
		http.Error(w, "Invalid sign-in callback.", http.StatusBadRequest)
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q["state"]) != 1 || subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(l.state)) != 1 {
		http.Error(w, "Invalid sign-in state. Return to Poste to try again.", http.StatusBadRequest)
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.accepted {
		http.Error(w, "This sign-in callback was already received.", http.StatusConflict)
		return
	}
	l.accepted = true
	result := googleCallback{}
	switch {
	case len(q["error"]) == 1 && q.Get("error") == "access_denied" && len(q["code"]) == 0:
		result.err = fmt.Errorf("%w: Google sign-in was cancelled or permission was declined", mailbox.ErrAuthentication)
	case len(q["error"]) != 0 || len(q["code"]) != 1 || q.Get("code") == "":
		result.err = fmt.Errorf("%w: Google returned an invalid sign-in callback; try again", mailbox.ErrAuthentication)
	default:
		result.code = q.Get("code")
	}
	const message = "Google sign-in received. You can close this tab and return to Poste.\n"
	w.Header().Set("Content-Length", fmt.Sprint(len(message)))
	_, _ = io.WriteString(w, message)
	if flush, ok := w.(http.Flusher); ok {
		flush.Flush()
	}
	l.result <- result
	_ = l.listener.Close()
}

func (l *GoogleLogin) Close() {
	if l == nil {
		return
	}
	l.closeOnce.Do(func() {
		if l.cancel != nil {
			l.cancel()
		}
		if l.server != nil {
			_ = l.server.Close()
		}
		if l.listener != nil {
			_ = l.listener.Close()
		}
	})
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
	if l == nil || !l.completed.CompareAndSwap(false, true) {
		return Identity{}, nil, errors.New("Google sign-in is already complete; start a new sign-in")
	}
	defer l.Close()
	var result googleCallback
	select {
	case <-ctx.Done():
		return Identity{}, nil, ctx.Err()
	case <-l.ctx.Done():
		return Identity{}, nil, l.ctx.Err()
	case result = <-l.result:
	}
	if result.err != nil {
		return Identity{}, nil, result.err
	}
	exchangeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	stop := context.AfterFunc(l.ctx, cancel)
	defer stop()
	defer cancel()
	exchangeCtx = context.WithValue(exchangeCtx, oauth2.HTTPClient, l.client)
	token, err := l.config.Exchange(exchangeCtx, result.code, oauth2.VerifierOption(l.verifier))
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
