package account

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/hacke-rc/poste/internal/mailbox"
)

type gatedOperationProvider struct {
	*operationProvider
	entered chan struct{}
	release chan struct{}
	once    sync.Once
	undo    bool
}

func (p *gatedOperationProvider) wait() {
	p.once.Do(func() {
		close(p.entered)
		<-p.release
	})
}

func (p *gatedOperationProvider) Apply(change mailbox.Mutation) (mailbox.Receipt, error) {
	if !p.undo {
		p.wait()
	}
	return p.operationProvider.Apply(change)
}

func (p *gatedOperationProvider) Undo(receipt mailbox.Receipt) error {
	if p.undo {
		p.wait()
	}
	return p.operationProvider.Undo(receipt)
}

func TestQueueAndCancelRemainLocalDuringProviderReplay(t *testing.T) {
	key, change, base := operationFixture(t)
	first, err := QueueOperation(key, change)
	if err != nil {
		t.Fatal(err)
	}
	provider := &gatedOperationProvider{operationProvider: base, entered: make(chan struct{}), release: make(chan struct{})}
	var release sync.Once
	unblock := func() { release.Do(func() { close(provider.release) }) }
	done := make(chan struct{})
	var replayErr error
	go func() { _, replayErr = ReplayOperations(key, provider); close(done) }()
	t.Cleanup(func() { unblock(); <-done })
	select {
	case <-provider.entered:
	case <-time.After(time.Second):
		t.Fatal("replay did not reach provider")
	}
	// Write-ahead marker must already be durable while the provider is blocked.
	ops, err := LoadOperations(key)
	if err != nil || len(ops) != 1 || ops[0].State != OperationApplying || ops[0].Attempts != 1 {
		t.Fatalf("missing durable applying marker: %v %v", ops, err)
	}
	queued := make(chan error, 1)
	go func() {
		duplicate, err := QueueOperation(key, change)
		if err == nil && duplicate.ID != first.ID {
			err = errors.New("in-flight identical intent was duplicated")
		}
		if err == nil {
			change.Value = false
			var next Operation
			next, err = QueueOperation(key, change)
			if err == nil {
				err = UndoOperation(key, next.ID, provider)
			}
		}
		queued <- err
	}()
	select {
	case err := <-queued:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		unblock()
		<-queued
		t.Fatal("local queue/cancel waited for the provider")
	}
	unblock()
	// Cleanup joins replay. Inspect durable state once it has finished.
	<-done
	if replayErr != nil {
		t.Fatal(replayErr)
	}
	ops, err = LoadOperations(key)
	if err != nil || len(ops) != 2 || ops[0].State != OperationApplied || ops[1].State != OperationCanceled {
		t.Fatalf("provider receipt overwrote concurrent local intent: %v %v", ops, err)
	}
}

func TestQueueRemainsLocalDuringProviderUndo(t *testing.T) {
	key, change, base := operationFixture(t)
	op, err := QueueOperation(key, change)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReplayOperations(key, base); err != nil {
		t.Fatal(err)
	}
	provider := &gatedOperationProvider{operationProvider: base, entered: make(chan struct{}), release: make(chan struct{}), undo: true}
	var release sync.Once
	unblock := func() { release.Do(func() { close(provider.release) }) }
	done := make(chan struct{})
	var undoErr error
	go func() { undoErr = UndoOperation(key, op.ID, provider); close(done) }()
	t.Cleanup(func() { unblock(); <-done })
	select {
	case <-provider.entered:
	case <-time.After(time.Second):
		t.Fatal("undo did not reach provider")
	}
	queued := make(chan error, 1)
	go func() { _, err := QueueOperation(key, change); queued <- err }()
	select {
	case err := <-queued:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		unblock()
		<-queued
		t.Fatal("local queue waited for provider undo")
	}
	unblock()
	<-done
	if undoErr != nil {
		t.Fatal(undoErr)
	}
	changes, err := OperationChanges(key, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	projected, _ := mailbox.ProjectMessage(change.Folder, change.Message, changes)
	if projected.Unread {
		t.Fatal("undo receipt overwrote newer queued read intent")
	}
}
