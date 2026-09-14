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
	Email string `json:"email"`
}

func dir() (string, error) { d, err := os.UserConfigDir(); return filepath.Join(d, "poste"), err }
func Load() (Config, error) {
	d, err := dir()
	if err != nil {
		return Config{}, err
	}
	b, err := os.ReadFile(filepath.Join(d, "account.json"))
	if err != nil {
		return Config{}, err
	}
	var c Config
	err = json.Unmarshal(b, &c)
	return c, err
}
func Save(c Config, password string) error {
	if err := keyring.Set("poste", c.Email, password); err != nil {
		return errors.New("system keyring unavailable; connected for this session only")
	}
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return write("account.json", data)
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
	if err = keyring.Delete("poste", c.Email); err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return err
	}
	d, err := dir()
	if err != nil {
		return err
	}
	return os.Remove(filepath.Join(d, "account.json"))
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
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(d, name))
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
