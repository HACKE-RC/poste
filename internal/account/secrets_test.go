package account

import (
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/gofrs/flock"
	"github.com/hacke-rc/poste/internal/localfs"
	"github.com/hacke-rc/poste/internal/mailbox"
	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"
)

// promptingKeyring is a locked keyring: every request raises an unlock prompt
// and waits for its answer, as the Secret Service does.
type promptingKeyring struct {
	mu       sync.Mutex
	prompts  int
	values   map[string]string
	unlocked chan struct{}
	unlock   sync.Once
}

func (k *promptingKeyring) answer() { k.unlock.Do(func() { close(k.unlocked) }) }

func (k *promptingKeyring) prompt() {
	k.mu.Lock()
	k.prompts++
	k.mu.Unlock()
	<-k.unlocked
}

func (k *promptingKeyring) raised() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.prompts
}

func (k *promptingKeyring) Get(service, user string) (string, error) {
	k.prompt()
	k.mu.Lock()
	defer k.mu.Unlock()
	value, ok := k.values[service+"\x00"+user]
	if !ok {
		return "", keyring.ErrNotFound
	}
	return value, nil
}

func (k *promptingKeyring) Set(service, user, secret string) error {
	k.prompt()
	k.mu.Lock()
	defer k.mu.Unlock()
	k.values[service+"\x00"+user] = secret
	return nil
}

func (k *promptingKeyring) Delete(service, user string) error {
	k.prompt()
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.values, service+"\x00"+user)
	return nil
}

func useKeyring(t *testing.T, store secretStore, patience time.Duration) {
	t.Helper()
	previous := secrets
	secrets = boundedKeyring(store, patience)
	t.Cleanup(func() { secrets = previous })
}

// The background worker starts at login, before anyone unlocks the keyring.
// Nobody answers the prompt it raises; it once waited fourteen hours on one
// while holding the Microsoft credential lock, which shut the TUI out.
func TestUnansweredKeyringPromptDoesNotHoldCredentialLock(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	keyring.MockInit()
	outlook := Identity{Email: "person@example.com", Provider: MicrosoftProvider, ClientID: "client"}
	if err := SaveMicrosoft(outlook, &oauth2.Token{AccessToken: "access"}); err != nil {
		t.Fatal(err)
	}
	if err := Save(Config{Email: "other@example.com"}, "app-password"); err != nil {
		t.Fatal(err)
	}
	token, err := keyring.Get(microsoftKeyring, outlook.Email)
	if err != nil {
		t.Fatal(err)
	}
	locked := &promptingKeyring{unlocked: make(chan struct{}), values: map[string]string{
		microsoftKeyring + "\x00" + outlook.Email: token,
		passwordKeyring + "\x00other@example.com": "app-password",
	}}
	t.Cleanup(locked.answer)
	useKeyring(t, locked, 50*time.Millisecond)

	open := func(key string) error {
		opened := make(chan error, 1)
		go func() {
			_, err := OpenService(key)
			opened <- err
		}()
		select {
		case err := <-opened:
			return err
		case <-time.After(5 * time.Second):
			t.Fatalf("opening %s waited on the unanswered keyring prompt", key)
			return nil
		}
	}
	// The worker retries each account; none of that may raise another prompt.
	for _, key := range []string{outlook.Key(), "other@example.com", outlook.Key()} {
		if err := open(key); !errors.Is(err, mailbox.ErrAuthentication) {
			t.Fatalf("%s opened against a locked keyring: %v", key, err)
		}
	}
	if raised := locked.raised(); raised != 1 {
		t.Fatalf("retries raised %d unlock prompts", raised)
	}
	directory, err := localfs.ConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	other := flock.New(filepath.Join(directory, microsoftFile(outlook.Email, "lock")))
	if free, err := other.TryLock(); err != nil || !free {
		t.Fatalf("credential lock is still held for the unanswered prompt: %v", err)
	}
	if err := other.Unlock(); err != nil {
		t.Fatal(err)
	}

	locked.answer()
	deadline := time.Now().Add(5 * time.Second)
	for err = open(outlook.Key()); err != nil; err = open(outlook.Key()) {
		if time.Now().After(deadline) {
			t.Fatalf("account stayed closed after the keyring was unlocked: %v", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if service, err := OpenService("other@example.com"); err != nil || service.(*mailbox.Gmail).Password != "app-password" {
		t.Fatalf("Gmail account did not open after the keyring was unlocked: %v", err)
	}
}
