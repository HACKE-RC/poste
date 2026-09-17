package account

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gofrs/flock"
	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"
	"poste/internal/mailbox"
)

const MicrosoftProvider = "microsoft"
const microsoftKeyring = "poste-microsoft"

var microsoftLocks sync.Map
var microsoftErrorCode = regexp.MustCompile(`AADSTS[0-9]+`)

type MicrosoftLogin struct {
	Code   *oauth2.DeviceAuthResponse
	config *oauth2.Config
	tenant string
}

func ConfigureMicrosoftTenant(tenant string) error {
	if tenant != "common" && tenant != "consumers" && tenant != "organizations" {
		if len(tenant) != 36 || strings.ContainsAny(tenant, "/\\?#&%") {
			return errors.New("enter the Directory (tenant) ID")
		}
		for _, r := range tenant {
			if !strings.ContainsRune("0123456789abcdefABCDEF-", r) {
				return errors.New("invalid tenant ID")
			}
		}
	}
	return write("microsoft-tenant", []byte(tenant))
}

func microsoftTenant() string {
	if tenant := os.Getenv("POSTE_MICROSOFT_TENANT"); tenant != "" && !strings.ContainsAny(tenant, "/\\?#&%") {
		return tenant
	}
	d, err := dir()
	if err != nil {
		return "common"
	}
	data, err := os.ReadFile(filepath.Join(d, "microsoft-tenant"))
	if err != nil {
		return "common"
	}
	tenant := strings.TrimSpace(string(data))
	if tenant == "" || strings.ContainsAny(tenant, "/\\?#&%") {
		return "common"
	}
	return tenant
}

func ConfigureMicrosoft(clientID string) error {
	// Client IDs are public GUIDs, never client secrets.
	if len(clientID) != 36 {
		return errors.New("enter the Microsoft Application (client) ID")
	}
	for i, r := range clientID {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if r != '-' {
				return errors.New("invalid client ID")
			}
		} else if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
			return errors.New("invalid client ID")
		}
	}
	b, _ := json.Marshal(struct {
		ClientID string `json:"client_id"`
	}{clientID})
	return write("microsoft.json", b)
}
func microsoftClientID() (string, error) {
	if id := os.Getenv("POSTE_MICROSOFT_CLIENT_ID"); id != "" {
		return id, nil
	}
	d, err := dir()
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(filepath.Join(d, "microsoft.json"))
	if err != nil {
		return "", errors.New("configure Microsoft once with poste --microsoft-client-id YOUR_CLIENT_ID")
	}
	var c struct {
		ClientID string `json:"client_id"`
	}
	if err = json.Unmarshal(data, &c); err != nil {
		return "", err
	}
	if c.ClientID == "" {
		return "", errors.New("Microsoft client ID is missing")
	}
	return c.ClientID, nil
}
func microsoftConfig(id string, tenant string) *oauth2.Config {
	if tenant == "" {
		tenant = "common"
	}
	base := "https://login.microsoftonline.com/" + url.PathEscape(tenant) + "/oauth2/v2.0/"
	return &oauth2.Config{ClientID: id, Scopes: []string{"offline_access", "https://graph.microsoft.com/User.Read", "https://graph.microsoft.com/Mail.ReadWrite", "https://graph.microsoft.com/Mail.Send"}, Endpoint: oauth2.Endpoint{
		AuthURL:       base + "authorize",
		TokenURL:      base + "token",
		DeviceAuthURL: base + "devicecode",
		AuthStyle:     oauth2.AuthStyleInParams,
	}}
}
func authContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, oauth2.HTTPClient, &http.Client{Timeout: 30 * time.Second})
}
func BeginMicrosoft(ctx context.Context) (*MicrosoftLogin, error) {
	id, err := microsoftClientID()
	if err != nil {
		return nil, err
	}
	tenant := microsoftTenant()
	c := microsoftConfig(id, tenant)
	code, err := c.DeviceAuth(authContext(ctx))
	if err != nil {
		return nil, microsoftAuthError(err)
	}
	return &MicrosoftLogin{Code: code, config: c, tenant: tenant}, nil
}
func microsoftAuthError(err error) error {
	var e *oauth2.RetrieveError
	if errors.As(err, &e) {
		code := microsoftErrorCode.FindString(e.ErrorDescription)
		suffix := ""
		if code != "" {
			suffix = " (" + code + ")"
		}
		if code == "AADSTS7000218" {
			return errors.New("enable Authentication → Allow public client flows in the Microsoft app registration, save, then sign in again (AADSTS7000218)")
		}
		if strings.Contains(e.ErrorDescription, "AADSTS50059") {
			return errors.New("Microsoft needs your app's Directory (tenant) ID; configure it with poste --microsoft-tenant TENANT_ID")
		}
		switch e.ErrorCode {
		case "invalid_grant", "interaction_required":
			return fmt.Errorf("%w: sign in to Microsoft again%s", mailbox.ErrAuthentication, suffix)
		case "authorization_declined", "access_denied":
			return errors.New("Microsoft sign-in was declined")
		case "expired_token":
			return errors.New("Microsoft sign-in expired; try again")
		case "invalid_client", "unauthorized_client":
			return fmt.Errorf("Microsoft app configuration rejected%s; enable public client flows and personal plus organizational accounts", suffix)
		}
		return fmt.Errorf("Microsoft sign-in failed (%s)%s", mailbox.Clean(e.ErrorCode), suffix)
	}
	if errors.Is(err, context.Canceled) {
		return errors.New("Microsoft sign-in cancelled")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New("Microsoft sign-in timed out; request a new code")
	}
	var transport *url.Error
	if errors.As(err, &transport) {
		return errors.New("Microsoft sign-in connection failed; check your network and retry")
	}
	if strings.HasPrefix(err.Error(), "oauth2: cannot fetch token: ") {
		return errors.New("Microsoft sign-in response was interrupted; try again")
	}
	if err.Error() == "oauth2: server response missing access_token" {
		return errors.New("Microsoft returned no access token; sign in again")
	}
	// Do not surface token endpoint bodies, which can contain credentials.
	return errors.New("Microsoft returned an unexpected sign-in response; try again")
}
func (l *MicrosoftLogin) Complete(ctx context.Context) (Identity, *oauth2.Token, error) {
	token, err := l.deviceToken(ctx)
	if err != nil {
		return Identity{}, nil, microsoftAuthError(err)
	}
	client := graphHTTP(l.config.TokenSource(authContext(ctx), token))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://graph.microsoft.com/v1.0/me?$select=id,mail,userPrincipalName", nil)
	if err != nil {
		return Identity{}, nil, err
	}
	res, err := client.Do(req)
	if err != nil {
		return Identity{}, nil, errors.New("could not read your Microsoft account identity")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return Identity{}, nil, fmt.Errorf("Microsoft profile access failed (%d); allow User.Read permission", res.StatusCode)
	}
	var profile struct{ ID, Mail, UserPrincipalName string }
	if err = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&profile); err != nil {
		return Identity{}, nil, err
	}
	email := profile.Mail
	if email == "" {
		email = profile.UserPrincipalName
	}
	parsed, err := mail.ParseAddress(email)
	if err != nil || parsed.Address != email || profile.ID == "" {
		return Identity{}, nil, errors.New("Microsoft did not return a usable mailbox address")
	}
	return Identity{Email: email, Provider: MicrosoftProvider, ClientID: l.config.ClientID, Tenant: l.tenant, RemoteID: profile.ID}, token, nil
}
func graphHTTP(source oauth2.TokenSource) *http.Client {
	c := oauth2.NewClient(context.Background(), source)
	c.Timeout = 90 * time.Second
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return errors.New("unexpected Microsoft redirect") }
	return c
}
func microsoftPath(email, suffix string) (string, error) {
	d, err := dir()
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(d, 0700); err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(strings.ToLower(email)))
	return filepath.Join(d, fmt.Sprintf("microsoft-%x.%s", sum[:16], suffix)), nil
}
func withMicrosoftLock(email string, fn func() error) error {
	path, err := microsoftPath(email, "lock")
	if err != nil {
		return err
	}
	local, _ := microsoftLocks.LoadOrStore(path, &sync.Mutex{})
	mu := local.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	lock := flock.New(path)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	ok, err := lock.TryLockContext(ctx, 50*time.Millisecond)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("Microsoft credentials are busy; retry shortly")
	}
	defer lock.Unlock()
	return fn()
}
func saveMicrosoftToken(email string, token *oauth2.Token) error {
	data, err := json.Marshal(token)
	if err != nil {
		return err
	}
	return keyring.Set(microsoftKeyring, strings.ToLower(email), string(data))
}
func loadMicrosoftToken(email string) (*oauth2.Token, error) {
	data, err := keyring.Get(microsoftKeyring, strings.ToLower(email))
	if err != nil {
		return nil, fmt.Errorf("%w: unlock your keyring or sign in to Microsoft again", mailbox.ErrAuthentication)
	}
	var token oauth2.Token
	if err = json.Unmarshal([]byte(data), &token); err != nil {
		return nil, fmt.Errorf("%w: sign in to Microsoft again", mailbox.ErrAuthentication)
	}
	return &token, nil
}

// Serializes refresh across both processes and rereads the keyring under the
// lock. Removing an account cannot be undone by an in-flight token refresh.
type microsoftTokens struct {
	mu       sync.Mutex
	identity Identity
	token    *oauth2.Token
	persist  bool
	config   *oauth2.Config
}

func (s *microsoftTokens) Token() (*oauth2.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	refresh := func() error {
		current := s.token
		if s.persist {
			var err error
			current, err = loadMicrosoftToken(s.identity.Email)
			if err != nil {
				return err
			}
		}
		ctx, cancel := context.WithTimeout(authContext(context.Background()), 30*time.Second)
		defer cancel()
		config := s.config
		if config == nil {
			config = microsoftConfig(s.identity.ClientID, s.identity.Tenant)
		}
		next, err := config.TokenSource(ctx, current).Token()
		if err != nil {
			return microsoftAuthError(err)
		}
		if s.persist && (current == nil || next.AccessToken != current.AccessToken || next.RefreshToken != current.RefreshToken) {
			if err = saveMicrosoftToken(s.identity.Email, next); err != nil {
				return errors.New("could not save renewed Microsoft sign-in to keyring")
			}
		}
		s.token = next
		return nil
	}
	var err error
	if s.persist {
		err = withMicrosoftLock(s.identity.Email, refresh)
	} else {
		err = refresh()
	}
	if err != nil {
		return nil, err
	}
	copy := *s.token
	return &copy, nil
}
func MicrosoftService(identity Identity, token *oauth2.Token, persist bool) (*mailbox.Microsoft, error) {
	path, err := microsoftPath(identity.Email, "db")
	if err != nil {
		return nil, err
	}
	return mailbox.NewMicrosoft(graphHTTP(&microsoftTokens{identity: identity, token: token, persist: persist}), identity.Email, path)
}
func SaveMicrosoft(identity Identity, token *oauth2.Token) error {
	return withMicrosoftLock(identity.Email, func() error {
		registry, err := Accounts()
		if err != nil {
			return err
		}
		if err = saveMicrosoftToken(identity.Email, token); err != nil {
			return errors.New("system keyring unavailable; connected for this session only")
		}
		found := false
		for i, old := range registry.Accounts {
			if strings.EqualFold(old.Email, identity.Email) {
				identity.Name, identity.Signature = old.Name, old.Signature
				registry.Accounts[i] = identity
				found = true
				break
			}
		}
		if !found {
			registry.Accounts = append(registry.Accounts, identity)
		}
		registry.Active = identity.Email
		return SaveAccounts(registry)
	})
}
func IdentityFor(email string) Identity {
	r, _ := Accounts()
	for _, a := range r.Accounts {
		if strings.EqualFold(a.Email, email) {
			return a
		}
	}
	return Identity{Email: email}
}
func OpenService(email string) (mailbox.Service, error) {
	r, err := Accounts()
	if err != nil {
		return nil, err
	}
	identity := Identity{Email: email}
	for _, a := range r.Accounts {
		if strings.EqualFold(a.Email, email) {
			identity = a
			break
		}
	}
	if identity.Provider == MicrosoftProvider {
		var token *oauth2.Token
		err := withMicrosoftLock(email, func() error { var err error; token, err = loadMicrosoftToken(email); return err })
		if err != nil {
			return nil, err
		}
		return MicrosoftService(identity, token, true)
	}
	if identity.Provider != "" && identity.Provider != "gmail" {
		return nil, errors.New("unsupported mail provider")
	}
	password, err := Password(email)
	if err != nil {
		return nil, fmt.Errorf("%w: unlock your system keyring or enter your app password again", mailbox.ErrAuthentication)
	}
	return &mailbox.Gmail{Email: email, Password: password}, nil
}

type MicrosoftConnection struct {
	Identity Identity
	Service  *mailbox.Microsoft
	Folders  []mailbox.Folder
	Notice   string
}

func ConnectMicrosoft(ctx context.Context, login *MicrosoftLogin, remember bool, expectedEmail string) (MicrosoftConnection, error) {
	identity, token, err := login.Complete(ctx)
	if err != nil {
		return MicrosoftConnection{}, err
	}
	if expectedEmail != "" && !strings.EqualFold(identity.Email, expectedEmail) {
		return MicrosoftConnection{}, fmt.Errorf("you signed in to a different Microsoft mailbox; choose %s or add it as another account", expectedEmail)
	}
	service, err := MicrosoftService(identity, token, false)
	if err != nil {
		return MicrosoftConnection{}, err
	}
	folders, err := service.Folders()
	if err != nil {
		return MicrosoftConnection{}, err
	}
	if err = ctx.Err(); err != nil {
		return MicrosoftConnection{}, err
	}
	result := MicrosoftConnection{Identity: identity, Service: service, Folders: folders}
	if remember {
		if err = SaveMicrosoft(identity, token); err != nil {
			result.Notice = err.Error()
		} else {
			result.Service, err = MicrosoftService(identity, token, true)
			if err != nil {
				return MicrosoftConnection{}, err
			}
		}
	}
	return result, nil
}
