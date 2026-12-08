package account

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hacke-rc/poste/internal/mailbox"
)

type operationProvider struct {
	mailbox.Offline
	key         string
	mu          sync.Mutex
	calls       int
	current     mailbox.Message
	fail        error
	undoFail    error
	destination string
	confirmed   bool
}

func (p *operationProvider) OperationAccountKey() string { return p.key }
func (p *operationProvider) Apply(change mailbox.Mutation) (mailbox.Receipt, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	if !mailbox.SameNativeMessage(change.Folder, change.Message, change.Folder, p.current) {
		return mailbox.Receipt{}, mailbox.ErrMailboxChanged
	}
	if p.fail != nil {
		return mailbox.Receipt{}, p.fail
	}
	before := mailbox.MailState{Folder: change.Folder, Message: p.current}
	if change.Kind == mailbox.MutationFlag && change.Flag == mailbox.FlagSeen {
		p.current.Unread = !change.Value
	}
	if change.Kind == mailbox.MutationMove {
		p.destination = change.Destination
	}
	return mailbox.Receipt{Mutation: change, Before: before, After: mailbox.MailState{Folder: change.Destination, Message: p.current}, Undoable: true}, nil
}
func (p *operationProvider) Undo(receipt mailbox.Receipt) error {
	if p.undoFail != nil {
		return p.undoFail
	}
	p.current.Unread = receipt.Before.Message.Unread
	p.current.Starred = receipt.Before.Message.Starred
	return nil
}
func (p *operationProvider) ReconcileMutation(change mailbox.Mutation) (mailbox.Receipt, error) {
	if !p.confirmed {
		return mailbox.Receipt{}, mailbox.ErrReconcileUnavailable
	}
	return mailbox.Receipt{Mutation: change, After: mailbox.MailState{Folder: change.Destination, Message: p.current}}, nil
}
func operationFixture(t *testing.T) (string, mailbox.Mutation, *operationProvider) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	key := "test@example.test"
	message := mailbox.Message{UID: 9, Validity: 3, GmailID: "900", Unread: true}
	return key, mailbox.Mutation{Kind: mailbox.MutationFlag, Folder: "INBOX", Message: message, Flag: mailbox.FlagSeen, Value: true}, &operationProvider{key: key, current: message}
}

func TestOperationRestartDedupAndAccountIsolation(t *testing.T) {
	key, change, provider := operationFixture(t)
	first, err := QueueOperation(key, change)
	if err != nil {
		t.Fatal(err)
	}
	second, err := QueueOperation(key, change)
	if err != nil || first.ID != second.ID {
		t.Fatalf("duplicate intent was appended: %#v %v", second, err)
	}
	loaded, err := LoadOperations(key)
	if err != nil || len(loaded) != 1 || loaded[0].Mutation.Message.GmailID != "900" {
		t.Fatalf("restart lost native identity: %#v %v", loaded, err)
	}
	other, err := LoadOperations("other@example.test")
	if err != nil || len(other) != 0 {
		t.Fatalf("journal leaked account data: %#v %v", other, err)
	}
	if _, err := ReplayOperations("other@example.test", provider); err == nil {
		t.Fatal("wrong account provider was accepted")
	}
	if provider.calls != 0 {
		t.Fatal("account mismatch contacted provider")
	}
	report, err := ReplayOperations(key, provider)
	if err != nil || len(report.Applied) != 1 || provider.current.Unread {
		t.Fatalf("pending read not applied: %#v %v", report, err)
	}
	if _, err := ReplayOperations(key, provider); err != nil || provider.calls != 1 {
		t.Fatalf("confirmed operation replayed: %v calls=%d", err, provider.calls)
	}
}

func TestOperationWithoutIDNeverReachesProvider(t *testing.T) {
	key, change, provider := operationFixture(t)
	if _, err := QueueOperation(key, change); err != nil {
		t.Fatal(err)
	}
	if err := withOperations(key, func(journal *operationJournal) error {
		journal.Operations[0].ID = ""
		return saveOperationJournal(journal)
	}); err != nil {
		t.Fatal(err)
	}
	report, err := ReplayOperations(key, provider)
	if err != nil {
		t.Fatal(err)
	}
	if provider.calls != 0 || !provider.current.Unread || len(report.Applied) != 0 {
		t.Fatalf("unidentified journal entry reached the provider: calls=%d unread=%v report=%#v", provider.calls, provider.current.Unread, report)
	}
}

func TestOperationCancelBeforeReplaySurvivesRestart(t *testing.T) {
	key, change, provider := operationFixture(t)
	op, err := QueueOperation(key, change)
	if err != nil {
		t.Fatal(err)
	}
	if err := UndoOperation(key, op.ID, provider); err != nil {
		t.Fatal(err)
	}
	if _, err := ReplayOperations(key, provider); err != nil {
		t.Fatal(err)
	}
	if provider.calls != 0 {
		t.Fatal("canceled operation reached provider")
	}
	operations, _ := LoadOperations(key)
	if operations[0].State != OperationCanceled {
		t.Fatal("cancellation was not durable")
	}
}

func TestOperationUIDReuseNeverChangesReplacement(t *testing.T) {
	key, change, provider := operationFixture(t)
	change.Message.GmailID = ""
	provider.current = change.Message
	provider.current.Validity++
	if _, err := QueueOperation(key, change); err != nil {
		t.Fatal(err)
	}
	report, err := ReplayOperations(key, provider)
	if err != nil || report.NeedsReview != 1 || report.NewReviews != 1 || !provider.current.Unread {
		t.Fatalf("UIDVALIDITY reuse changed replacement: %#v %v", report, err)
	}
	// The next pass still holds it, but it is no longer news.
	if report, err = ReplayOperations(key, provider); err != nil || provider.calls != 1 || report.NeedsReview != 1 || report.NewReviews != 0 {
		t.Fatalf("identity conflict retried or re-announced: %#v %v calls=%d", report, err, provider.calls)
	}
	if mailbox.SameNativeMessage("INBOX", change.Message, "Elsewhere", change.Message) {
		t.Fatal("plain UID matched across folders")
	}
}

func TestOperationUncertainMoveNeverBlindlyRetries(t *testing.T) {
	key, change, provider := operationFixture(t)
	change.Kind, change.Flag, change.Destination = mailbox.MutationMove, "", "Archive"
	provider.fail = errors.New("connection closed after request")
	op, err := QueueOperation(key, change)
	if err != nil {
		t.Fatal(err)
	}
	report, err := ReplayOperations(key, provider)
	if err != nil || report.NeedsReview != 1 {
		t.Fatalf("uncertain move not held: %#v %v", report, err)
	}
	if err := UndoOperation(key, op.ID, provider); err == nil {
		t.Fatal("uncertain applied work canceled as unsent")
	}
	provider.fail = nil
	if _, err := ReplayOperations(key, provider); err != nil || provider.calls != 1 {
		t.Fatalf("uncertain move replayed: %v calls=%d", err, provider.calls)
	}
	provider.confirmed = true
	report, err = ReplayOperations(key, provider)
	if err != nil || len(report.Applied) != 1 || provider.calls != 1 || report.Applied[0].Receipt.Undoable {
		t.Fatalf("reconciliation replayed move or invented undo: %#v %v", report, err)
	}
}

func TestOperationCrashAfterApplyingMarkerAndConcurrentReplay(t *testing.T) {
	key, change, provider := operationFixture(t)
	op, err := QueueOperation(key, change)
	if err != nil {
		t.Fatal(err)
	}
	if err = withOperations(key, func(journal *operationJournal) error {
		journal.Operations[0].State = OperationApplying
		journal.Operations[0].Attempts = 1
		return saveOperationJournal(journal)
	}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	failures := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, err := ReplayOperations(key, provider); failures <- err }()
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	if provider.calls != 1 || provider.current.Unread {
		t.Fatalf("idempotent interrupted flag not serialized: calls=%d", provider.calls)
	}
	loaded, _ := LoadOperations(key)
	if len(loaded) != 1 || loaded[0].ID != op.ID || loaded[0].State != OperationApplied {
		t.Fatal("operation receipt not durable")
	}
}

func TestOperationQueuedIdentityUnwrapAndUnsupportedAction(t *testing.T) {
	key, change, _ := operationFixture(t)
	change.Message = mailbox.Message{UID: 100, Validity: 1, Source: &mailbox.Source{Account: key, Folder: "NativeInbox", Message: change.Message}}
	op, err := QueueOperation("all-accounts", change)
	if err != nil || op.Account != key || op.Mutation.Folder != "NativeInbox" || op.Mutation.Message.UID != 9 || op.Mutation.Message.Source != nil {
		t.Fatalf("synthetic UID leaked: %#v %v", op, err)
	}
	change.Kind = "send"
	if _, err := QueueOperation(key, change); err == nil {
		t.Fatal("unsupported operation silently accepted")
	}
}

func TestOperationCrashBeforeMoveResponseRequiresReconciliation(t *testing.T) {
	key, change, provider := operationFixture(t)
	change.Kind, change.Flag, change.Destination = mailbox.MutationMove, "", "Archive"
	if _, err := QueueOperation(key, change); err != nil {
		t.Fatal(err)
	}
	if err := withOperations(key, func(journal *operationJournal) error {
		journal.Operations[0].State, journal.Operations[0].Attempts = OperationApplying, 1
		return saveOperationJournal(journal)
	}); err != nil {
		t.Fatal(err)
	}
	report, err := ReplayOperations(key, provider)
	if err != nil || report.NeedsReview != 1 || provider.calls != 0 {
		t.Fatalf("crashed move blindly replayed: %#v %v calls=%d", report, err, provider.calls)
	}
	ops, _ := LoadOperations(key)
	if err := ResolveOperationReview(key, ops[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := ReplayOperations(key, provider); err != nil || provider.calls != 0 {
		t.Fatalf("acknowledgement retried mutation: %v", err)
	}
}

func TestOperationProjectionFollowsUndoCommitOrder(t *testing.T) {
	key, change, provider := operationFixture(t)
	store, _ := mailbox.OpenStore(key)
	store.SavePage("INBOX", "", 0, mailbox.Page{Messages: []mailbox.Message{change.Message}, Total: 1, Validity: change.Message.Validity})
	store.SaveLetter("INBOX", mailbox.Letter{Message: change.Message, Body: "searchable body"})
	first, err := QueueOperation(key, change)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReplayOperations(key, provider); err != nil {
		t.Fatal(err)
	}
	change.Value = false
	second, err := QueueOperation(key, change)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReplayOperations(key, provider); err != nil {
		t.Fatal(err)
	}
	if err := UndoOperation(key, second.ID, provider); err != nil {
		t.Fatal(err)
	}
	if err := UndoOperation(key, first.ID, provider); err != nil {
		t.Fatal(err)
	}
	service := mailbox.WithStore(mailbox.Offline{}, store)
	AttachOperationJournal(service, key)
	page, err := service.List("INBOX", "is:unread searchable", 20)
	if err != nil || len(page.Messages) != 1 || !provider.current.Unread {
		t.Fatalf("undo creation order overrode latest commit: %#v %v", page, err)
	}
	// Timestamp ties still follow durable commit sequence, including restart.
	if err := withOperations(key, func(journal *operationJournal) error {
		stamp := time.Now()
		for i := range journal.Operations {
			journal.Operations[i].Updated = stamp
		}
		return saveOperationJournal(journal)
	}); err != nil {
		t.Fatal(err)
	}
	page, err = service.List("INBOX", "is:unread searchable", 20)
	if err != nil || len(page.Messages) != 1 {
		t.Fatalf("timestamp tie lost commit ordering: %#v %v", page, err)
	}
}

func TestOperationPendingIntentOverridesLaterUndoBaseline(t *testing.T) {
	key, change, provider := operationFixture(t)
	first, err := QueueOperation(key, change)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReplayOperations(key, provider); err != nil {
		t.Fatal(err)
	}
	if _, err := QueueOperation(key, change); err != nil {
		t.Fatal(err)
	}
	if err := UndoOperation(key, first.ID, provider); err != nil {
		t.Fatal(err)
	}
	changes, err := OperationChanges(key, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	projected, _ := mailbox.ProjectMessage("INBOX", change.Message, changes)
	if projected.Unread {
		t.Fatal("new pending mark-read was overwritten by a later committed undo")
	}
}

func TestOperationRetentionKeepsPendingAndFencesPrunedCache(t *testing.T) {
	key, change, _ := operationFixture(t)
	store, _ := mailbox.OpenStore(key)
	store.SavePage("INBOX", "", 0, mailbox.Page{Messages: []mailbox.Message{change.Message}, Total: 1, Validity: change.Message.Validity})
	store.SaveLetter("INBOX", mailbox.Letter{Message: change.Message, Body: "old searchable body"})
	before := time.Now()
	if err := withOperations(key, func(journal *operationJournal) error {
		for i := range 10005 {
			op := Operation{ID: fmt.Sprintf("history-%05d", i), Account: key, State: OperationApplied, Mutation: change}
			op.Updated = operationTime(journal, &op)
			journal.Operations = append(journal.Operations, op)
		}
		for _, state := range []OperationState{OperationQueued, OperationApplying, OperationReview} {
			op := Operation{ID: string(state), Account: key, State: state, Mutation: change}
			op.Updated = operationTime(journal, &op)
			journal.Operations = append(journal.Operations, op)
		}
		return saveOperationJournal(journal)
	}); err != nil {
		t.Fatal(err)
	}
	operations, err := LoadOperations(key)
	if err != nil {
		t.Fatal(err)
	}
	states := map[OperationState]int{}
	for _, op := range operations {
		states[op.State]++
	}
	if states[OperationApplied] != retainedOperationHistory || states[OperationQueued] != 1 || states[OperationApplying] != 1 || states[OperationReview] != 1 {
		t.Fatalf("retention lost active work or retained lifetime history: %#v", states)
	}
	change.Flag = mailbox.FlagStarred
	if _, err := QueueOperation(key, change); err != nil {
		t.Fatalf("terminal history exhausted queue lifetime: %v", err)
	}
	floor, err := store.ProjectionFloor()
	if err != nil || floor.Before(before) {
		t.Fatalf("cache fence not committed before pruning: %v %v", floor, err)
	}
	if _, _, err := store.Page("INBOX", "", 0); err == nil {
		t.Fatal("old cached flags survived correction pruning")
	}
	page, err := store.SearchCached("INBOX", "searchable", 0, 0, 20)
	if err != nil || len(page.Messages) != 0 {
		t.Fatalf("standalone stale body resurrected pruned message state: %#v %v", page, err)
	}
	if letter, err := store.Letter("INBOX", change.Message); err != nil || letter.Body != "old searchable body" {
		t.Fatalf("pruning unnecessarily removed readable body: %v", err)
	}
	store.SavePage("INBOX", "", 0, mailbox.Page{Messages: []mailbox.Message{change.Message}, Total: 1, Validity: change.Message.Validity})
	page, err = store.SearchCached("INBOX", "searchable", 0, 0, 20)
	if err != nil || len(page.Messages) != 1 {
		t.Fatalf("fresh headers did not restore searchable cached body: %#v %v", page, err)
	}
}

func TestRefusedUndoClearsReviewAndDoesNotSuggestRetry(t *testing.T) {
	key, change, provider := operationFixture(t)
	op, err := QueueOperation(key, change)
	if err != nil {
		t.Fatal(err)
	}
	if report, err := ReplayOperations(key, provider); err != nil || len(report.Applied) != 1 {
		t.Fatalf("initial replay: %#v %v", report, err)
	}
	provider.undoFail = mailbox.ErrUndoConflict
	err = UndoOperation(key, op.ID, provider)
	if !errors.Is(err, mailbox.ErrUndoConflict) {
		t.Fatalf("refused undo error = %v, want ErrUndoConflict", err)
	}
	if strings.Contains(strings.ToLower(err.Error()), "retry") {
		t.Fatalf("refused undo error still suggests retrying: %q", err.Error())
	}
	ops, err := LoadOperations(key)
	if err != nil || len(ops) != 1 {
		t.Fatalf("load operations: %#v %v", ops, err)
	}
	if ops[0].State != OperationApplied || ops[0].UndoStarted || ops[0].Receipt == nil || ops[0].Receipt.Undoable {
		t.Fatalf("refused undo left operation held for review or still undoable: %+v", ops[0])
	}
	if err := UndoOperation(key, op.ID, provider); !errors.Is(err, mailbox.ErrUndoUnavailable) {
		t.Fatalf("second undo after refusal = %v, want ErrUndoUnavailable", err)
	}
	// Subsequent operations on the same message must not be blocked.
	next := change
	next.Flag, next.Value = mailbox.FlagStarred, true
	if _, err := QueueOperation(key, next); err != nil {
		t.Fatal(err)
	}
	if report, err := ReplayOperations(key, provider); err != nil || report.NeedsReview != 0 || len(report.Applied) != 1 {
		t.Fatalf("refused undo blocked follow-up operation: %#v %v", report, err)
	}

	// An uncertain network error during undo still holds the operation for review.
	ops, _ = LoadOperations(key)
	second := ops[1]
	provider.undoFail = errors.New("connection reset mid-undo")
	if err := UndoOperation(key, second.ID, provider); err == nil {
		t.Fatal("uncertain undo succeeded unexpectedly")
	}
	ops, _ = LoadOperations(key)
	if ops[1].State != OperationReview || !ops[1].UndoStarted {
		t.Fatalf("uncertain undo was not held for review: %+v", ops[1])
	}
}
