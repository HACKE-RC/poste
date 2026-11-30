package account

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/hacke-rc/poste/internal/mailbox"
	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"
)

const fastmailKeyring = "poste-fastmail"

var fastmailLocks sync.Map
var errFastmailBusy = errors.New("Fastmail credentials are busy; retry shortly")
var errFastmailSessionOnly = errors.New("system keyring unavailable; connected for this session only")

func withFastmailLock(email string, fn func() error) error {
	sum := sha256.Sum256([]byte(strings.ToLower(email)))
	name := fmt.Sprintf("fastmail-%x.lock", sum[:16])
	local, _ := fastmailLocks.LoadOrStore(name, &sync.Mutex{})
	mu := local.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	return withFileLock(name, lockTimeout(40*time.Second, 50*time.Millisecond), errFastmailBusy, fn)
}

// Authentication, identity metadata, and the grant generation live together in
// the keyring. No access or refresh token is ever written to the config files.
type fastmailCredential struct {
	Token      oauth2.Token `json:"token"`
	Username   string       `json:"username"`
	Scope      string       `json:"scope"`
	Generation string       `json:"generation"`
	Reconnect  bool         `json:"reconnect,omitempty"`
}

func fastmailCredentialFor(token *oauth2.Token) fastmailCredential {
	credential := fastmailCredential{}
	if token != nil {
		credential.Token = *token
		credential.Username, _ = token.Extra("username").(string)
		credential.Scope, _ = token.Extra("scope").(string)
		credential.Generation, _ = token.Extra("poste_generation").(string)
	}
	return credential
}

func (c fastmailCredential) token() *oauth2.Token {
	return c.Token.WithExtra(map[string]any{"username": c.Username, "scope": c.Scope, "poste_generation": c.Generation})
}

func saveFastmailCredential(email string, credential fastmailCredential) error {
	data, err := json.Marshal(credential)
	if err != nil {
		return err
	}
	return secrets.Set(fastmailKeyring, strings.ToLower(email), string(data))
}

func loadFastmailCredential(email string) (fastmailCredential, error) {
	data, err := secrets.Get(fastmailKeyring, strings.ToLower(email))
	if err != nil {
		return fastmailCredential{}, fastmailFailure("unlock your keyring or sign in with Fastmail again")
	}
	var credential fastmailCredential
	if json.Unmarshal([]byte(data), &credential) != nil || credential.Generation == "" {
		return fastmailCredential{}, fastmailFailure("sign in with Fastmail again")
	}
	return credential, nil
}

func loadFastmailToken(email string) (*oauth2.Token, error) {
	credential, err := loadFastmailCredential(email)
	if err != nil {
		return nil, err
	}
	if credential.Reconnect {
		return nil, fastmailFailure("the Fastmail grant needs to be reconnected; sign in again")
	}
	return credential.token(), nil
}

func fastmailRequestToken(ctx context.Context, client *http.Client, form url.Values) (map[string]json.RawMessage, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fastmailTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	response, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fastmailFailure("Fastmail sign-in could not be renewed; check your connection and sign in again")
	}
	var raw map[string]json.RawMessage
	if fastmailJSON(response, http.StatusOK, &raw) != nil || raw == nil {
		return nil, fastmailFailure("Fastmail sign-in expired, was revoked, or returned an invalid response; sign in again")
	}
	return raw, nil
}

func fastmailRawString(raw map[string]json.RawMessage, key string) string {
	var value string
	_ = json.Unmarshal(raw[key], &value)
	return value
}

func fastmailParseToken(raw map[string]json.RawMessage, username string, initial bool) (*oauth2.Token, error) {
	access := fastmailRawString(raw, "access_token")
	refresh := fastmailRawString(raw, "refresh_token")
	tokenType := fastmailRawString(raw, "token_type")
	returnedUser := fastmailRawString(raw, "username")
	scope := fastmailRawString(raw, "scope")
	var seconds int64
	expiresErr := json.Unmarshal(raw["expires_in"], &seconds)
	if !validFastmailValue(access, 32768) || !validFastmailValue(refresh, 32768) || !strings.EqualFold(tokenType, "Bearer") ||
		!validFastmailUsername(returnedUser) || (username != "" && returnedUser != username) ||
		!fastmailContains(strings.Fields(scope), fastmailMailScope) || expiresErr != nil || seconds <= 10 || seconds > int64(1<<63-1)/int64(time.Second) {
		return nil, fastmailFailure("Fastmail did not return a usable mailbox identity, mail permission, offline grant, and expiring Bearer token; sign in again")
	}
	generation := ""
	if initial {
		generation = oauth2.GenerateVerifier()
	}
	token := &oauth2.Token{AccessToken: access, RefreshToken: refresh, TokenType: "Bearer", Expiry: time.Now().Add(time.Duration(seconds) * time.Second)}
	return token.WithExtra(map[string]any{"username": returnedUser, "scope": scope, "poste_generation": generation}), nil
}

type fastmailTokens struct {
	mu         sync.Mutex
	identity   Identity
	token      *oauth2.Token
	persist    bool
	generation string
	failed     bool
	client     *http.Client // tests can intercept the pinned HTTPS endpoint
}

func (s *fastmailTokens) Token() (*oauth2.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failed {
		return nil, fastmailFailure("the Fastmail grant needs to be reconnected; sign in again")
	}
	var err error
	if s.persist {
		err = withFastmailLock(s.identity.Email, s.refresh)
	} else {
		err = s.refresh()
	}
	if err != nil {
		return nil, err
	}
	copyToken := *s.token
	return &copyToken, nil
}

func (s *fastmailTokens) refresh() error {
	current := fastmailCredentialFor(s.token)
	if s.persist {
		registry, err := Accounts()
		if err != nil {
			return fastmailFailure("could not read the saved Fastmail account")
		}
		i := registry.indexOf(s.identity.Key())
		if i < 0 || registry.Accounts[i].Provider != FastmailProvider || registry.Accounts[i].Auth != FastmailAuth || registry.Accounts[i].RemoteID != s.identity.RemoteID || registry.Accounts[i].ClientID != s.identity.ClientID {
			return fastmailFailure("this Fastmail sign-in was removed or replaced; reconnect the account")
		}
		current, err = loadFastmailCredential(s.identity.Email)
		if err != nil {
			return err
		}
		if current.Reconnect || current.Generation != s.generation {
			return fastmailFailure("this Fastmail grant was replaced or interrupted; reconnect the account")
		}
	}
	if current.Reconnect || current.Username != s.identity.RemoteID || !fastmailContains(strings.Fields(current.Scope), fastmailMailScope) || !strings.EqualFold(current.Token.TokenType, "Bearer") || current.Token.Expiry.IsZero() {
		return fastmailFailure("the Fastmail grant needs to be reconnected; sign in again")
	}
	if current.Token.Valid() {
		s.token = current.token()
		return nil
	}
	if !validFastmailValue(current.Token.RefreshToken, 32768) {
		return fastmailFailure("sign in with Fastmail again")
	}
	// Mark an in-flight rotation durably. A crash or failed keyring write after
	// the server rotates must never make another process reuse an old grant.
	pending := current
	pending.Reconnect = true
	pending.Token.AccessToken = ""
	if s.persist {
		if err := saveFastmailCredential(s.identity.Email, pending); err != nil {
			return fastmailFailure("could not safely save Fastmail's renewal state; unlock your keyring and reconnect")
		}
	}
	s.failed = true
	client := s.client
	if client == nil {
		client = authContext(context.Background()).Value(oauth2.HTTPClient).(*http.Client)
	}
	copyClient := *client
	copyClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	raw, err := fastmailRequestToken(ctx, &copyClient, url.Values{"client_id": {s.identity.ClientID}, "grant_type": {"refresh_token"}, "refresh_token": {current.Token.RefreshToken}})
	if err != nil {
		return err
	}
	// Retain rotation BEFORE checking scope, username, type or expiry. Invalid
	// responses remain unusable, but never leave the superseded token on disk.
	rotated := fastmailRawString(raw, "refresh_token")
	pending.Token.RefreshToken = rotated
	if s.persist {
		if err := saveFastmailCredential(s.identity.Email, pending); err != nil {
			return fastmailFailure("could not save the rotated Fastmail grant; unlock your keyring and reconnect")
		}
	}
	next, err := fastmailParseToken(raw, s.identity.RemoteID, false)
	if err != nil {
		return err
	}
	if rotated == current.Token.RefreshToken {
		return fastmailFailure("Fastmail did not rotate its public-client refresh token; sign in again")
	}
	credential := fastmailCredentialFor(next)
	credential.Generation = current.Generation
	if s.persist {
		if err := saveFastmailCredential(s.identity.Email, credential); err != nil {
			return fastmailFailure("could not save renewed Fastmail sign-in; unlock your keyring and reconnect")
		}
	}
	s.token = credential.token()
	s.failed = false
	return nil
}

func validFastmailIdentity(identity Identity) bool {
	return identity.Auth == FastmailAuth && identity.Provider == FastmailProvider && validFastmailUsername(identity.Email) &&
		validFastmailValue(identity.ClientID, 4096) && validFastmailUsername(identity.RemoteID) && strings.EqualFold(identity.Email, identity.RemoteID)
}

func FastmailService(identity Identity, token *oauth2.Token, persist bool) (*mailbox.Gmail, error) {
	credential := fastmailCredentialFor(token)
	if !validFastmailIdentity(identity) || token == nil || credential.Username != identity.RemoteID || credential.Generation == "" {
		return nil, fastmailFailure("Fastmail account identity is incomplete; sign in again")
	}
	return &mailbox.Gmail{Email: identity.Email, Server: identity.MailServer(), OAuthProvider: FastmailProvider,
		TokenSource: &fastmailTokens{identity: identity, token: token, persist: persist, generation: credential.Generation}}, nil
}

func SaveFastmail(identity Identity, token *oauth2.Token) error {
	credential := fastmailCredentialFor(token)
	if !validFastmailIdentity(identity) || token == nil || credential.Username != identity.RemoteID || credential.Generation == "" ||
		!validFastmailValue(token.AccessToken, 32768) || !validFastmailValue(token.RefreshToken, 32768) || !strings.EqualFold(token.TokenType, "Bearer") || token.Expiry.IsZero() || !fastmailContains(strings.Fields(credential.Scope), fastmailMailScope) {
		return fastmailFailure("Fastmail sign-in is incomplete; sign in again")
	}
	// Share the bare-address lifecycle lock with password/Google upgrades, then
	// the provider lock used by refresh and removal; always in that order.
	return withGoogleLock(identity.Email, func() error {
		return withFastmailLock(identity.Email, func() error {
			registry, err := Accounts()
			if err != nil {
				return err
			}
			i := registry.indexOf(identity.Key())
			if i >= 0 {
				old := registry.Accounts[i]
				if old.Provider != FastmailProvider {
					return errors.New("this address belongs to a different saved provider; remove that account before adding Fastmail")
				}
				identity.Email, identity.Name, identity.Signature = old.Email, old.Name, old.Signature
			}
			credential.Generation = oauth2.GenerateVerifier()
			if err := saveFastmailCredential(identity.Email, credential); err != nil {
				return errFastmailSessionOnly
			}
			if i >= 0 {
				registry.Accounts[i] = identity
			} else {
				registry.Accounts = append(registry.Accounts, identity)
			}
			registry.Active = identity.Key()
			if err := SaveAccounts(registry); err != nil {
				return err
			}
			*token = *credential.token()
			for _, service := range []string{passwordKeyring, smtpPasswordKeyring} {
				if err := secrets.Delete(service, identity.Email); err != nil && !errors.Is(err, keyring.ErrNotFound) {
					return errors.New("Fastmail connected, but its obsolete app password could not be removed from the keyring; unlock it and reconnect")
				}
			}
			return nil
		})
	})
}

func removeFastmailAccount(key string) error {
	registry, err := Accounts()
	if err != nil {
		return err
	}
	i := registry.indexOf(key)
	if i < 0 {
		return nil
	}
	identity := registry.Accounts[i]
	if identity.Provider != FastmailProvider {
		return errors.New("saved account provider changed; retry removal")
	}
	for _, service := range []string{fastmailKeyring, smtpPasswordKeyring} {
		user := identity.Email
		if service == fastmailKeyring {
			user = strings.ToLower(user)
		}
		if err := secrets.Delete(service, user); err != nil && !errors.Is(err, keyring.ErrNotFound) {
			return errors.New("could not remove Fastmail credentials; unlock your keyring and retry")
		}
	}
	return forgetAccount(registry, i, passwordKeyring, identity.Email)
}

type FastmailConnection struct {
	Identity Identity
	Service  *mailbox.Gmail
	Folders  []mailbox.Folder
	Notice   string
}

func ConnectFastmail(ctx context.Context, login *FastmailLogin, remember bool, expectedEmail string) (FastmailConnection, error) {
	return connectFastmail(ctx, login, remember, expectedEmail, func(service *mailbox.Gmail) ([]mailbox.Folder, error) {
		folders, err := service.Folders()
		if err == nil {
			err = ctx.Err()
		}
		if err == nil {
			err = service.VerifySMTP()
		}
		return folders, err
	})
}

func connectFastmail(ctx context.Context, login *FastmailLogin, remember bool, expectedEmail string, verify func(*mailbox.Gmail) ([]mailbox.Folder, error)) (FastmailConnection, error) {
	identity, token, err := login.Complete(ctx)
	if err != nil {
		return FastmailConnection{}, err
	}
	if expectedEmail != "" && !strings.EqualFold(identity.Email, expectedEmail) {
		return FastmailConnection{}, errors.New("you signed in to a different Fastmail mailbox; choose the original mailbox or add this as another account")
	}
	registry, err := Accounts()
	if err != nil {
		return FastmailConnection{}, err
	}
	if i := registry.indexOf(identity.Key()); i >= 0 {
		old := registry.Accounts[i]
		if old.Provider != FastmailProvider {
			return FastmailConnection{}, errors.New("this address belongs to a different saved provider; remove that account before adding Fastmail")
		}
		identity.Email, identity.Name, identity.Signature = old.Email, old.Name, old.Signature
	}
	service, err := FastmailService(identity, token, false)
	if err != nil {
		return FastmailConnection{}, err
	}
	result := FastmailConnection{Identity: identity, Service: service}
	if err := ctx.Err(); err != nil {
		service.Close()
		return FastmailConnection{}, err
	}
	type verification struct {
		folders []mailbox.Folder
		err     error
	}
	verified := make(chan verification, 1)
	go func() { folders, err := verify(service); verified <- verification{folders, err} }()
	select {
	case <-ctx.Done():
		service.Close()
		return FastmailConnection{}, ctx.Err()
	case check := <-verified:
		if check.err != nil {
			service.Close()
			return FastmailConnection{}, check.err
		}
		result.Folders = check.folders
	}
	if err := ctx.Err(); err != nil {
		service.Close()
		return FastmailConnection{}, err
	}
	if remember {
		// Verification can refresh a near-expiry token. Save the source's latest
		// grant, never the authorization response that rotation superseded.
		token, err = service.TokenSource.Token()
		if err != nil {
			service.Close()
			return FastmailConnection{}, err
		}
		if err := SaveFastmail(identity, token); err != nil {
			if !errors.Is(err, errFastmailSessionOnly) {
				service.Close()
				return FastmailConnection{}, err
			}
			result.Notice = err.Error()
		} else {
			credential := fastmailCredentialFor(token)
			service.TokenSource = &fastmailTokens{identity: identity, token: token, persist: true, generation: credential.Generation}
		}
	}
	return result, nil
}
