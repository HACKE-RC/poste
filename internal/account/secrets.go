package account

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zalando/go-keyring"
)

const (
	// keyringChunkSize stays well below macOS Keychain's 4096-byte attribute limit
	// (go-keyring rejects raw secrets larger than ~2980 bytes with ErrSetDataTooBig).
	keyringChunkSize   = 2000
	keyringChunkPrefix = "poste-chunks:"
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

// chunkedKeyring transparently splits secrets larger than keyringChunkSize into
// numbered entries so large OAuth tokens fit under macOS Keychain's size limit.
type chunkedKeyring struct {
	store secretStore
}

func chunkKey(user string, index int) string {
	return fmt.Sprintf("%s#%d", user, index)
}

func parseChunkCount(value string) (int, bool) {
	rest, ok := strings.CutPrefix(value, keyringChunkPrefix)
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(rest)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

func (c chunkedKeyring) Get(service, user string) (string, error) {
	value, err := c.store.Get(service, user)
	if err != nil {
		return "", err
	}
	count, ok := parseChunkCount(value)
	if !ok {
		return value, nil
	}
	var b strings.Builder
	for i := 0; i < count; i++ {
		chunk, err := c.store.Get(service, chunkKey(user, i))
		if err != nil {
			if errors.Is(err, keyring.ErrNotFound) {
				return "", keyring.ErrNotFound
			}
			return "", err
		}
		b.WriteString(chunk)
	}
	return b.String(), nil
}

func (c chunkedKeyring) Set(service, user, secret string) error {
	prevChunks := 0
	if prev, err := c.store.Get(service, user); err == nil {
		if n, ok := parseChunkCount(prev); ok {
			prevChunks = n
		}
	}
	if len(secret) <= keyringChunkSize {
		if err := c.store.Set(service, user, secret); err != nil {
			return err
		}
		for i := 0; i < prevChunks; i++ {
			_ = c.store.Delete(service, chunkKey(user, i))
		}
		return nil
	}
	count := (len(secret) + keyringChunkSize - 1) / keyringChunkSize
	for i := 0; i < count; i++ {
		start := i * keyringChunkSize
		end := min(start+keyringChunkSize, len(secret))
		if err := c.store.Set(service, chunkKey(user, i), secret[start:end]); err != nil {
			return err
		}
	}
	header := fmt.Sprintf("%s%d", keyringChunkPrefix, count)
	if err := c.store.Set(service, user, header); err != nil {
		return err
	}
	for i := count; i < prevChunks; i++ {
		_ = c.store.Delete(service, chunkKey(user, i))
	}
	return nil
}

func (c chunkedKeyring) Delete(service, user string) error {
	if prev, err := c.store.Get(service, user); err == nil {
		if count, ok := parseChunkCount(prev); ok {
			for i := 0; i < count; i++ {
				if delErr := c.store.Delete(service, chunkKey(user, i)); delErr != nil && !errors.Is(delErr, keyring.ErrNotFound) {
					return delErr
				}
			}
		}
	}
	return c.store.Delete(service, user)
}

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
	return &keyringGate{store: chunkedKeyring{store: store}, patience: patience, turn: make(chan struct{}, 1)}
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
