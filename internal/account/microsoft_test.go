package account

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hacke-rc/poste/internal/mailbox"
	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"
)

func TestMicrosoftRefreshSharedAcrossClientsAndRemoval(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	keyring.MockInit()
	identity := Identity{Email: "person@example.com", Provider: MicrosoftProvider, ClientID: "client", RemoteID: "remote"}
	old := &oauth2.Token{AccessToken: "expired-access", RefreshToken: "old-refresh", Expiry: time.Now().Add(-time.Hour)}
	if err := SaveMicrosoft(identity, old); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		r.ParseForm()
		if r.Form.Get("refresh_token") != "old-refresh" {
			t.Error("incorrect refresh credential")
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"access_token": "new-access", "refresh_token": "new-refresh", "token_type": "Bearer", "expires_in": 3600})
	}))
	defer server.Close()
	config := &oauth2.Config{ClientID: "client", Endpoint: oauth2.Endpoint{TokenURL: server.URL, AuthStyle: oauth2.AuthStyleInParams}}
	a := &microsoftTokens{identity: identity, persist: true, config: config}
	b := &microsoftTokens{identity: identity, persist: true, config: config}
	var wg sync.WaitGroup
	for _, s := range []*microsoftTokens{a, b} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			token, err := s.Token()
			if err != nil || token.AccessToken != "new-access" {
				t.Errorf("refresh failed: %v", err)
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("concurrent clients refreshed %d times", calls.Load())
	}
	saved, err := loadMicrosoftToken(identity.Email)
	if err != nil || saved.RefreshToken != "new-refresh" {
		t.Fatal("rotated token was not persisted", err)
	}
	if err = Remove(identity.Key()); err != nil {
		t.Fatal(err)
	}
	if _, err = a.Token(); !errors.Is(err, mailbox.ErrAuthentication) {
		t.Fatal("removed account still has persistent access", err)
	}
	if _, err = loadMicrosoftToken(identity.Email); !errors.Is(err, mailbox.ErrAuthentication) {
		t.Fatal("refresh resurrected removed credentials")
	}
}
func TestMicrosoftAuthErrorsDoNotExposeResponseSecrets(t *testing.T) {
	err := &oauth2.RetrieveError{ErrorCode: "invalid_grant", ErrorDescription: "private-token", Body: []byte("private-token")}
	result := microsoftAuthError(err)
	if strings.Contains(result.Error(), "private-token") || !errors.Is(result, mailbox.ErrAuthentication) {
		t.Fatal(result)
	}
	err = &oauth2.RetrieveError{ErrorCode: "invalid_request", ErrorDescription: "AADSTS50059: private-token"}
	if result = microsoftAuthError(err); strings.Contains(result.Error(), "private-token") || !strings.Contains(result.Error(), "tenant") {
		t.Fatal(result)
	}
	err = &oauth2.RetrieveError{ErrorCode: "invalid_client", ErrorDescription: "AADSTS7000218: private-token", Body: []byte("private-token")}
	if result = microsoftAuthError(err); strings.Contains(result.Error(), "private-token") || !strings.Contains(result.Error(), "Allow public client flows") {
		t.Fatal(result)
	}
	err = &oauth2.RetrieveError{ErrorCode: "invalid_grant", ErrorDescription: "AADSTS65001: private-token"}
	if result = microsoftAuthError(err); strings.Contains(result.Error(), "private-token") || !strings.Contains(result.Error(), "AADSTS65001") || !errors.Is(result, mailbox.ErrAuthentication) {
		t.Fatal(result)
	}
}
func TestMicrosoftRegistrationAndIdentityPersist(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	keyring.MockInit()
	if err := ConfigureMicrosoft("not a client ID"); err == nil {
		t.Fatal("invalid ID accepted")
	}
	id := "11111111-2222-4333-8444-555555555555"
	if err := ConfigureMicrosoft(id); err != nil {
		t.Fatal(err)
	}
	if got, err := microsoftClientID(); err != nil || got != id {
		t.Fatal("registration not saved")
	}
	if err := ConfigureMicrosoftTenant("../../bad"); err == nil {
		t.Fatal("invalid tenant accepted")
	}
	if err := ConfigureMicrosoftTenant("consumers"); err != nil || microsoftTenant() != "consumers" {
		t.Fatal("tenant not saved")
	}
	identity := Identity{Email: "person@example.com", Provider: MicrosoftProvider, ClientID: id, Tenant: "consumers", RemoteID: "remote"}
	if err := SaveMicrosoft(identity, &oauth2.Token{AccessToken: "access", RefreshToken: "refresh"}); err != nil {
		t.Fatal(err)
	}
	identity = IdentityFor(identity.Email)
	identity.Name = "Personal"
	identity.Signature = "Regards"
	if err := UpdateIdentity(identity); err != nil {
		t.Fatal(err)
	}
	restored := IdentityFor(identity.Email)
	if restored.Provider != MicrosoftProvider || restored.Tenant != "consumers" || restored.ClientID != id || restored.Signature != "Regards" {
		t.Fatal("settings lost provider metadata")
	}
	service, err := OpenService(identity.Email)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := service.(*mailbox.Microsoft); !ok {
		t.Fatal("Microsoft account restored as Gmail")
	}
}

func TestMicrosoftAndGmailShareAddressWithoutSharingIdentity(t *testing.T) {
	for _, microsoftFirst := range []bool{false, true} {
		t.Run(fmt.Sprint(microsoftFirst), func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			keyring.MockInit()
			email := "person@example.com"
			identity := Identity{Email: email, Provider: MicrosoftProvider, ClientID: "client"}
			saveGmail := func() {
				if err := Save(Config{Email: email}, "gmail-password"); err != nil {
					t.Fatal(err)
				}
			}
			saveMicrosoft := func() {
				if err := SaveMicrosoft(identity, &oauth2.Token{AccessToken: "access"}); err != nil {
					t.Fatal(err)
				}
			}
			if microsoftFirst {
				saveMicrosoft()
				saveGmail()
			} else {
				saveGmail()
				saveMicrosoft()
			}
			r, err := Accounts()
			if err != nil || len(r.Accounts) != 2 {
				t.Fatal("provider replaced existing account", err)
			}
			gmail, err := OpenService(email)
			if err != nil {
				t.Fatal(err)
			}
			if g, ok := gmail.(*mailbox.Gmail); !ok || g.Email != email || g.Password != "gmail-password" {
				t.Fatal("Gmail identity or credentials changed")
			}
			microsoft, err := OpenService(identity.Key())
			if err != nil {
				t.Fatal(err)
			}
			if g, ok := microsoft.(*mailbox.Microsoft); !ok || g.Email != email {
				t.Fatal("Microsoft key leaked into sender address")
			}
			if err := Activate(identity.Key()); err != nil {
				t.Fatal(err)
			}
			active, err := Load()
			if err != nil || active.AccountKey != identity.Key() || active.Email != email {
				t.Fatal("active account lost provider", err)
			}
			draftID := NewDraftID()
			for _, key := range []string{email, identity.Key()} {
				if err := SaveDraftRecord(DraftRecord{ID: draftID, Email: key, Draft: mailbox.Draft{Subject: key}, State: DraftStateDraft}); err != nil {
					t.Fatal(err)
				}
			}
			for _, key := range []string{email, identity.Key()} {
				records, err := DraftRecords(key)
				if err != nil || len(records) != 1 || records[0].Draft.Subject != key {
					t.Fatal("providers shared drafts", err)
				}
			}
			identity.Signature = "Microsoft signature"
			if err := UpdateIdentity(identity); err != nil {
				t.Fatal(err)
			}
			if IdentityFor(email).Signature != "" || IdentityFor(identity.Key()).Signature != identity.Signature {
				t.Fatal("settings crossed providers")
			}
			if err := Remove(identity.Key()); err != nil {
				t.Fatal(err)
			}
			if password, err := Password(email); err != nil || password != "gmail-password" {
				t.Fatal("removing Microsoft affected Gmail credentials")
			}
			r, err = Accounts()
			if err != nil || len(r.Accounts) != 1 || r.Accounts[0].Provider != "" {
				t.Fatal("removed wrong provider")
			}
		})
	}
}
