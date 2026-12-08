package account

import (
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/hacke-rc/poste/internal/mailbox"
	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"
)

func TestAuthContextSharesHTTPClient(t *testing.T) {
	first := authContext(context.Background()).Value(oauth2.HTTPClient).(*http.Client)
	second := authContext(context.Background()).Value(oauth2.HTTPClient).(*http.Client)
	if first == nil || first != second {
		t.Fatalf("authContext returned different HTTP clients: %p vs %p", first, second)
	}
	if first.Timeout != 30*time.Second {
		t.Fatalf("Timeout = %s, want 30s", first.Timeout)
	}
	transport, ok := first.Transport.(*http.Transport)
	if !ok || transport.TLSClientConfig == nil || transport.TLSClientConfig.MinVersion != tls.VersionTLS12 {
		t.Fatalf("unexpected transport TLS config: %#v", first.Transport)
	}
	if err := first.CheckRedirect(nil, nil); !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("CheckRedirect = %v, want ErrUseLastResponse", err)
	}
}

func TestSaveMailCredentialsDoesNotClobberDifferentProvider(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	keyring.MockInit()

	const email = "person@example.com"
	gmail := Identity{Email: email, Auth: GoogleAuth, ClientID: "client-id", RemoteID: "remote-id"}
	token := &oauth2.Token{AccessToken: "access", RefreshToken: "refresh", Expiry: time.Now().Add(time.Hour)}
	if err := SaveGoogle(gmail, token); err != nil {
		t.Fatal(err)
	}

	custom := Identity{Email: email, Provider: CustomProvider, IMAPHost: "imap.example.com", SMTPHost: "smtp.example.com"}
	if err := SaveMail(custom, "custom-password"); err == nil {
		t.Fatal("SaveMail overwrote a Gmail OAuth account with a custom provider")
	}

	got := IdentityFor(email)
	if got.Provider != "" || got.Auth != GoogleAuth || got.RemoteID != "remote-id" {
		t.Fatalf("Gmail OAuth account was modified: %+v", got)
	}
}

type failingSMTPKeyring struct {
	imapPassword string
	smtpErr      error
}

func (k failingSMTPKeyring) Get(service, user string) (string, error) {
	switch service {
	case passwordKeyring:
		return k.imapPassword, nil
	case smtpPasswordKeyring:
		return "", k.smtpErr
	default:
		return "", keyring.ErrNotFound
	}
}

func (k failingSMTPKeyring) Set(string, string, string) error { return errors.New("unavailable") }
func (k failingSMTPKeyring) Delete(string, string) error      { return nil }

func TestOpenServiceReturnsCustomSMTPPasswordError(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	keyring.MockInit()

	custom := Identity{
		Email:    "person@example.com",
		Provider: CustomProvider,
		IMAPHost: "imap.example.com",
		IMAPPort: 993,
		SMTPHost: "smtp.example.com",
		SMTPPort: 465,
	}
	if err := SaveMailCredentials(custom, "imap-pass", "smtp-pass"); err != nil {
		t.Fatal(err)
	}

	smtpErr := errors.New("keyring locked")
	useKeyring(t, failingSMTPKeyring{imapPassword: "imap-pass", smtpErr: smtpErr}, time.Second)

	if _, err := OpenService(custom.Email); !errors.Is(err, mailbox.ErrAuthentication) || !errors.Is(err, smtpErr) {
		t.Fatalf("OpenService err = %v, want wrapped ErrAuthentication and %v", err, smtpErr)
	}
}

func TestSaveMicrosoftReturnsSessionOnlySentinel(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	useKeyring(t, failingSMTPKeyring{smtpErr: errors.New("unavailable")}, time.Second)

	outlook := Identity{Email: "person@example.com", Provider: MicrosoftProvider, ClientID: "client", RemoteID: "remote"}
	if err := SaveMicrosoft(outlook, &oauth2.Token{AccessToken: "access"}); !errors.Is(err, errKeyringSessionOnly) {
		t.Fatalf("SaveMicrosoft err = %v, want errKeyringSessionOnly", err)
	}
}

func TestRemoveMicrosoftRereadsRegistryUnderLock(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	keyring.MockInit()

	ms := Identity{Email: "ms@example.com", Provider: MicrosoftProvider, ClientID: "client", RemoteID: "remote"}
	if err := SaveMicrosoft(ms, &oauth2.Token{AccessToken: "access"}); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	var removeErr, saveErr error
	go func() {
		defer wg.Done()
		removeErr = Remove(ms.Key())
	}()
	go func() {
		defer wg.Done()
		saveErr = SaveMail(Identity{Email: "other@example.com"}, "secret")
	}()
	wg.Wait()
	if removeErr != nil || saveErr != nil {
		t.Fatalf("concurrent remove=%v save=%v", removeErr, saveErr)
	}
	registry, err := Accounts()
	if err != nil {
		t.Fatal(err)
	}
	if registry.indexOf(ms.Key()) >= 0 {
		t.Fatal("Microsoft account remained after Remove")
	}
	if registry.indexOf("other@example.com") < 0 {
		t.Fatal("concurrently saved account was lost during Microsoft Remove")
	}
}

func TestSaveStaleDiscardedDraftDoesNotCreateConflictCopy(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	const email = "person@example.com"
	id := NewDraftID()
	record := DraftRecord{
		ID:               id,
		Email:            email,
		State:            DraftStateDraft,
		Remote:           mailbox.DraftRef{Provider: "gmail", ID: "remote-1", Key: "key-1"},
		RemoteGeneration: 2,
		SyncState:        DraftSyncSynced,
		Draft:            mailbox.Draft{To: "a@example.com", Subject: "v2", Body: "remote body"},
	}
	if err := saveDraftRecord(record); err != nil {
		t.Fatal(err)
	}
	if err := DeleteDraftRecord(email, id); err != nil {
		t.Fatal(err)
	}

	stale := record
	stale.Draft.Body = "local stale edit"
	if err := SaveComposedDraftRecord(stale, 0); err == nil {
		t.Fatal("saving a discarded draft succeeded")
	}
	records, err := DraftRecords(email)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].ID != id || records[0].State != DraftStateDeleted {
		t.Fatalf("discarded draft save left unexpected records: %+v", records)
	}
}

func TestKeepDraftAsCopyResetsRemoteGeneration(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	const email = "person@example.com"
	id := NewDraftID()
	record := DraftRecord{
		ID:               id,
		Email:            email,
		State:            DraftStateDraft,
		Remote:           mailbox.DraftRef{Provider: "gmail", ID: "remote-1", Key: "key-1"},
		RemoteGeneration: 3,
		SyncState:        DraftSyncConflict,
		Draft:            mailbox.Draft{To: "a@example.com", Subject: "conflict", Body: "my version"},
	}
	if err := saveDraftRecord(record); err != nil {
		t.Fatal(err)
	}
	if err := KeepDraftAsCopy(email, id); err != nil {
		t.Fatal(err)
	}
	got, err := LoadDraftRecord(email, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.RemoteGeneration != 0 {
		t.Fatalf("RemoteGeneration = %d, want 0", got.RemoteGeneration)
	}
	got.Draft.Body = "my version edited"
	got.State = DraftStateQueued
	if err := SaveComposedDraftRecord(got, 0); err != nil {
		t.Fatalf("SaveComposedDraftRecord after KeepDraftAsCopy failed: %v", err)
	}
}

func TestRemoveDurableMissingConfigDirReturnsNil(t *testing.T) {
	missingRoot := filepath.Join(t.TempDir(), "does-not-exist")
	t.Setenv("XDG_CONFIG_HOME", missingRoot)
	if err := removeDurable("missing.json"); err != nil {
		t.Fatalf("removeDurable on missing config dir returned %v", err)
	}
	if _, err := os.Stat(missingRoot); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("removeDurable created config dir: %v", err)
	}
}

func TestUndoAndResolveInvalidateUnreadCounts(t *testing.T) {
	key, change, provider := operationFixture(t)
	store, err := mailbox.OpenStore(key)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Cancel unsent operation invalidates unread counts.
	op, err := QueueOperation(key, change)
	if err != nil {
		t.Fatal(err)
	}
	store.SaveUnreadCounts(map[string]uint32{"INBOX": 5})
	if err := UndoOperation(key, op.ID, provider); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.UnreadCounts(); err == nil {
		t.Fatal("canceling unsent operation did not invalidate unread counts")
	}

	// 2. Undo applied operation invalidates unread counts.
	op2, err := QueueOperation(key, change)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReplayOperations(key, provider); err != nil {
		t.Fatal(err)
	}
	store.SaveUnreadCounts(map[string]uint32{"INBOX": 4})
	if err := UndoOperation(key, op2.ID, provider); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.UnreadCounts(); err == nil {
		t.Fatal("undoing applied operation did not invalidate unread counts")
	}

	// 3. ResolveOperationReview invalidates unread counts.
	move := change
	move.Kind, move.Flag, move.Destination = mailbox.MutationMove, "", "Archive"
	provider.fail = errors.New("network interrupted")
	op3, err := QueueOperation(key, move)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReplayOperations(key, provider); err != nil {
		t.Fatal(err)
	}
	store.SaveUnreadCounts(map[string]uint32{"INBOX": 3})
	if err := ResolveOperationReview(key, op3.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.UnreadCounts(); err == nil {
		t.Fatal("ResolveOperationReview did not invalidate unread counts")
	}
}
