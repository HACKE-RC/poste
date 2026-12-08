package account

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/hacke-rc/poste/internal/localfs"
	"github.com/hacke-rc/poste/internal/mailbox"

	"github.com/zalando/go-keyring"
)

// passwordKeyring stores IMAP passwords and smtpPasswordKeyring stores optional
// separate SMTP passwords for custom-server accounts, both keyed by address.
const (
	passwordKeyring     = "poste"
	smtpPasswordKeyring = "poste-smtp"
)

var errKeyringSessionOnly = errors.New("system keyring unavailable; connected for this session only")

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
	return SaveMail(Identity{Email: c.Email}, password)
}

// SaveMail remembers an account that signs in with a password: its provider
// and servers in the registry, and the password in the system keyring.
func SaveMail(identity Identity, password string) error {
	return SaveMailCredentials(identity, password, "")
}

// SaveMailCredentials remembers an IMAP/SMTP account and optionally stores a
// separate SMTP password in the system keyring when smtpPassword is non-empty.
func SaveMailCredentials(identity Identity, password, smtpPassword string) error {
	return withGoogleLock(identity.Email, func() error {
		return withFastmailLock(identity.Email, func() error {
			return saveMailCredentials(identity, password, smtpPassword)
		})
	})
}

func saveMailCredentials(identity Identity, password, smtpPassword string) error {
	identity.Auth, identity.ClientID, identity.RemoteID = "", "", ""
	if identity.Provider == GmailProvider {
		identity.Provider = "" // as Gmail accounts have always been saved
	}
	err := withRegistryLock(func() error {
		r, err := Accounts()
		if err != nil {
			return err
		}
		i := r.indexOf(identity.Email)
		if i >= 0 {
			old := r.Accounts[i]
			oldProvider := old.Provider
			if oldProvider == GmailProvider {
				oldProvider = ""
			}
			if oldProvider != identity.Provider {
				return errors.New("this address belongs to a different saved provider; remove that account before changing providers")
			}
			identity.Email = old.Email
		}
		if err := secrets.Set(passwordKeyring, identity.Email, password); err != nil {
			return errKeyringSessionOnly
		}
		if smtpPassword != "" {
			if err := secrets.Set(smtpPasswordKeyring, identity.Email, smtpPassword); err != nil {
				return errKeyringSessionOnly
			}
		} else {
			_ = secrets.Delete(smtpPasswordKeyring, identity.Email)
		}
		if i >= 0 {
			old := r.Accounts[i]
			identity.Name, identity.Signature = old.Name, old.Signature
			r.Accounts[i] = identity
		} else {
			r.Accounts = append(r.Accounts, identity)
		}
		r.Active = identity.Key()
		return SaveAccounts(r)
	})
	if err != nil {
		return err
	}
	// Switching back to an app password retires the OAuth grant. Refreshers
	// share this lock and check the saved authentication method before use.
	service := googleKeyring
	if identity.Provider == FastmailProvider {
		service = fastmailKeyring
	}
	if err := secrets.Delete(service, strings.ToLower(identity.Email)); err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return errors.New("could not remove obsolete OAuth credentials; unlock your keyring and retry")
	}
	return nil
}

func Password(email string) (string, error) {
	return secrets.Get(passwordKeyring, email)
}

// SMTPPassword returns the optional separate SMTP password stored for email,
// or "" when the account shares its IMAP password.
func SMTPPassword(email string) (string, error) {
	password, err := secrets.Get(smtpPasswordKeyring, email)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", nil
	}
	return password, err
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
			return withRegistryLock(func() error {
				current, err := Accounts()
				if err != nil {
					return err
				}
				i := current.indexOf(a.Key())
				if i < 0 {
					return nil
				}
				return forgetAccount(current, i, microsoftKeyring, strings.ToLower(current.Accounts[i].Email))
			})
		})
	}
	return withGoogleLock(a.Email, func() error {
		return withFastmailLock(a.Email, func() error {
			return withRegistryLock(func() error {
				current, err := Accounts()
				if err != nil {
					return err
				}
				if i := current.indexOf(a.Key()); i >= 0 && current.Accounts[i].Provider == FastmailProvider {
					return removeFastmailAccount(a.Key())
				}
				return removeGoogleAccount(a.Key())
			})
		})
	})
}

func forgetAccount(r Registry, i int, keyringService, user string) error {
	if err := secrets.Delete(keyringService, user); err != nil && !errors.Is(err, keyring.ErrNotFound) {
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
