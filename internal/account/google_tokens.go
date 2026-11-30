package account

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/hacke-rc/poste/internal/mailbox"
	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"
)

const googleKeyring = "poste-google"

var googleLocks sync.Map
var errGoogleBusy = errors.New("Google credentials are busy; retry shortly")
var errGoogleSessionOnly = errors.New("system keyring unavailable; connected for this session only")

func withGoogleLock(email string, fn func() error) error {
	sum := sha256.Sum256([]byte(strings.ToLower(email)))
	name := fmt.Sprintf("google-%x.lock", sum[:16])
	local, _ := googleLocks.LoadOrStore(name, &sync.Mutex{})
	mu := local.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	return withFileLock(name, lockTimeout(40*time.Second, 50*time.Millisecond), errGoogleBusy, fn)
}

func saveGoogleToken(email string, token *oauth2.Token) error {
	data, err := json.Marshal(token)
	if err != nil {
		return err
	}
	return secrets.Set(googleKeyring, strings.ToLower(email), string(data))
}

func loadGoogleToken(email string) (*oauth2.Token, error) {
	data, err := secrets.Get(googleKeyring, strings.ToLower(email))
	if err != nil {
		return nil, fmt.Errorf("%w: unlock your keyring or sign in with Google again", mailbox.ErrAuthentication)
	}
	var token oauth2.Token
	if json.Unmarshal([]byte(data), &token) != nil || token.AccessToken == "" {
		return nil, fmt.Errorf("%w: sign in with Google again", mailbox.ErrAuthentication)
	}
	return &token, nil
}

type googleTokens struct {
	mu       sync.Mutex
	identity Identity
	token    *oauth2.Token
	persist  bool
	config   *oauth2.Config // tests only; production loads the fixed-endpoint config
}

func (s *googleTokens) Token() (*oauth2.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var err error
	if s.persist {
		err = withGoogleLock(s.identity.Email, s.refresh)
	} else {
		err = s.refresh()
	}
	if err != nil {
		return nil, err
	}
	copyToken := *s.token
	return &copyToken, nil
}

func (s *googleTokens) refresh() error {
	current := s.token
	if s.persist {
		registry, err := Accounts()
		if err != nil {
			return fmt.Errorf("%w: could not read saved Google account", mailbox.ErrAuthentication)
		}
		i := registry.indexOf(s.identity.Key())
		if i < 0 || registry.Accounts[i].Auth != GoogleAuth || registry.Accounts[i].RemoteID != s.identity.RemoteID || registry.Accounts[i].ClientID != s.identity.ClientID {
			return fmt.Errorf("%w: this Google sign-in was removed or replaced; reconnect the account", mailbox.ErrAuthentication)
		}
		current, err = loadGoogleToken(s.identity.Email)
		if err != nil {
			return err
		}
	}
	if current == nil {
		return fmt.Errorf("%w: sign in with Google again", mailbox.ErrAuthentication)
	}
	if current.Valid() {
		s.token = current
		return nil
	}
	config := s.config
	if config == nil {
		var err error
		config, err = googleConfig()
		if err != nil || config.ClientID != s.identity.ClientID {
			return fmt.Errorf("%w: import the original Google Desktop app client or sign in again", mailbox.ErrAuthentication)
		}
	}
	ctx, cancel := context.WithTimeout(authContext(context.Background()), 30*time.Second)
	defer cancel()
	next, err := config.TokenSource(ctx, current).Token()
	if err != nil {
		return googleAuthError(err)
	}
	// Google often omits refresh_token when it has not rotated. Never discard
	// the existing offline grant, including with test or future token sources.
	if next.RefreshToken == "" {
		next.RefreshToken = current.RefreshToken
	}
	if scope, ok := next.Extra("scope").(string); ok && scope != "" && !hasGoogleMailScope(next) {
		return fmt.Errorf("%w: Gmail permission was revoked; sign in with Google again", mailbox.ErrAuthentication)
	}
	if s.persist {
		if err := saveGoogleToken(s.identity.Email, next); err != nil {
			return fmt.Errorf("%w: could not save renewed Google sign-in; unlock your keyring", mailbox.ErrAuthentication)
		}
	}
	s.token = next
	return nil
}

func GoogleService(identity Identity, token *oauth2.Token, persist bool) (*mailbox.Gmail, error) {
	if identity.Auth != GoogleAuth || (identity.Provider != "" && identity.Provider != GmailProvider) || identity.Email == "" || identity.ClientID == "" || identity.RemoteID == "" {
		return nil, fmt.Errorf("%w: Google account identity is incomplete; sign in again", mailbox.ErrAuthentication)
	}
	return &mailbox.Gmail{Email: identity.Email, TokenSource: &googleTokens{identity: identity, token: token, persist: persist}}, nil
}

func SaveGoogle(identity Identity, token *oauth2.Token) error {
	if identity.Auth != GoogleAuth || (identity.Provider != "" && identity.Provider != GmailProvider) || identity.Email == "" || identity.ClientID == "" || identity.RemoteID == "" || token == nil || token.AccessToken == "" {
		return fmt.Errorf("%w: Google sign-in is incomplete; sign in again", mailbox.ErrAuthentication)
	}
	identity.Provider = ""
	return withGoogleLock(identity.Email, func() error {
		registry, err := Accounts()
		if err != nil {
			return err
		}
		i := registry.indexOf(identity.Key())
		copyToken := *token
		if i >= 0 {
			old := registry.Accounts[i]
			if old.Provider != "" && old.Provider != GmailProvider {
				return errors.New("this address belongs to a different saved provider; remove that account before adding Google")
			}
			identity.Email, identity.Name, identity.Signature = old.Email, old.Name, old.Signature
			if copyToken.RefreshToken == "" && old.Auth == GoogleAuth && old.RemoteID == identity.RemoteID && old.ClientID == identity.ClientID {
				previous, loadErr := loadGoogleToken(old.Email)
				if loadErr != nil {
					return loadErr
				}
				copyToken.RefreshToken = previous.RefreshToken
			}
		}
		if copyToken.RefreshToken == "" {
			return fmt.Errorf("%w: Google did not provide offline access; sign in again and allow access", mailbox.ErrAuthentication)
		}
		if err := saveGoogleToken(identity.Email, &copyToken); err != nil {
			return errGoogleSessionOnly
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
		// Password upgrades keep their exact storage key, caches and draft IDs.
		// Only this bare-address account's password is obsolete, not Outlook's.
		_ = secrets.Delete(passwordKeyring, identity.Email)
		_ = secrets.Delete(smtpPasswordKeyring, identity.Email)
		return nil
	})
}

func removeGoogleAccount(key string) error {
	registry, err := Accounts()
	if err != nil {
		return err
	}
	i := registry.indexOf(key)
	if i < 0 {
		return nil
	}
	identity := registry.Accounts[i]
	if err := secrets.Delete(googleKeyring, strings.ToLower(identity.Email)); err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return err
	}
	if err := secrets.Delete(smtpPasswordKeyring, identity.Email); err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return err
	}
	return forgetAccount(registry, i, passwordKeyring, identity.Email)
}

type GoogleConnection struct {
	Identity Identity
	Service  *mailbox.Gmail
	Folders  []mailbox.Folder
	Notice   string
}

func ConnectGoogle(ctx context.Context, login *GoogleLogin, remember bool, expectedEmail string) (GoogleConnection, error) {
	return connectGoogle(ctx, login, remember, expectedEmail, func(service *mailbox.Gmail) ([]mailbox.Folder, error) {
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

func connectGoogle(ctx context.Context, login *GoogleLogin, remember bool, expectedEmail string, verify func(*mailbox.Gmail) ([]mailbox.Folder, error)) (GoogleConnection, error) {
	identity, token, err := login.Complete(ctx)
	if err != nil {
		return GoogleConnection{}, err
	}
	if expectedEmail != "" && !strings.EqualFold(identity.Email, expectedEmail) {
		return GoogleConnection{}, errors.New("you signed in to a different Google mailbox; choose the original mailbox or add this as another account")
	}
	// Keep the spelling and presentation settings of an upgraded account even
	// for a session-only connection. Its draft and cache keys must not change.
	registry, err := Accounts()
	if err != nil {
		return GoogleConnection{}, err
	}
	if i := registry.indexOf(identity.Key()); i >= 0 {
		old := registry.Accounts[i]
		if old.Provider != "" && old.Provider != GmailProvider {
			return GoogleConnection{}, errors.New("this address belongs to a different saved provider; remove that account before adding Google")
		}
		identity.Email, identity.Name, identity.Signature = old.Email, old.Name, old.Signature
	}
	service, err := GoogleService(identity, token, false)
	if err != nil {
		return GoogleConnection{}, err
	}
	result := GoogleConnection{Identity: identity, Service: service}
	if err := ctx.Err(); err != nil {
		service.Close()
		return GoogleConnection{}, err
	}
	// Both checks are read-only: LIST and SMTP AUTH, never a mail send. The
	// transport has bounded deadlines; cancellation returns without saving.
	type verification struct {
		folders []mailbox.Folder
		err     error
	}
	verified := make(chan verification, 1)
	go func() {
		folders, err := verify(service)
		verified <- verification{folders, err}
	}()
	select {
	case <-ctx.Done():
		service.Close()
		return GoogleConnection{}, ctx.Err()
	case check := <-verified:
		if check.err != nil {
			service.Close()
			return GoogleConnection{}, check.err
		}
		result.Folders = check.folders
	}
	if err := ctx.Err(); err != nil {
		service.Close()
		return GoogleConnection{}, err
	}
	if remember {
		if err := SaveGoogle(identity, token); err != nil {
			if !errors.Is(err, errGoogleSessionOnly) {
				service.Close()
				return GoogleConnection{}, err
			}
			result.Notice = err.Error()
		} else {
			service.TokenSource = &googleTokens{identity: identity, token: token, persist: true}
		}
	}
	return result, nil
}
