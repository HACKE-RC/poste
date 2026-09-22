package ui

import (
	"testing"

	"poste/internal/account"
	"poste/internal/mailbox"
)

type lazyOperationProvider struct {
	mailbox.Offline
	key    string
	unread bool
}

func (p *lazyOperationProvider) OperationAccountKey() string { return p.key }
func (p *lazyOperationProvider) Apply(change mailbox.Mutation) (mailbox.Receipt, error) {
	p.unread = !change.Value
	return mailbox.Receipt{Mutation: change}, nil
}
func (p *lazyOperationProvider) Undo(mailbox.Receipt) error { return mailbox.ErrUndoUnavailable }

func TestMergedReplayResolvesLazySourceOnlyInsideCommand(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	key := "lazy@example.test"
	provider := &lazyOperationProvider{key: key, unread: true}
	opened := 0
	root := mailbox.NewUnified([]*mailbox.UnifiedSource{{Key: key, Open: func() (mailbox.Service, error) {
		opened++
		return &lazyOperationFolders{lazyOperationProvider: provider}, nil
	}}})
	message := mailbox.Message{UID: 1, Validity: 2, GmailID: "3", Unread: true}
	if _, err := account.QueueOperation(key, mailbox.Mutation{Kind: "flag", Folder: "INBOX", Message: message, Flag: `\Seen`, Value: true}); err != nil {
		t.Fatal(err)
	}
	model := Model{email: allAccountsKey, online: true, service: root, identities: []account.Identity{{Email: key}}}
	command := model.replayOfflineOperations()
	if command == nil || opened != 0 {
		t.Fatal("lazy operation target connected during Update or was omitted")
	}
	result := command().(offlineReplayResult)
	if result.err != nil || provider.unread || opened != 1 || len(result.reports[key].Applied) != 1 {
		t.Fatalf("merged lazy pending operation was not replayed: %#v opened=%d unread=%v", result, opened, provider.unread)
	}
}

type lazyOperationFolders struct{ *lazyOperationProvider }

func (p *lazyOperationFolders) Folders() ([]mailbox.Folder, error) {
	return []mailbox.Folder{{Name: "Inbox", Path: "INBOX", Role: "inbox"}}, nil
}
