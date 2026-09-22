package account

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/zalando/go-keyring"
	"poste/internal/mailbox"
)

type Config struct {
	Email      string `json:"email"`
	AccountKey string `json:"-"`
}

func dir() (string, error) { d, err := os.UserConfigDir(); return filepath.Join(d, "poste"), err }
func Load() (Config, error) {
	r, err := Accounts()
	if err != nil {
		return Config{}, err
	}
	if len(r.Accounts) == 0 {
		return Config{}, os.ErrNotExist
	}
	for _, a := range r.Accounts {
		if strings.EqualFold(a.Key(), r.Active) {
			return Config{Email: a.Email, AccountKey: a.Key()}, nil
		}
	}
	return Config{Email: r.Accounts[0].Email, AccountKey: r.Accounts[0].Key()}, nil
}
func Save(c Config, password string) error {
	r, err := Accounts()
	if err != nil {
		return err
	}
	found := false
	for _, a := range r.Accounts {
		if strings.EqualFold(a.Key(), c.Email) {
			c.Email = a.Email
			found = true
		}
	}
	if err := keyring.Set("poste", c.Email, password); err != nil {
		return errors.New("system keyring unavailable; connected for this session only")
	}
	if !found {
		r.Accounts = append(r.Accounts, Identity{Email: c.Email})
	}
	r.Active = c.Email
	return SaveAccounts(r)
}
func Password(email string) (string, error) { return keyring.Get("poste", email) }
func Forget() error {
	c, err := Load()
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return Remove(c.AccountKey)
}
func Remove(email string) error {
	r, err := Accounts()
	if err != nil {
		return err
	}
	for i, a := range r.Accounts {
		if strings.EqualFold(a.Key(), email) {
			if a.Provider == MicrosoftProvider {
				return withMicrosoftLock(a.Email, func() error {
					if err := keyring.Delete(microsoftKeyring, strings.ToLower(a.Email)); err != nil && !errors.Is(err, keyring.ErrNotFound) {
						return err
					}
					r.Accounts = append(r.Accounts[:i], r.Accounts[i+1:]...)
					return SaveAccounts(r)
				})
			}
			if err = keyring.Delete("poste", a.Email); err != nil && !errors.Is(err, keyring.ErrNotFound) {
				return err
			}
			r.Accounts = append(r.Accounts[:i], r.Accounts[i+1:]...)
			return SaveAccounts(r)
		}
	}
	return nil
}
func NormalizePassword(s string) string { return strings.Join(strings.Fields(s), "") }
func write(name string, data []byte) error {
	d, err := dir()
	if err != nil {
		return err
	}
	if err = os.MkdirAll(d, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(d, ".poste-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), filepath.Join(d, name)); err != nil {
		return err
	}
	directory, err := os.Open(d)
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}

type savedDraft struct {
	Email string        `json:"email"`
	Draft mailbox.Draft `json:"draft"`
}

func SaveDraft(email string, d mailbox.Draft) error {
	b, err := json.Marshal(savedDraft{email, d})
	if err != nil {
		return err
	}
	return write(draftName(email), b)
}
func LoadDraft(email string) (mailbox.Draft, error) {
	d, err := dir()
	if err != nil {
		return mailbox.Draft{}, err
	}
	b, err := os.ReadFile(filepath.Join(d, draftName(email)))
	if err != nil {
		return mailbox.Draft{}, err
	}
	var s savedDraft
	err = json.Unmarshal(b, &s)
	if err == nil && s.Email != email {
		err = errors.New("draft belongs to another account")
	}
	return s.Draft, err
}
func ClearDraft(email string) error {
	d, err := dir()
	if err != nil {
		return err
	}
	err = os.Remove(filepath.Join(d, draftName(email)))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func draftName(email string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(email)))
	return fmt.Sprintf("draft-%x.json", sum[:12])
}
