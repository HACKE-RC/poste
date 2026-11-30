package account

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hacke-rc/poste/internal/buildinfo"
	"github.com/hacke-rc/poste/internal/mailbox"
	"golang.org/x/oauth2"
)

const FastmailAuth = "fastmail"
const fastmailIssuer = "https://api.fastmail.com"
const fastmailMailScope = "urn:ietf:params:oauth:scope:mail"
const fastmailCallbackPath = "/oauth2/fastmail/callback"
const fastmailRedirect = "http://127.0.0.1" + fastmailCallbackPath
const fastmailTokenURL = fastmailIssuer + "/oauth/refresh"

// Endpoints are pinned, even after discovery: downloaded metadata cannot send
// a code or refresh token to a different service.
type fastmailMetadata struct {
	Issuer           string   `json:"issuer"`
	Registration     string   `json:"registration_endpoint"`
	Authorization    string   `json:"authorization_endpoint"`
	Token            string   `json:"token_endpoint"`
	Revocation       string   `json:"revocation_endpoint"`
	Scopes           []string `json:"scopes_supported"`
	ResponseTypes    []string `json:"response_types_supported"`
	GrantTypes       []string `json:"grant_types_supported"`
	AuthMethods      []string `json:"token_endpoint_auth_methods_supported"`
	ChallengeMethods []string `json:"code_challenge_methods_supported"`
	IssuerResponse   bool     `json:"authorization_response_iss_parameter_supported"`
	RevocationAuth   []string `json:"revocation_endpoint_auth_methods_supported"`
	Resources        []string `json:"protected_resources"`
}

func fastmailContains(values []string, required string) bool {
	for _, value := range values {
		if value == required {
			return true
		}
	}
	return false
}

func (m fastmailMetadata) valid() bool {
	return m.Issuer == fastmailIssuer && m.Registration == fastmailIssuer+"/oauth/register" &&
		m.Authorization == fastmailIssuer+"/oauth/authorize" && m.Token == fastmailTokenURL &&
		(m.Revocation == "" || (m.Revocation == fastmailIssuer+"/oauth/revoke" && fastmailContains(m.RevocationAuth, "none"))) &&
		m.IssuerResponse && fastmailContains(m.Scopes, fastmailMailScope) && fastmailContains(m.Scopes, "offline_access") &&
		fastmailContains(m.ResponseTypes, "code") && fastmailContains(m.GrantTypes, "authorization_code") &&
		fastmailContains(m.GrantTypes, "refresh_token") && fastmailContains(m.AuthMethods, "none") &&
		fastmailContains(m.ChallengeMethods, "S256") &&
		(m.Resources == nil || (fastmailContains(m.Resources, "imap.fastmail.com") && fastmailContains(m.Resources, "smtp.fastmail.com")))
}

func fastmailJSON(response *http.Response, status int, out any) error {
	defer response.Body.Close()
	media, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if response.StatusCode != status || err != nil || media != "application/json" {
		return errors.New("invalid Fastmail response")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, (1<<20)+1))
	if err != nil || len(data) > 1<<20 || json.Unmarshal(data, out) != nil {
		return errors.New("invalid Fastmail response")
	}
	return nil
}

func fastmailDiscover(ctx context.Context, client *http.Client) (fastmailMetadata, error) {
	for _, path := range []string{"/.well-known/oauth-authorization-server", "/.well-known/openid-configuration"} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, fastmailIssuer+path, nil)
		if err != nil {
			return fastmailMetadata{}, err
		}
		req.Header.Set("Accept", "application/json")
		response, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return fastmailMetadata{}, ctx.Err()
			}
			continue
		}
		media, _, mediaErr := mime.ParseMediaType(response.Header.Get("Content-Type"))
		if response.StatusCode != http.StatusOK || mediaErr != nil || media != "application/json" {
			response.Body.Close()
			continue
		}
		var metadata fastmailMetadata
		if fastmailJSON(response, http.StatusOK, &metadata) != nil || !metadata.valid() {
			break
		}
		return metadata, nil
	}
	return fastmailMetadata{}, fastmailFailure("could not verify Fastmail's secure sign-in configuration; try again later")
}

type fastmailRegistration struct {
	ClientID   string   `json:"client_id,omitempty"`
	Redirects  []string `json:"redirect_uris"`
	AuthMethod string   `json:"token_endpoint_auth_method"`
	Grants     []string `json:"grant_types"`
	Responses  []string `json:"response_types"`
	Scope      string   `json:"scope"`
	Name       string   `json:"client_name"`
	SoftwareID string   `json:"software_id"`
	Version    string   `json:"software_version"`
	DPoP       bool     `json:"dpop_bound_access_tokens,omitempty"`
}

func fastmailRegister(ctx context.Context, client *http.Client) (fastmailRegistration, error) {
	registration := fastmailRegistration{
		Redirects: []string{fastmailRedirect}, AuthMethod: "none", Grants: []string{"authorization_code", "refresh_token"}, Responses: []string{"code"},
		Scope: fastmailMailScope + " offline_access", Name: "Poste",
		SoftwareID: "com.github.hacke-rc.poste", Version: buildinfo.Current().String(),
	}
	data, err := json.Marshal(registration)
	if err != nil {
		return fastmailRegistration{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fastmailIssuer+"/oauth/register", bytes.NewReader(data))
	if err != nil {
		return fastmailRegistration{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	response, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return fastmailRegistration{}, ctx.Err()
		}
		return fastmailRegistration{}, fastmailFailure("could not register Poste with Fastmail; check your connection and try again")
	}
	if response.StatusCode != http.StatusCreated {
		status := response.StatusCode
		var rejection struct {
			Code string `json:"error"`
		}
		_ = fastmailJSON(response, status, &rejection)
		code := ""
		switch rejection.Code {
		case "invalid_redirect_uri", "invalid_client_metadata", "invalid_software_statement", "unapproved_software_statement", "invalid_scope", "invalid_request", "unauthorized_client", "access_denied", "server_error":
			code = ", " + rejection.Code
		}
		return fastmailRegistration{}, fastmailFailure(fmt.Sprintf("could not register Poste with Fastmail (HTTP %d%s); try again or check the client registration requirements", status, code))
	}
	var returned fastmailRegistration
	if fastmailJSON(response, http.StatusCreated, &returned) != nil || !validFastmailValue(returned.ClientID, 4096) || returned.AuthMethod != "none" ||
		!fastmailContains(returned.Redirects, fastmailRedirect) || !fastmailContains(returned.Grants, "authorization_code") || !fastmailContains(returned.Grants, "refresh_token") ||
		!fastmailContains(returned.Responses, "code") || !fastmailContains(strings.Fields(returned.Scope), fastmailMailScope) || !fastmailContains(strings.Fields(returned.Scope), "offline_access") || returned.DPoP {
		return fastmailRegistration{}, fastmailFailure("Fastmail did not register the required native mail and offline permissions")
	}
	// Only this flow keeps its public client ID. Saved identities retain their
	// own ID; registering another account never invalidates an earlier grant.
	return returned, nil
}

func validFastmailValue(value string, max int) bool {
	if value == "" || len(value) > max {
		return false
	}
	for _, ch := range value {
		if ch <= 32 || ch >= 127 {
			return false
		}
	}
	return true
}

func fastmailFailure(message string) error {
	return fmt.Errorf("%w: %s", mailbox.ErrAuthentication, message)
}

type FastmailLogin struct {
	URL             string
	config          *oauth2.Config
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

func BeginFastmail(ctx context.Context) (*FastmailLogin, error) {
	return beginFastmail(ctx, authContext(ctx).Value(oauth2.HTTPClient).(*http.Client))
}

func beginFastmail(ctx context.Context, client *http.Client) (*FastmailLogin, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Never inherit a redirect policy that could forward a code or grant.
	copyClient := *client
	copyClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client = &copyClient
	if _, err := fastmailDiscover(ctx, client); err != nil {
		return nil, err
	}
	registered, err := fastmailRegister(ctx, client)
	if err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, errors.New("could not open the local Fastmail sign-in callback")
	}
	loginCtx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	config := &oauth2.Config{ClientID: registered.ClientID, RedirectURL: "http://" + listener.Addr().String() + fastmailCallbackPath,
		Scopes: []string{fastmailMailScope, "offline_access"}, Endpoint: oauth2.Endpoint{AuthURL: fastmailIssuer + "/oauth/authorize", TokenURL: fastmailTokenURL, AuthStyle: oauth2.AuthStyleInParams}}
	l := &FastmailLogin{config: config, client: client, state: oauth2.GenerateVerifier(), verifier: oauth2.GenerateVerifier(), ctx: loginCtx, cancel: cancel, listener: listener, result: make(chan googleCallback, 1)}
	l.URL = config.AuthCodeURL(l.state, oauth2.SetAuthURLParam("prompt", "consent"), oauth2.S256ChallengeOption(l.verifier))
	authorize, _ := url.Parse(l.URL)
	query := authorize.Query()
	query.Add("resource", "imap.fastmail.com")
	query.Add("resource", "smtp.fastmail.com")
	authorize.RawQuery = query.Encode()
	l.URL = authorize.String()
	l.server = &http.Server{Handler: http.HandlerFunc(l.callback), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 10 * time.Second, MaxHeaderBytes: 8192}
	go func() { _ = l.server.Serve(listener) }()
	go func() { <-loginCtx.Done(); l.Close() }()
	return l, nil
}

func (l *FastmailLogin) callback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Connection", "close")
	if r.Method != http.MethodGet || r.URL.Path != fastmailCallbackPath || r.URL.RawPath != "" || r.Host != l.listener.Addr().String() || len(r.URL.RawQuery) > 8192 {
		http.Error(w, "Invalid sign-in callback.", http.StatusBadRequest)
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q["state"]) != 1 || subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(l.state)) != 1 || len(q["iss"]) != 1 || q.Get("iss") != fastmailIssuer {
		http.Error(w, "Invalid sign-in state or issuer. Return to Poste to try again.", http.StatusBadRequest)
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.accepted || l.ctx.Err() != nil {
		http.Error(w, "This sign-in callback is no longer available.", http.StatusConflict)
		return
	}
	l.accepted = true
	result := googleCallback{}
	switch {
	case len(q["error"]) == 1 && q.Get("error") == "access_denied" && len(q["code"]) == 0:
		result.err = fastmailFailure("Fastmail sign-in was cancelled or permission was declined")
	case len(q["error"]) != 0 || len(q["code"]) != 1 || !validFastmailValue(q.Get("code"), 4096):
		result.err = fastmailFailure("Fastmail returned an invalid sign-in callback; try again")
	default:
		result.code = q.Get("code")
	}
	const message = "Fastmail sign-in received. You can close this tab and return to Poste.\n"
	w.Header().Set("Content-Length", fmt.Sprint(len(message)))
	_, _ = io.WriteString(w, message)
	if flush, ok := w.(http.Flusher); ok {
		flush.Flush()
	}
	l.result <- result
	_ = l.listener.Close()
}

func (l *FastmailLogin) Close() {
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

func validFastmailUsername(value string) bool {
	parsed, err := mail.ParseAddress(value)
	return len(value) <= 320 && err == nil && parsed.Address == value && strings.Contains(value, "@") && validFastmailValue(value, 320)
}

func (l *FastmailLogin) Complete(ctx context.Context) (Identity, *oauth2.Token, error) {
	if l == nil || !l.completed.CompareAndSwap(false, true) {
		return Identity{}, nil, errors.New("Fastmail sign-in is already complete; start a new sign-in")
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
	if err := ctx.Err(); err != nil {
		return Identity{}, nil, err
	}
	if err := l.ctx.Err(); err != nil {
		return Identity{}, nil, err
	}
	raw, err := fastmailRequestToken(exchangeCtx, l.client, url.Values{"client_id": {l.config.ClientID}, "grant_type": {"authorization_code"}, "redirect_uri": {l.config.RedirectURL}, "code": {result.code}, "code_verifier": {l.verifier}})
	if err != nil {
		return Identity{}, nil, err
	}
	if err := exchangeCtx.Err(); err != nil {
		return Identity{}, nil, err
	}
	token, err := fastmailParseToken(raw, "", true)
	if err != nil {
		return Identity{}, nil, err
	}
	username, _ := token.Extra("username").(string)
	return Identity{Provider: FastmailProvider, Auth: FastmailAuth, ClientID: l.config.ClientID, RemoteID: username, Email: username}, token, nil
}
