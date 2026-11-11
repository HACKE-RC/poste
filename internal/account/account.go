package account

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"poste/internal/localfs"
	"poste/internal/mailbox"

	"github.com/zalando/go-keyring"
)

// passwordKeyring stores Gmail app passwords by address.
const passwordKeyring = "poste"

type Config struct {
	Email      string `json:"email"`
	AccountKey string `json:"-"`
}

func Load() (Config, error) {
	r, err := Accounts()
	if err != nil {
		return Config{}, err
	}
	if len(r.Accounts) == 0 {
		return Config{}, os.ErrNotExist
	}
	active := r.Accounts[0]
	if i := r.indexOf(r.Active); i >= 0 {
		active = r.Accounts[i]
	}
	return Config{Email: active.Email, AccountKey: active.Key()}, nil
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
	if err := keyring.Set(passwordKeyring, c.Email, password); err != nil {
		return errors.New("system keyring unavailable; connected for this session only")
	}
	if !found {
		r.Accounts = append(r.Accounts, Identity{Email: c.Email})
	}
	r.Active = c.Email
	return SaveAccounts(r)
}

func Password(email string) (string, error) {
	return keyring.Get(passwordKeyring, email)
}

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
	i := r.indexOf(email)
	if i < 0 {
		return nil
	}
	a := r.Accounts[i]
	if a.Provider == MicrosoftProvider {
		return withMicrosoftLock(a.Email, func() error {
			return forgetAccount(r, i, microsoftKeyring, strings.ToLower(a.Email))
		})
	}
	return forgetAccount(r, i, passwordKeyring, a.Email)
}

func forgetAccount(r Registry, i int, keyringService, user string) error {
	if err := keyring.Delete(keyringService, user); err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return err
	}
	r.Accounts = append(r.Accounts[:i], r.Accounts[i+1:]...)
	return SaveAccounts(r)
}

func NormalizePassword(s string) string {
	return strings.Join(strings.Fields(s), "")
}

// savedDraft is the single-draft file from before per-draft records. It is
// only read now, to migrate a draft left by an older version.
type savedDraft struct {
	Email string        `json:"email"`
	Draft mailbox.Draft `json:"draft"`
}

func LoadDraft(email string) (mailbox.Draft, error) {
	var s savedDraft
	err := readJSON(legacyDraftFile(email), &s)
	if err == nil && s.Email != email {
		err = errors.New("draft belongs to another account")
	}
	return s.Draft, err
}

func ClearDraft(email string) error {
	d, err := localfs.ConfigDir()
	if err != nil {
		return err
	}
	err = os.Remove(filepath.Join(d, legacyDraftFile(email)))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
