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
	return r, err
}
func SaveAccounts(r Registry) error {
	seen := map[string]bool{}
	for _, a := range r.Accounts {
		key := strings.ToLower(a.Email)
		if key == "" || seen[key] {
			return fmt.Errorf("duplicate or empty account")
		}
		seen[key] = true
	}
	if len(r.Accounts) == 0 {
		r.Active, r.Default = "", ""
	} else if !seen[strings.ToLower(r.Active)] {
		r.Active = r.Accounts[0].Email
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
		if strings.EqualFold(a.Email, email) {
			r.Active = a.Email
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
		if strings.EqualFold(a.Email, identity.Email) {
			identity.Email = a.Email
			r.Accounts[i] = identity
			return SaveAccounts(r)
		}
	}
	return fmt.Errorf("account is not saved")
}
