package account

import (
	"github.com/zalando/go-keyring"
	"os"
	"path/filepath"
	"testing"
)

func TestRememberAndRemoveAccountsKeepOtherCredentials(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	keyring.MockInit()
	if err := Save(Config{Email: "one@gmail.com"}, "synthetic-one"); err != nil {
		t.Fatal(err)
	}
	if err := Save(Config{Email: "two@gmail.com"}, "synthetic-two"); err != nil {
		t.Fatal(err)
	}
	if err := Remove("two@gmail.com"); err != nil {
		t.Fatal(err)
	}
	c, err := Load()
	if err != nil || c.Email != "one@gmail.com" {
		t.Fatal("removing account lost remaining login")
	}
	if p, err := Password("one@gmail.com"); err != nil || p != "synthetic-one" {
		t.Fatal("remaining keyring entry lost")
	}
	if _, err := Password("two@gmail.com"); err != keyring.ErrNotFound {
		t.Fatal("removed account credential retained")
	}
}

func TestRegistryMigratesAndPreservesIdentities(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	if err := write("account.json", []byte(`{"email":"first@gmail.com"}`)); err != nil {
		t.Fatal(err)
	}
	r, err := Accounts()
	if err != nil || len(r.Accounts) != 1 || r.Active != "first@gmail.com" {
		t.Fatalf("migration: %+v %v", r, err)
	}
	r.Accounts = append(r.Accounts, Identity{Email: "work@gmail.com", Name: "Work"})
	r.Default = "first@gmail.com"
	if err := SaveAccounts(r); err != nil {
		t.Fatal(err)
	}
	if err := Activate("WORK@gmail.com"); err != nil {
		t.Fatal(err)
	}
	c, err := Load()
	if err != nil || c.Email != "work@gmail.com" {
		t.Fatal("active account not restored")
	}
	if err := UpdateIdentity(Identity{Email: "work@gmail.com", Name: "Studio", Signature: "Thanks"}); err != nil {
		t.Fatal(err)
	}
	r, err = Accounts()
	if err != nil || r.Accounts[1].Name != "Studio" || r.Default != "first@gmail.com" {
		t.Fatal("identity changes lost registry state")
	}
	info, err := os.Stat(filepath.Join(root, "poste", "accounts.json"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("registry permissions")
	}
	r.Accounts = nil
	if err := SaveAccounts(r); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(); !os.IsNotExist(err) {
		t.Fatal("removed registry fell back to legacy login")
	}
}
