package account

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

type Identity struct {
	Provider string `json:"provider,omitempty"`
	Auth     string `json:"auth,omitempty"` // OAuth provider; empty for password accounts
	ClientID string `json:"client_id,omitempty"`
	Tenant   string `json:"tenant,omitempty"`
	RemoteID string `json:"remote_id,omitempty"`
	// The servers and optional separate logins of an account on CustomProvider;
	// presets know their own. Empty usernames default to Email / IMAPUser.
	IMAPHost     string `json:"imap_host,omitempty"`
	IMAPPort     int    `json:"imap_port,omitempty"`
	IMAPSecurity string `json:"imap_security,omitempty"`
	IMAPUser     string `json:"imap_user,omitempty"`
	SMTPHost     string `json:"smtp_host,omitempty"`
	SMTPPort     int    `json:"smtp_port,omitempty"`
	SMTPSecurity string `json:"smtp_security,omitempty"`
	SMTPUser     string `json:"smtp_user,omitempty"`
	Email        string `json:"email"`
	Name         string `json:"name,omitempty"`
	Signature    string `json:"signature,omitempty"`
}

func (a Identity) Label() string {
	if a.Name != "" {
		return a.Name
	}
	return a.Email
}

// Key separates account storage and routing from the address used for sending.
// Gmail keeps its existing keys so caches, drafts and saved settings still work.
func (a Identity) Key() string {
	if a.Provider == MicrosoftProvider {
		return "microsoft:" + strings.ToLower(a.Email)
	}
	return a.Email
}

func (a Identity) ProviderLabel() string {
	if a.Provider == MicrosoftProvider {
		return "Outlook"
	}
	switch a.Provider {
	case "", GmailProvider:
		return "Gmail"
	case CustomProvider:
		return "IMAP"
	}
	if p, ok := MailProviderFor(a.Provider); ok {
		return p.Server.Name
	}
	return "Mail"
}

func findIdentity(r Registry, key string) (Identity, bool) {
	if i := r.indexOf(key); i >= 0 {
		return r.Accounts[i], true
	}
	// Read older Microsoft registry entries whose active/default value was the
	// bare address. A matching Gmail key always takes precedence above.
	for _, a := range r.Accounts {
		if strings.EqualFold(a.Email, key) {
			return a, true
		}
	}
	return Identity{Email: key}, false
}

type Registry struct {
	Accounts []Identity `json:"accounts"`
	Active   string     `json:"active"`
	Default  string     `json:"default,omitempty"`
}

// indexOf returns the position of the account stored under key, or -1.
func (r Registry) indexOf(key string) int {
	for i, a := range r.Accounts {
		if strings.EqualFold(a.Key(), key) {
			return i
		}
	}
	return -1
}

// canonicalSelection rewrites Active and Default to the storage key of the
// account they name, including older values recorded as a bare address.
func (r *Registry) canonicalSelection() {
	if a, ok := findIdentity(*r, r.Active); ok {
		r.Active = a.Key()
	}
	if a, ok := findIdentity(*r, r.Default); ok {
		r.Default = a.Key()
	}
}

func Accounts() (Registry, error) {
	var r Registry
	err := readJSON(registryFile, &r)
	if errors.Is(err, os.ErrNotExist) {
		return legacyRegistry()
	}
	// On a decode error the partly decoded registry is returned with it.
	r.canonicalSelection()
	return r, err
}

// legacyRegistry is a read-only migration until the first successful registry
// write. The old keyring entry remains valid and no password needs to be
// entered again.
func legacyRegistry() (Registry, error) {
	var c Config
	if err := readJSON(legacyAccountFile, &c); err != nil && !errors.Is(err, os.ErrNotExist) {
		return Registry{}, err
	}
	if c.Email == "" {
		return Registry{}, nil
	}
	return Registry{Accounts: []Identity{{Email: c.Email}}, Active: c.Email}, nil
}

func SaveAccounts(r Registry) error {
	r.canonicalSelection()
	seen := map[string]bool{}
	for _, a := range r.Accounts {
		key := strings.ToLower(a.Key())
		if a.Email == "" || seen[key] {
			return fmt.Errorf("duplicate or empty account")
		}
		seen[key] = true
	}
	if len(r.Accounts) == 0 {
		r.Active, r.Default = "", ""
	} else if !seen[strings.ToLower(r.Active)] {
		r.Active = r.Accounts[0].Key()
	}
	if r.Default != "" && !seen[strings.ToLower(r.Default)] {
		r.Default = ""
	}
	return writeJSON(registryFile, r)
}

var errRegistryBusy = errors.New("account registry is busy; retry shortly")

// withRegistryLock serializes read-modify-write updates to accounts.json.
// Callers that also hold per-account credential locks must acquire those first.
func withRegistryLock(fn func() error) error {
	return withAccountLock("accounts.lock", errRegistryBusy, fn)
}

func Activate(email string) error {
	return withRegistryLock(func() error {
		r, err := Accounts()
		if err != nil {
			return err
		}
		i := r.indexOf(email)
		if i < 0 {
			return fmt.Errorf("account is not saved")
		}
		r.Active = r.Accounts[i].Key()
		return SaveAccounts(r)
	})
}

func UpdateIdentity(identity Identity) error {
	return withRegistryLock(func() error {
		r, err := Accounts()
		if err != nil {
			return err
		}
		i := r.indexOf(identity.Key())
		if i < 0 {
			return fmt.Errorf("account is not saved")
		}
		identity.Email = r.Accounts[i].Email
		r.Accounts[i] = identity
		return SaveAccounts(r)
	})
}
