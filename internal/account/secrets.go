package account

import (
	"errors"
	"sync"
	"time"

	"github.com/zalando/go-keyring"
)

// keyringPatience is how long one keyring exchange may take. It leaves time to
// type the keyring password into an unlock prompt, and stays below the 40
// seconds another process waits for the Microsoft credential lock.
const keyringPatience = 30 * time.Second

var errKeyringUnanswered = errors.New("system keyring did not answer; unlock it, then retry")

// secretStore is the system keyring.
type secretStore interface {
	Get(service, user string) (string, error)
	Set(service, user, secret string) error
	Delete(service, user string) error
}

type systemKeyring struct{}

func (systemKeyring) Get(service, user string) (string, error) { return keyring.Get(service, user) }
func (systemKeyring) Set(service, user, secret string) error {
	return keyring.Set(service, user, secret)
}
func (systemKeyring) Delete(service, user string) error { return keyring.Delete(service, user) }

// keyringGate keeps a keyring that does not answer from blocking its caller.
// go-keyring answers a locked Secret Service collection by raising an unlock
// prompt and waiting for it without limit, and offers no way to give up. The
// background worker starts at login, where nobody answers that prompt, and
// its wait once held the Microsoft credential lock for fourteen hours.
//
// Exchanges run one at a time. One that outlasts patience is left running
// while its caller gets errKeyringUnanswered; until it returns, later calls
// fail at once instead of raising a prompt each.
type keyringGate struct {
	store    secretStore
	patience time.Duration
	turn     chan struct{} // holds a token while an exchange runs

	mu         sync.Mutex
	unanswered bool // an exchange outlived its caller and is still running
}

func boundedKeyring(store secretStore, patience time.Duration) *keyringGate {
	return &keyringGate{store: store, patience: patience, turn: make(chan struct{}, 1)}
}

var secrets = boundedKeyring(systemKeyring{}, keyringPatience)

func (k *keyringGate) exchange(run func(secretStore) (string, error)) (string, error) {
	k.mu.Lock()
	unanswered := k.unanswered
	k.mu.Unlock()
	if unanswered {
		return "", errKeyringUnanswered
	}
	turnTimer := time.NewTimer(k.patience)
	select {
	case k.turn <- struct{}{}:
		turnTimer.Stop()
	case <-turnTimer.C:
		return "", errKeyringUnanswered
	}
	callTimer := time.NewTimer(k.patience)
	defer callTimer.Stop()
	type answer struct {
		value string
		err   error
	}
	answered := make(chan answer, 1)
	returned := false // guarded by mu
	go func() {
		value, err := run(k.store)
		k.mu.Lock()
		returned, k.unanswered = true, false
		k.mu.Unlock()
		<-k.turn
		answered <- answer{value, err}
	}()
	select {
	case a := <-answered:
		return a.value, a.err
	case <-callTimer.C:
		k.mu.Lock()
		if !returned {
			k.unanswered = true
		}
		k.mu.Unlock()
		return "", errKeyringUnanswered
	}
}

func (k *keyringGate) Get(service, user string) (string, error) {
	return k.exchange(func(store secretStore) (string, error) { return store.Get(service, user) })
}

func (k *keyringGate) Set(service, user, secret string) error {
	_, err := k.exchange(func(store secretStore) (string, error) { return "", store.Set(service, user, secret) })
	return err
}

func (k *keyringGate) Delete(service, user string) error {
	_, err := k.exchange(func(store secretStore) (string, error) { return "", store.Delete(service, user) })
	return err
}
