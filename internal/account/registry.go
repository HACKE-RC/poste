package account

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type Identity struct {
	Provider  string `json:"provider,omitempty"`
	ClientID  string `json:"client_id,omitempty"`
	Tenant    string `json:"tenant,omitempty"`
	RemoteID  string `json:"remote_id,omitempty"`
	Email     string `json:"email"`
	Name      string `json:"name,omitempty"`
	Signature string `json:"signature,omitempty"`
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
	return "Gmail"
}

func findIdentity(r Registry, key string) (Identity, bool) {
	for _, a := range r.Accounts {
		if strings.EqualFold(a.Key(), key) {
			return a, true
		}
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

func Accounts() (Registry, error) {
	d, err := dir()
	if err != nil {
		return Registry{}, err
	}
	b, err := os.ReadFile(filepath.Join(d, "accounts.json"))
	if os.IsNotExist(err) {
		// Read-only migration until the first successful registry write. The old
		// keyring entry remains valid and no password needs to be entered again.
		b, err = os.ReadFile(filepath.Join(d, "account.json"))
		if os.IsNotExist(err) {
			return Registry{}, nil
		}
		if err != nil {
			return Registry{}, err
		}
		var c Config
		if err = json.Unmarshal(b, &c); err != nil {
			return Registry{}, err
		}
		if c.Email == "" {
			return Registry{}, nil
		}
		return Registry{Accounts: []Identity{{Email: c.Email}}, Active: c.Email}, nil
	}
	if err != nil {
		return Registry{}, err
	}
	var r Registry
	err = json.Unmarshal(b, &r)
	if a, ok := findIdentity(r, r.Active); ok {
		r.Active = a.Key()
	}
	if a, ok := findIdentity(r, r.Default); ok {
		r.Default = a.Key()
	}
	return r, err
}
func SaveAccounts(r Registry) error {
	if a, ok := findIdentity(r, r.Active); ok {
		r.Active = a.Key()
	}
	if a, ok := findIdentity(r, r.Default); ok {
		r.Default = a.Key()
	}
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
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return write("accounts.json", b)
}
func Activate(email string) error {
	r, err := Accounts()
	if err != nil {
		return err
	}
	for _, a := range r.Accounts {
		if strings.EqualFold(a.Key(), email) {
			r.Active = a.Key()
			return SaveAccounts(r)
		}
	}
	return fmt.Errorf("account is not saved")
}
func UpdateIdentity(identity Identity) error {
	r, err := Accounts()
	if err != nil {
		return err
	}
	for i, a := range r.Accounts {
		if strings.EqualFold(a.Key(), identity.Key()) {
			identity.Email = a.Email
			r.Accounts[i] = identity
			return SaveAccounts(r)
		}
	}
	return fmt.Errorf("account is not saved")
}
