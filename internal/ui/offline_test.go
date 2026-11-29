package ui

import (
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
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
	if _, err := account.QueueOperation(key, mailbox.Mutation{Kind: mailbox.MutationFlag, Folder: "INBOX", Message: message, Flag: mailbox.FlagSeen, Value: true}); err != nil {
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
	return []mailbox.Folder{{Name: "Inbox", Path: "INBOX", Role: mailbox.FolderInbox}}, nil
}

type blockingOperationProvider struct {
	lazyOperationProvider
	entered chan mailbox.Mutation
	release <-chan struct{}
}

func (p *blockingOperationProvider) Apply(change mailbox.Mutation) (mailbox.Receipt, error) {
	p.entered <- change
	<-p.release
	return p.lazyOperationProvider.Apply(change)
}

func TestOfflineMutationAcknowledgesLocalSaveBeforeProvider(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	key := "local-ack@example.test"
	release := make(chan struct{})
	provider := &blockingOperationProvider{
		lazyOperationProvider: lazyOperationProvider{key: key, unread: true},
		entered:               make(chan mailbox.Mutation, 1),
		release:               release,
	}
	var workers sync.WaitGroup
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(func() {
		unblock()
		workers.Wait()
	})
	done := make(chan tea.Msg, 1)
	run := func(cmd tea.Cmd) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			done <- cmd()
		}()
	}
	message := mailbox.Message{UID: 1, Validity: 2, Unread: true}
	model := Model{
		email: key, generation: 7, online: true, service: provider,
		folders:  []mailbox.Folder{{Path: "INBOX"}},
		messages: []mailbox.Message{message}, total: 1,
		letter: &mailbox.Letter{Message: message},
	}
	model.displayedKey = model.pageKey()
	queue := model.flag(mailbox.FlagSeen, true)
	if queue == nil || model.messages[0].Unread || model.letter.Unread || !model.savingMail() {
		t.Fatal("mark read did not update optimistically while saving locally")
	}
	run(queue)
	var local offlineMutationResult
	select {
	case msg := <-done:
		var ok bool
		local, ok = msg.(offlineMutationResult)
		if !ok {
			t.Fatalf("queue returned %T, want local acknowledgement", msg)
		}
	case <-provider.entered:
		t.Fatal("local save contacted the provider before acknowledging the journal")
	case <-time.After(2 * time.Second):
		t.Fatal("local save did not acknowledge the durable queue")
	}
	operations, err := account.LoadOperations(key)
	if err != nil || len(operations) != 1 || operations[0].State != account.OperationQueued || operations[0].Attempts != 0 || operations[0].Mutation.Flag != mailbox.FlagSeen || !operations[0].Mutation.Value {
		t.Fatalf("local acknowledgement did not persist the queued read: %#v %v", operations, err)
	}
	replay := model.acceptOfflineMutation(local)
	if replay == nil || model.savingMail() || model.failure || !strings.Contains(model.status, "queued") || strings.Contains(model.status, "synced") {
		t.Fatalf("local acknowledgement did not finish saving and schedule confirmation: %q", model.status)
	}
	select {
	case <-provider.entered:
		t.Fatal("accepting the local acknowledgement contacted the provider during Update")
	default:
	}
	run(replay)
	select {
	case change := <-provider.entered:
		if change.Folder != "INBOX" || change.Message.UID != message.UID || change.Flag != mailbox.FlagSeen || !change.Value {
			t.Fatalf("background replay sent the wrong read mutation: %#v", change)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("background replay did not contact the provider")
	}
	select {
	case <-done:
		t.Fatal("background replay completed before the provider responded")
	default:
	}
	// A stale page must remain read while the provider is still blocked.
	model.messages[0], model.letter.Message = message, message
	model.applyOfflineOperations()
	if model.messages[0].Unread || model.letter.Unread || model.savingMail() {
		t.Fatal("pending provider confirmation restored unread or local-save progress")
	}
	unblock()
	select {
	case msg := <-done:
		result, ok := msg.(offlineReplayResult)
		if !ok || result.err != nil || len(result.reports[key].Applied) != 1 {
			t.Fatalf("background replay did not confirm the queued read: %#v", msg)
		}
		model.acceptOfflineReplay(result)
	case <-time.After(2 * time.Second):
		t.Fatal("background replay did not finish after the provider responded")
	}
	if provider.unread || model.messages[0].Unread || model.letter.Unread || model.failure || !strings.Contains(model.status, "synced") {
		t.Fatalf("provider confirmation lost the read state: %q", model.status)
	}
}

func TestOfflineMutationDefersLazySourceAndReplaysOnlyTouchedAccount(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	key, other := "lazy-local@example.test", "unrelated@example.test"
	provider := &lazyOperationProvider{key: key, unread: true}
	otherProvider := &lazyOperationProvider{key: other, unread: true}
	opened := 0
	root := mailbox.NewUnified([]*mailbox.UnifiedSource{{Key: key, Open: func() (mailbox.Service, error) {
		opened++
		return &lazyOperationFolders{lazyOperationProvider: provider}, nil
	}}})
	message := mailbox.Message{UID: 1, Validity: 2, Unread: true}
	if _, err := account.QueueOperation(other, mailbox.Mutation{Kind: mailbox.MutationFlag, Folder: "INBOX", Message: message, Flag: mailbox.FlagSeen, Value: true}); err != nil {
		t.Fatal(err)
	}
	merged := mailbox.Message{UID: 99, Unread: true, Source: &mailbox.Source{Account: key, Folder: "INBOX", Message: message}}
	model := Model{
		email: allAccountsKey, online: true, service: root,
		folders: []mailbox.Folder{{Path: "inbox"}}, messages: []mailbox.Message{merged}, total: 1,
		// The selected source must replay even if it is absent from the identity list.
		identities:   []account.Identity{{Email: other}},
		accountViews: map[string]*Model{other: {email: other, online: true, service: otherProvider}},
	}
	local := model.flag(mailbox.FlagSeen, true)().(offlineMutationResult)
	if opened != 0 || !provider.unread || len(local.failures) != 0 {
		t.Fatalf("local queue connected the lazy provider: opened=%d result=%#v", opened, local)
	}
	replay := model.acceptOfflineMutation(local)
	if replay == nil || opened != 0 || model.messages[0].Unread || model.messages[0].Source.Message.Unread {
		t.Fatal("local acknowledgement did not project merged read without connecting")
	}
	result := replay().(offlineReplayResult)
	if result.err != nil || opened != 1 || provider.unread || !otherProvider.unread || len(result.reports[key].Applied) != 1 {
		t.Fatalf("replay did not stay scoped to the touched lazy account: %#v opened=%d", result, opened)
	}
	if _, ok := result.reports[other]; ok {
		t.Fatal("local acknowledgement replayed an unrelated account")
	}
}

func TestOfflineMutationWithoutServiceStaysDurablyQueued(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	message := mailbox.Message{UID: 1, Validity: 2, Unread: true}
	model := Model{
		email: "offline@example.test", folders: []mailbox.Folder{{Path: "INBOX"}},
		messages: []mailbox.Message{message}, total: 1,
		letter: &mailbox.Letter{Message: message},
	}
	result := model.flag(mailbox.FlagSeen, true)().(offlineMutationResult)
	if len(result.failures) != 0 || model.acceptOfflineMutation(result) != nil {
		t.Fatalf("offline save failed or scheduled a provider without a service: %#v", result)
	}
	operations, err := account.LoadOperations(model.email)
	if err != nil || len(operations) != 1 || operations[0].State != account.OperationQueued || operations[0].Attempts != 0 {
		t.Fatalf("offline read was not durably queued: %#v %v", operations, err)
	}
	if model.messages[0].Unread || model.letter.Unread || model.savingMail() || model.failure || !strings.Contains(model.status, "queued") {
		t.Fatalf("offline acknowledgement lost the local read: %q", model.status)
	}
}

func TestOfflineMutationQueueFailureRollsBackOnlyFailedSelection(t *testing.T) {
	for _, kind := range []mailbox.MutationKind{mailbox.MutationFlag, mailbox.MutationMove} {
		t.Run(string(kind), func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			t.Setenv("XDG_CACHE_HOME", t.TempDir())
			valid := mailbox.Message{UID: 1, Validity: 2, Unread: true}
			invalid := mailbox.Message{UID: 2, Unread: true}
			model := Model{
				email: "partial@example.test", folders: []mailbox.Folder{{Path: "INBOX"}},
				messages: []mailbox.Message{valid, invalid}, total: 2,
				batchSelection: map[uint32]bool{valid.UID: true, invalid.UID: true},
			}
			change := mailbox.Mutation{Kind: kind, Flag: mailbox.FlagSeen, Value: true, Destination: "Trash"}
			local := model.applyBatch(change)().(offlineMutationResult)
			if len(local.actions) != 1 || len(local.failures) != 1 {
				t.Fatalf("queue did not isolate the message with no UIDVALIDITY: %#v", local)
			}
			if model.acceptOfflineMutation(local) != nil || !model.failure || model.savingMail() {
				t.Fatalf("partial queue failure did not finish local saving: %q", model.status)
			}
			if kind == mailbox.MutationFlag {
				if model.messages[0].Unread || !model.messages[1].Unread || model.batchSelection[valid.UID] || !model.batchSelection[invalid.UID] {
					t.Fatal("queue failure did not restore only the failed read and retain its selection")
				}
			} else if len(model.messages) != 1 || model.messages[0].UID != invalid.UID || model.total != 1 || len(model.batchSelection) != 0 {
				t.Fatalf("queue failure did not restore only the failed move with its selection cleared: %#v", model.messages)
			}
		})
	}
}

func TestOfflineMutationReplaysAfterFolderChanges(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	key := "changed-folder@example.test"
	provider := &lazyOperationProvider{key: key, unread: true}
	message := mailbox.Message{UID: 1, Validity: 2, Unread: true}
	model := Model{
		email: key, online: true, service: provider,
		folders:  []mailbox.Folder{{Path: "INBOX"}, {Path: "Archive"}},
		messages: []mailbox.Message{message}, total: 1,
	}
	queue := model.flag(mailbox.FlagSeen, true)
	model.folder = 1
	model.messages = []mailbox.Message{message}
	model.batchSelection = map[uint32]bool{message.UID: true}
	local := queue().(offlineMutationResult)
	replay := model.acceptOfflineMutation(local)
	if replay == nil || model.savingMail() || !strings.Contains(model.status, "queued") {
		t.Fatalf("folder change dropped the queued operation's acknowledgement or replay: %q", model.status)
	}
	if !model.messages[0].Unread || !model.batchSelection[message.UID] {
		t.Fatal("late acknowledgement changed a different folder's message with the same UID")
	}
	result := replay().(offlineReplayResult)
	if result.err != nil || provider.unread || len(result.reports[key].Applied) != 1 {
		t.Fatalf("folder change prevented provider confirmation: %#v", result)
	}
}

func TestInactiveAccountAcknowledgementStillReplaysInItsScope(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	key := "inactive@example.test"
	provider := &lazyOperationProvider{key: key, unread: true}
	message := mailbox.Message{UID: 1, Validity: 2, Unread: true}
	saved := Model{
		email: key, generation: 11, online: true, service: provider,
		folders: []mailbox.Folder{{Path: "INBOX"}}, messages: []mailbox.Message{message}, total: 1,
	}
	saved.displayedKey = saved.pageKey()
	queue := saved.flag(mailbox.FlagSeen, true)
	app := App{Model{
		email: "active@example.test", generation: 12, status: "active account",
		folders: []mailbox.Folder{{Path: "INBOX"}}, messages: []mailbox.Message{message}, total: 1,
		accountViews: map[string]*Model{key: &saved},
	}}
	next, replay := app.Update(scopeCommand(saved.generation, queue)())
	app = next.(App)
	if replay == nil || saved.savingMail() || saved.messages[0].Unread || !strings.Contains(saved.status, "queued") || app.status != "active account" || !app.messages[0].Unread {
		t.Fatal("inactive local acknowledgement was lost or affected the active account")
	}
	result := replay()
	scoped, ok := result.(scopedMessage)
	if !ok || scoped.generation != saved.generation {
		t.Fatalf("inactive replay lost its response scope: %#v", result)
	}
	next, _ = app.Update(result)
	app = next.(App)
	if provider.unread || saved.failure || !strings.Contains(saved.status, "synced") || app.status != "active account" || !app.messages[0].Unread {
		t.Fatal("inactive provider confirmation was lost or affected the active account")
	}
}

func TestOfflineMutationOlderAcknowledgementPreservesLatestFlag(t *testing.T) {
	for _, confirm := range []bool{false, true} {
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		t.Setenv("XDG_CACHE_HOME", t.TempDir())
		message := mailbox.Message{UID: 1, Validity: 2, Unread: true}
		key := "rapid-flags@example.test"
		provider := &lazyOperationProvider{key: key, unread: true}
		model := Model{
			email: key, service: provider, online: confirm,
			folders:  []mailbox.Folder{{Path: "INBOX"}},
			messages: []mailbox.Message{message}, total: 1, letter: &mailbox.Letter{Message: message},
		}
		read := model.flag(mailbox.FlagSeen, true)().(offlineMutationResult)
		unread := model.flag(mailbox.FlagSeen, false)().(offlineMutationResult)
		replay := model.acceptOfflineMutation(unread)
		if confirm {
			result := replay().(offlineReplayResult)
			if result.err != nil || len(result.reports[key].Applied) != 2 || !provider.unread {
				t.Fatalf("newer unread intent was not confirmed: %#v", result)
			}
		}
		model.acceptOfflineMutation(read)
		if !model.messages[0].Unread || !model.letter.Unread || model.failure {
			t.Fatalf("an older local acknowledgement overwrote newer unread intent (confirmed=%v)", confirm)
		}
	}
}

func TestOfflineMutationAcknowledgementPreservesNewerUnsavedFlag(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	message := mailbox.Message{UID: 1, Validity: 2, Unread: true}
	model := Model{
		email: "unsaved-flag@example.test", folders: []mailbox.Folder{{Path: "INBOX"}},
		messages: []mailbox.Message{message}, total: 1, letter: &mailbox.Letter{Message: message},
	}
	read := model.flag(mailbox.FlagSeen, true)().(offlineMutationResult)
	unread := model.flag(mailbox.FlagSeen, false)
	model.acceptOfflineMutation(read)
	if !model.messages[0].Unread || !model.letter.Unread || !model.savingMail() {
		t.Fatal("an older durable read acknowledgement cleared the newer unsaved unread intent")
	}
	model.acceptOfflineMutation(unread().(offlineMutationResult))
	if !model.messages[0].Unread || !model.letter.Unread || model.savingMail() || model.failure {
		t.Fatal("newer unread acknowledgement did not finish local saving")
	}
}

func TestOfflineMutationFailurePreservesNewerUnsavedFlag(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	message := mailbox.Message{UID: 1, Unread: true}
	model := Model{
		email: "failed-flag@example.test", folders: []mailbox.Folder{{Path: "INBOX"}},
		messages: []mailbox.Message{message}, total: 1, letter: &mailbox.Letter{Message: message},
		batchSelection: map[uint32]bool{message.UID: true},
	}
	read := model.flag(`\Seen`, true)().(offlineMutationResult)
	if len(read.actions) != 0 || len(read.failures) != 1 {
		t.Fatalf("missing UIDVALIDITY did not reject the local save: %#v", read)
	}
	model.messages[0].Validity = 2
	model.letter.Validity = 2
	unread := model.flag(`\Seen`, false)
	if model.acceptOfflineMutation(read) != nil || !model.failure || !strings.Contains(model.status, "not queued") {
		t.Fatalf("failed local save did not report its rejection: %q", model.status)
	}
	if !model.messages[0].Unread || !model.letter.Unread || !model.savingMail() || !model.batchSelection[message.UID] {
		t.Fatal("an older failed save cleared the newer unsaved unread intent or selection")
	}
	result := unread().(offlineMutationResult)
	if len(result.actions) != 1 || len(result.failures) != 0 {
		t.Fatalf("newer unread intent was not saved: %#v", result)
	}
	model.acceptOfflineMutation(result)
	if !model.messages[0].Unread || !model.letter.Unread || model.savingMail() || model.failure || len(model.batchSelection) != 0 {
		t.Fatal("newer unread acknowledgement did not settle its intent and selection")
	}
}
