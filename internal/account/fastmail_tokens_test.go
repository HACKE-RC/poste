package account

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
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

func fastmailTestIdentity() Identity {
	return Identity{Email: "person@example.com", Provider: FastmailProvider, Auth: FastmailAuth, ClientID: "synthetic-fastmail-client", RemoteID: "person@example.com"}
}

func fastmailTestToken(t *testing.T, expired bool) *oauth2.Token {
	t.Helper()
	data, _ := json.Marshal(fastmailTestTokenResponse("synthetic-refresh"))
	var raw map[string]json.RawMessage
	_ = json.Unmarshal(data, &raw)
	token, err := fastmailParseToken(raw, "", true)
	if err != nil {
		t.Fatal(err)
	}
	if expired {
		token.Expiry = time.Now().Add(-time.Hour)
	}
	return token
}

func fastmailTestSource(t *testing.T, identity Identity, token *oauth2.Token, persist bool, handler func(*http.Request) (*http.Response, error)) *fastmailTokens {
	t.Helper()
	service, err := FastmailService(identity, token, persist)
	if err != nil {
		t.Fatal(err)
	}
	source := service.TokenSource.(*fastmailTokens)
	source.client = fastmailTestClient(t, handler, nil)
	return source
}

func TestFastmailRotationSerializedAcrossTokenSources(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	keyring.MockInit()
	identity := fastmailTestIdentity()
	token := fastmailTestToken(t, true)
	if err := SaveFastmail(identity, token); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	handler := func(r *http.Request) (*http.Response, error) {
		call := calls.Add(1)
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		want := "synthetic-refresh"
		if call == 2 {
			want = "synthetic-rotated-one"
		}
		if r.Form.Get("refresh_token") != want || len(r.PostForm) != 3 || r.Form.Get("client_id") != identity.ClientID || r.Form.Get("grant_type") != "refresh_token" || r.Header.Get("Authorization") != "" {
			t.Error("reused superseded refresh token or authenticated public client")
		}
		refresh := "synthetic-rotated-one"
		if call == 2 {
			refresh = "synthetic-rotated-two"
		}
		return fastmailTestResponse(http.StatusOK, fastmailTestTokenResponse(refresh)), nil
	}
	sources := make([]*fastmailTokens, 8)
	for i := range sources {
		sources[i] = fastmailTestSource(t, identity, token, true, handler)
	}
	var wait sync.WaitGroup
	for _, source := range sources {
		wait.Add(1)
		go func(source *fastmailTokens) {
			defer wait.Done()
			next, err := source.Token()
			if err != nil || next.RefreshToken != "synthetic-rotated-one" {
				t.Errorf("shared rotation failed: %v", err)
			}
		}(source)
	}
	wait.Wait()
	if calls.Load() != 1 {
		t.Fatal("parallel sources refreshed the same grant", calls.Load())
	}
	if err := withFastmailLock(identity.Email, func() error {
		credential, err := loadFastmailCredential(identity.Email)
		if err != nil {
			return err
		}
		credential.Token.Expiry = time.Now().Add(-time.Hour)
		return saveFastmailCredential(identity.Email, credential)
	}); err != nil {
		t.Fatal(err)
	}
	if next, err := sources[0].Token(); err != nil || next.RefreshToken != "synthetic-rotated-two" {
		t.Fatal("did not reload latest keyring rotation", err)
	}
	if calls.Load() != 2 {
		t.Fatal("wrong refresh count")
	}
	// A replacement grant may have the same username and static client ID.
	// Its generation still invalidates consumers bound to the previous grant.
	if err := SaveFastmail(identity, fastmailTestToken(t, false)); err != nil {
		t.Fatal(err)
	}
	if _, err := sources[0].Token(); !errors.Is(err, mailbox.ErrAuthentication) {
		t.Fatal("old consumer survived grant replacement", err)
	}
}

func TestFastmailRotatedTokenRetainedBeforeResponseValidation(t *testing.T) {
	for name, change := range map[string]func(map[string]any){
		"username": func(m map[string]any) { m["username"] = "different@example.com" },
		"scope":    func(m map[string]any) { m["scope"] = "offline_access" },
		"type":     func(m map[string]any) { m["token_type"] = "DPoP" },
		"expiry":   func(m map[string]any) { delete(m, "expires_in") },
		"access":   func(m map[string]any) { delete(m, "access_token") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			keyring.MockInit()
			identity := fastmailTestIdentity()
			token := fastmailTestToken(t, true)
			if err := SaveFastmail(identity, token); err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			handler := func(r *http.Request) (*http.Response, error) {
				calls.Add(1)
				response := fastmailTestTokenResponse("synthetic-rotated")
				change(response)
				return fastmailTestResponse(http.StatusOK, response), nil
			}
			first := fastmailTestSource(t, identity, token, true, handler)
			second := fastmailTestSource(t, identity, token, true, handler)
			if _, err := first.Token(); !errors.Is(err, mailbox.ErrAuthentication) {
				t.Fatal("invalid renewed token used", err)
			}
			credential, err := loadFastmailCredential(identity.Email)
			if err != nil || !credential.Reconnect || credential.Token.RefreshToken != "synthetic-rotated" || credential.Token.AccessToken != "" {
				t.Fatal("discarded rotation or retained usable invalid token", err)
			}
			if _, err := second.Token(); !errors.Is(err, mailbox.ErrAuthentication) {
				t.Fatal("second source reused superseded token", err)
			}
			if _, err := first.Token(); !errors.Is(err, mailbox.ErrAuthentication) {
				t.Fatal("first source retried invalid grant", err)
			}
			if calls.Load() != 1 {
				t.Fatal("retried superseded token")
			}
		})
	}
}

func TestFastmailRefreshRequiresRotationAndNeverRetriesAmbiguousResponse(t *testing.T) {
	for _, mode := range []string{"same", "missing", "transport", "malformed", "revoked"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			keyring.MockInit()
			identity := fastmailTestIdentity()
			token := fastmailTestToken(t, true)
			if err := SaveFastmail(identity, token); err != nil {
				t.Fatal(err)
			}
			calls := 0
			handler := func(r *http.Request) (*http.Response, error) {
				calls++
				switch mode {
				case "transport":
					return nil, errors.New("synthetic-private-transport-error")
				case "malformed":
					return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader("{"))}, nil
				case "revoked":
					return fastmailTestResponse(http.StatusBadRequest, map[string]string{"error": "invalid_grant", "error_description": "synthetic-private-error"}), nil
				default:
					response := fastmailTestTokenResponse("synthetic-refresh")
					if mode == "missing" {
						delete(response, "refresh_token")
					}
					return fastmailTestResponse(http.StatusOK, response), nil
				}
			}
			first := fastmailTestSource(t, identity, token, true, handler)
			second := fastmailTestSource(t, identity, token, true, handler)
			for _, source := range []*fastmailTokens{first, second, first} {
				if _, err := source.Token(); !errors.Is(err, mailbox.ErrAuthentication) || strings.Contains(err.Error(), "synthetic-private") {
					t.Fatal("missing or unsafe refresh error", err)
				}
			}
			if calls != 1 {
				t.Fatal("retried ambiguous or superseded refresh")
			}
		})
	}
}

type fastmailFailureKeyring struct {
	mu         sync.Mutex
	values     map[string]string
	sets       int
	failSet    int
	failDelete bool
}

func (s *fastmailFailureKeyring) Get(service, user string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.values[service+"\x00"+user]
	if !ok {
		return "", keyring.ErrNotFound
	}
	return value, nil
}
func (s *fastmailFailureKeyring) Set(service, user, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sets++
	if s.sets == s.failSet {
		return errors.New("synthetic-private-keyring-error")
	}
	if s.values == nil {
		s.values = map[string]string{}
	}
	s.values[service+"\x00"+user] = value
	return nil
}
func (s *fastmailFailureKeyring) Delete(service, user string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failDelete {
		return errors.New("synthetic-private-keyring-error")
	}
	delete(s.values, service+"\x00"+user)
	return nil
}

func TestFastmailKeyringFailureNeverReusesRotatedGrant(t *testing.T) {
	for _, stage := range []int{1, 2, 3} {
		t.Run(string(rune('0'+stage)), func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			store := &fastmailFailureKeyring{}
			useKeyring(t, store, time.Second)
			identity := fastmailTestIdentity()
			token := fastmailTestToken(t, true)
			if err := SaveFastmail(identity, token); err != nil {
				t.Fatal(err)
			}
			store.failSet = store.sets + stage
			calls := 0
			handler := func(r *http.Request) (*http.Response, error) {
				calls++
				return fastmailTestResponse(http.StatusOK, fastmailTestTokenResponse("synthetic-rotated")), nil
			}
			first := fastmailTestSource(t, identity, token, true, handler)
			if _, err := first.Token(); !errors.Is(err, mailbox.ErrAuthentication) || strings.Contains(err.Error(), "synthetic-private") {
				t.Fatal("keyring failure leaked or returned access token", err)
			}
			if stage == 1 {
				if calls != 0 {
					t.Fatal("renewed before durable in-flight marker")
				}
				return
			}
			second := fastmailTestSource(t, identity, token, true, handler)
			if _, err := second.Token(); !errors.Is(err, mailbox.ErrAuthentication) {
				t.Fatal("keyring failure allowed old refresh retry", err)
			}
			if calls != 1 {
				t.Fatal("reused superseded refresh after keyring failure")
			}
		})
	}
}

func TestFastmailRemovalAndPasswordSwitchWaitForRotation(t *testing.T) {
	for _, password := range []bool{false, true} {
		t.Run(map[bool]string{false: "removal", true: "password"}[password], func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			keyring.MockInit()
			identity := fastmailTestIdentity()
			token := fastmailTestToken(t, true)
			if err := SaveFastmail(identity, token); err != nil {
				t.Fatal(err)
			}
			started, release := make(chan struct{}), make(chan struct{})
			source := fastmailTestSource(t, identity, token, true, func(r *http.Request) (*http.Response, error) {
				close(started)
				<-release
				return fastmailTestResponse(http.StatusOK, fastmailTestTokenResponse("synthetic-rotated")), nil
			})
			refreshed := make(chan error, 1)
			go func() { _, err := source.Token(); refreshed <- err }()
			<-started
			changed := make(chan error, 1)
			go func() {
				if password {
					changed <- SaveMail(Identity{Email: identity.Email, Provider: FastmailProvider}, "synthetic-app-password")
				} else {
					changed <- Remove(identity.Key())
				}
			}()
			close(release)
			if err := <-refreshed; err != nil {
				t.Fatal(err)
			}
			if err := <-changed; err != nil {
				t.Fatal(err)
			}
			if _, err := source.Token(); !errors.Is(err, mailbox.ErrAuthentication) {
				t.Fatal("stale source resurrected removed/replaced grant", err)
			}
			if _, err := secrets.Get(fastmailKeyring, identity.Email); !errors.Is(err, keyring.ErrNotFound) {
				t.Fatal("obsolete refresh remained in keyring", err)
			}
			if password {
				service, err := OpenService(identity.Key())
				if err != nil {
					t.Fatal(err)
				}
				mail := service.(*mailbox.Gmail)
				defer mail.Close()
				if mail.TokenSource != nil || mail.OAuthProvider != "" || mail.Password != "synthetic-app-password" || mail.Server.IMAPHost != "imap.fastmail.com" {
					t.Fatal("password fallback routed to OAuth or wrong server")
				}
			}
		})
	}
}

func TestFastmailPasswordUpgradePreservesIdentityDraftsAndOutlook(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	keyring.MockInit()
	old := Identity{Provider: FastmailProvider, Email: "Person@example.com", Name: "Person", Signature: "Synthetic signature"}
	if err := SaveMail(old, "synthetic-password"); err != nil {
		t.Fatal(err)
	}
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
	identity := fastmailTestIdentity()
	token := fastmailTestToken(t, false)
	if err := SaveFastmail(identity, token); err != nil {
		t.Fatal(err)
	}
	saved := IdentityFor(old.Key())
	if saved.Provider != FastmailProvider || saved.Auth != FastmailAuth || saved.Email != old.Email || saved.Key() != old.Key() || saved.Name != old.Name || saved.Signature != old.Signature {
		t.Fatal("upgrade lost identity or presentation")
	}
	registry, _ = Accounts()
	if len(registry.Accounts) != 2 || registry.Default != old.Key() {
		t.Fatal("upgrade replaced same-address Outlook or default")
	}
	records, err := DraftRecords(old.Key())
	if err != nil || len(records) != 1 || records[0].ID != draft.ID {
		t.Fatal("upgrade orphaned drafts", err)
	}
	service, err := OpenService(old.Key())
	if err != nil {
		t.Fatal(err)
	}
	mail := service.(*mailbox.Gmail)
	defer mail.Close()
	if mail.TokenSource == nil || mail.OAuthProvider != FastmailProvider || mail.Password != "" || mail.Server.IMAPHost != "imap.fastmail.com" {
		t.Fatal("saved Fastmail did not route to native OAuth")
	}
	if _, err := Password(old.Email); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatal("retained obsolete password")
	}
	if err := SaveGoogle(googleTestIdentity(), expiredGoogleToken()); err == nil {
		t.Fatal("Google silently replaced same-address Fastmail")
	}
	if err := SaveMail(Identity{Email: old.Email}, "wrong-provider-password"); err == nil {
		t.Fatal("Gmail password silently replaced Fastmail")
	}
	if err := Remove(old.Key()); err != nil {
		t.Fatal(err)
	}
	if _, err := loadMicrosoftToken(outlook.Email); err != nil {
		t.Fatal("Fastmail removal deleted Outlook credentials", err)
	}
	dir, _ := localfs.ConfigDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{"synthetic-password", "synthetic-refresh", "synthetic-access", "synthetic-outlook-access"} {
			if strings.Contains(string(data), secret) {
				t.Fatal("secret stored outside keyring")
			}
		}
	}
}

func TestFastmailRefusesSameAddressGmailAndKeepsClientIDs(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	keyring.MockInit()
	if err := SaveMail(Identity{Email: "person@example.com", Name: "Gmail"}, "synthetic-gmail-password"); err != nil {
		t.Fatal(err)
	}
	if err := SaveFastmail(fastmailTestIdentity(), fastmailTestToken(t, false)); err == nil {
		t.Fatal("Fastmail silently upgraded Gmail")
	}
	if got, err := Password("person@example.com"); err != nil || got != "synthetic-gmail-password" {
		t.Fatal("provider mismatch damaged Gmail credential", err)
	}
	if err := Remove("person@example.com"); err != nil {
		t.Fatal(err)
	}
	first := fastmailTestIdentity()
	if err := SaveFastmail(first, fastmailTestToken(t, false)); err != nil {
		t.Fatal(err)
	}
	second := first
	second.Email = "second@example.com"
	second.RemoteID = second.Email
	second.ClientID = "second-dynamic-client"
	token := fastmailTestToken(t, false)
	credential := fastmailCredentialFor(token)
	credential.Username = second.RemoteID
	token = credential.token()
	if err := SaveFastmail(second, token); err != nil {
		t.Fatal(err)
	}
	if IdentityFor(first.Key()).ClientID != first.ClientID || IdentityFor(second.Key()).ClientID != second.ClientID {
		t.Fatal("new registration overwrote another account's client ID")
	}
}

func TestFastmailConnectVerificationBindingAndKeyringFailure(t *testing.T) {
	for _, mode := range []string{"saved", "session", "keyring", "verification", "different", "provider"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			keyring.MockInit()
			if mode == "keyring" {
				useKeyring(t, unavailableGoogleKeyring{}, time.Second)
			}
			if mode == "provider" {
				if err := SaveMail(Identity{Email: "person@example.com"}, "synthetic-password"); err != nil {
					t.Fatal(err)
				}
			}
			expected := ""
			if mode == "different" {
				expected = "different@example.com"
			}
			checked := false
			result, err := connectFastmail(context.Background(), readyFastmailLogin(t), mode != "session", expected, func(service *mailbox.Gmail) ([]mailbox.Folder, error) {
				checked = true
				if service.OAuthProvider != FastmailProvider || service.TokenSource == nil || service.Password != "" {
					t.Error("verification did not use Fastmail OAuth")
				}
				registry, err := Accounts()
				if err != nil || len(registry.Accounts) != 0 {
					t.Error("persisted before read-only verification")
				}
				if mode == "verification" {
					return nil, mailbox.ErrAuthentication
				}
				return []mailbox.Folder{{Name: "INBOX"}}, nil
			})
			if mode == "different" || mode == "provider" {
				if err == nil || checked {
					t.Fatal("incorrect identity reached verification")
				}
				return
			}
			if !checked {
				t.Fatal("skipped mail verification")
			}
			if mode == "verification" {
				if !errors.Is(err, mailbox.ErrAuthentication) {
					t.Fatal(err)
				}
				return
			}
			if err != nil || result.Service == nil || len(result.Folders) != 1 {
				t.Fatal("connection failed", err)
			}
			defer result.Service.Close()
			if result.Service.TokenSource.(*fastmailTokens).persist != (mode == "saved") {
				t.Fatal("wrong credential persistence mode")
			}
			if mode == "keyring" && (result.Notice == "" || strings.Contains(result.Notice, "synthetic-private")) {
				t.Fatal("missing or unsafe session-only notice")
			}
			registry, err := Accounts()
			if err != nil || (len(registry.Accounts) == 1) != (mode == "saved") {
				t.Fatal("unexpected registry persistence", err)
			}
		})
	}
}

func TestFastmailConnectCancellationDoesNotPersist(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	keyring.MockInit()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	login := readyFastmailLogin(t)
	go func() {
		_, err := connectFastmail(ctx, login, true, "", func(*mailbox.Gmail) ([]mailbox.Folder, error) { close(started); <-release; return nil, nil })
		done <- err
	}()
	<-started
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		close(release)
		t.Fatal("verification ignored cancellation")
	}
	close(release)
	registry, err := Accounts()
	if err != nil || len(registry.Accounts) != 0 {
		t.Fatal("cancelled connection persisted", err)
	}
}

func TestFastmailRemovalKeyringFailureKeepsAccount(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	store := &fastmailFailureKeyring{}
	useKeyring(t, store, time.Second)
	identity := fastmailTestIdentity()
	if err := SaveFastmail(identity, fastmailTestToken(t, false)); err != nil {
		t.Fatal(err)
	}
	store.failDelete = true
	if err := Remove(identity.Key()); err == nil || strings.Contains(err.Error(), "synthetic-private") {
		t.Fatal("missing or unsafe keyring removal error", err)
	}
	registry, err := Accounts()
	if err != nil || len(registry.Accounts) != 1 {
		t.Fatal("lost account after failed credential removal", err)
	}
}
