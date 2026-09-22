package account

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/gofrs/flock"
	"poste/internal/mailbox"
)

const (
	OperationQueued   = "queued"
	OperationApplying = "applying"
	OperationApplied  = "applied"
	OperationReview   = "needs-review"
	OperationCanceled = "canceled"
	OperationUndone   = "undone"
)

type Operation struct {
	ID, Account, State string
	Mutation           mailbox.Mutation
	Created, Updated   time.Time
	Attempts           int
	UndoStarted        bool   `json:",omitempty"`
	Sequence           uint64 `json:",omitempty"`
	Error              string
	Receipt            *mailbox.Receipt `json:",omitempty"`
}

type operationJournal struct {
	Account    string
	Sequence   uint64
	Updated    time.Time
	Operations []Operation
}

type ReplayReport struct {
	Applied              []Operation
	Pending, NeedsReview int
}

func operationName(key string) string { return "operations-" + draftName(key) }

func withOperations(key string, fn func(*operationJournal) error) error {
	key = strings.ToLower(strings.TrimSpace(key))
	if key == "" {
		return errors.New("operation account is missing")
	}
	directory, err := dir()
	if err != nil {
		return err
	}
	if err = os.MkdirAll(directory, 0700); err != nil {
		return err
	}
	lock := flock.New(filepath.Join(directory, operationName(key)+".lock"))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	locked, err := lock.TryLockContext(ctx, 25*time.Millisecond)
	if err != nil {
		return err
	}
	if !locked {
		return errors.New("mail operations are busy in another process; retry shortly")
	}
	defer lock.Unlock()
	journal, err := loadOperationJournal(key)
	if err != nil {
		return err
	}
	if err := fn(&journal); err != nil {
		return err
	}
	return pruneOperationHistory(&journal)
}

func loadOperationJournal(key string) (operationJournal, error) {
	journal := operationJournal{Account: strings.ToLower(key)}
	directory, err := dir()
	if err != nil {
		return journal, err
	}
	data, err := os.ReadFile(filepath.Join(directory, operationName(key)))
	if os.IsNotExist(err) {
		return journal, nil
	}
	if err != nil {
		return journal, err
	}
	if err = json.Unmarshal(data, &journal); err != nil {
		return journal, err
	}
	if !strings.EqualFold(journal.Account, key) {
		return journal, errors.New("operation journal belongs to another account")
	}
	for _, op := range journal.Operations {
		if !strings.EqualFold(op.Account, key) {
			return journal, errors.New("operation belongs to another account")
		}
		if op.Sequence > journal.Sequence {
			journal.Sequence = op.Sequence
		}
		if op.Updated.After(journal.Updated) {
			journal.Updated = op.Updated
		}
	}
	return journal, nil
}

// Journal writes include fsync before and after rename. The applying marker must
// survive a crash before contacting the provider; an atomic rename alone is not
// sufficient to establish whether a non-idempotent operation may have run.
func saveOperationJournal(journal *operationJournal) error {
	data, err := json.Marshal(journal)
	if err != nil {
		return err
	}
	return write(operationName(journal.Account), data)
}

// NativeOperation strips the merged UI identity and resolves destination roles
// against the originating account's cached folder list, without network access.
func NativeOperation(key string, change mailbox.Mutation) (string, mailbox.Mutation, error) {
	if change.Message.Source != nil {
		source := change.Message.Source
		key, change.Folder, change.Message = source.Account, source.Folder, source.Message
		if change.Message.Source != nil {
			return "", change, errors.New("nested message source is invalid")
		}
		if change.Kind == "move" {
			store, err := mailbox.OpenStore(key)
			if err != nil {
				return "", change, err
			}
			folders, err := store.Folders()
			if err != nil {
				return "", change, fmt.Errorf("cache the originating account's folders before queuing a move: %w", err)
			}
			destination := ""
			for _, folder := range folders {
				if folder.Role == change.Destination {
					destination = folder.Path
					break
				}
			}
			if destination == "" {
				return "", change, errors.New("move destination is not cached for the originating account")
			}
			change.Destination = destination
		}
	}
	key = strings.ToLower(strings.TrimSpace(key))
	if key == "" || change.Folder == "" {
		return "", change, errors.New("operation account and folder are required")
	}
	if change.Message.RemoteID == "" && (change.Message.UID == 0 || change.Message.Validity == 0) {
		return "", change, errors.New("message UID and UIDVALIDITY are required; refresh before queuing")
	}
	if strings.HasPrefix(key, "microsoft:") && change.Message.RemoteID == "" {
		return "", change, errors.New("Outlook message identity is missing")
	}
	switch change.Kind {
	case "flag":
		if change.Flag != `\Seen` && change.Flag != `\Flagged` {
			return "", change, errors.New("unsupported queued flag")
		}
	case "move":
		if change.Destination == "" || change.Destination == change.Folder || strings.ContainsAny(change.Destination, "\r\n\x00") {
			return "", change, errors.New("choose a different valid destination")
		}
	case "label":
		if strings.HasPrefix(key, "microsoft:") {
			return "", change, errors.New("Outlook uses folders; use Move instead of labels")
		}
		if strings.TrimSpace(change.Label) == "" || strings.HasPrefix(change.Label, "\\") || strings.ContainsAny(change.Label, "\r\n\x00") {
			return "", change, errors.New("invalid queued user label")
		}
	default:
		return "", change, fmt.Errorf("unsupported queued operation %q", change.Kind)
	}
	return key, change, nil
}

func sameOperationTarget(a, b mailbox.Mutation) bool {
	return a.Kind == b.Kind && a.Folder == b.Folder && a.Flag == b.Flag && a.Label == b.Label && mailbox.SameNativeMessage(a.Folder, a.Message, b.Folder, b.Message)
}

func QueueOperation(key string, change mailbox.Mutation) (Operation, error) {
	key, change, err := NativeOperation(key, change)
	if err != nil {
		return Operation{}, err
	}
	var result Operation
	err = withOperations(key, func(journal *operationJournal) error {
		for i := len(journal.Operations) - 1; i >= 0; i-- {
			op := journal.Operations[i]
			if !sameOperationTarget(op.Mutation, change) || op.State == OperationCanceled || op.State == OperationUndone {
				continue
			}
			if (op.State == OperationQueued || op.State == OperationApplying || op.State == OperationReview) && op.Mutation.Value == change.Value && op.Mutation.Destination == change.Destination {
				result = op
				return nil
			}
			break
		}
		active := 0
		for _, op := range journal.Operations {
			if !terminalOperation(op.State) {
				active++
			}
		}
		if active >= 10000 {
			return errors.New("operation journal has 10000 pending operations; review pending work before queuing more")
		}
		var id [16]byte
		if _, err := rand.Read(id[:]); err != nil {
			return err
		}
		now := time.Now()
		result = Operation{ID: hex.EncodeToString(id[:]), Account: key, State: OperationQueued, Mutation: change, Created: now, Updated: now}
		result.Updated = operationTime(journal, &result)
		journal.Operations = append(journal.Operations, result)
		return saveOperationJournal(journal)
	})
	if err == nil {
		invalidateOperationCounts(key)
	}
	return result, err
}

// LoadOperations is a lock-free read of an atomic snapshot, so page rendering is
// never blocked by a provider request holding the replay lock.
func LoadOperations(key string) ([]Operation, error) {
	journal, err := loadOperationJournal(strings.ToLower(key))
	return journal.Operations, err
}

func PendingOperations(key string) ([]Operation, error) {
	operations, err := LoadOperations(key)
	if err != nil {
		return nil, err
	}
	pending := make([]Operation, 0)
	for _, op := range operations {
		if op.State == OperationQueued || op.State == OperationApplying || op.State == OperationReview {
			pending = append(pending, op)
		}
	}
	return pending, nil
}

func CancelOperation(key, id string) error {
	return withOperations(key, func(journal *operationJournal) error {
		for i := range journal.Operations {
			op := &journal.Operations[i]
			if op.ID != id {
				continue
			}
			if op.State == OperationCanceled {
				return nil
			}
			if op.State != OperationQueued || op.Attempts != 0 {
				return errors.New("operation may have reached the provider; it cannot be canceled locally")
			}
			op.State, op.Updated = OperationCanceled, operationTime(journal, op)
			return saveOperationJournal(journal)
		}
		return errors.New("queued operation not found")
	})
}

func invalidateOperationCounts(key string) {
	if store, err := mailbox.OpenStore(key); err == nil {
		store.InvalidateUnreadCounts()
	}
}

func OperationChanges(key string, since time.Time) ([]mailbox.Mutation, error) {
	operations, err := LoadOperations(key)
	if err != nil {
		return nil, err
	}
	// Confirmed baseline effects follow provider commit order, not creation
	// order. Still-pending intent stays last in original queue order.
	var terminal, pending []Operation
	for _, op := range operations {
		if terminalOperation(op.State) {
			terminal = append(terminal, op)
		} else {
			pending = append(pending, op)
		}
	}
	sort.SliceStable(terminal, func(i, j int) bool { return operationBefore(terminal[i], terminal[j]) })
	operations = append(terminal, pending...)
	var changes []mailbox.Mutation
	for _, op := range operations {
		if op.UndoStarted && op.State == OperationReview {
			continue
		}
		if op.State == OperationQueued || op.State == OperationApplying || op.State == OperationReview || (op.State == OperationApplied && op.Updated.After(since)) {
			changes = append(changes, op.Mutation)
		}
		if op.State == OperationUndone && op.Updated.After(since) && op.Receipt != nil {
			inverse := op.Mutation
			switch inverse.Kind {
			case "flag":
				if inverse.Flag == `\Seen` {
					inverse.Value = !op.Receipt.Before.Message.Unread
				} else {
					inverse.Value = op.Receipt.Before.Message.Starred
				}
			case "label":
				inverse.Value = false
				for _, label := range op.Receipt.Before.Labels {
					if label == inverse.Label {
						inverse.Value = true
					}
				}
			case "move":
				inverse.Folder, inverse.Message, inverse.Destination = op.Receipt.After.Folder, op.Receipt.After.Message, op.Receipt.Before.Folder
			}
			changes = append(changes, inverse)
		}
	}
	return changes, nil
}

func AttachOperationJournal(service mailbox.Service, key string) {
	if setter, ok := service.(interface {
		SetPendingChanges(func(time.Time) ([]mailbox.Mutation, error))
	}); ok {
		setter.SetPendingChanges(func(since time.Time) ([]mailbox.Mutation, error) { return OperationChanges(key, since) })
	}
}

func checkOperationService(key string, service mailbox.Service) error {
	switch provider := service.(type) {
	case *mailbox.Cached:
		return checkOperationService(key, provider.Service)
	case *mailbox.Persistent:
		return checkOperationService(key, provider.Service)
	case *mailbox.Gmail:
		if strings.EqualFold(key, provider.Email) {
			return nil
		}
	case *mailbox.Microsoft:
		if strings.EqualFold(key, "microsoft:"+provider.Email) {
			return nil
		}
	default:
		if identified, ok := service.(interface{ OperationAccountKey() string }); ok && strings.EqualFold(key, identified.OperationAccountKey()) {
			return nil
		}
	}
	return errors.New("operation service does not match the originating account")

}

// ReplayOperations keeps one account lock across write-ahead marking, provider
// access and receipt commit. Only idempotent flag/label assignments are retried.
// A move interrupted after its marker is reconciled read-only or needs review.
func ReplayOperations(key string, service mailbox.Service) (ReplayReport, error) {
	var report ReplayReport
	if err := checkOperationService(key, service); err != nil {
		return report, err
	}
	err := withOperations(key, func(journal *operationJournal) error {
		blocked := map[string]bool{}
		for i := range journal.Operations {
			op := &journal.Operations[i]
			if op.State != OperationQueued && op.State != OperationApplying && op.State != OperationReview {
				continue
			}
			identity := operationIdentity(op.Mutation)
			if blocked[identity] {
				report.Pending++
				continue
			}
			if op.UndoStarted {
				report.NeedsReview++
				blocked[identity] = true
				continue
			}
			if _, _, err := NativeOperation(key, op.Mutation); err != nil {
				op.State, op.Error, op.Updated = OperationReview, err.Error(), operationTime(journal, op)
				report.NeedsReview++
				blocked[identity] = true
				if err = saveOperationJournal(journal); err != nil {
					return err
				}
				continue
			}
			if op.State == OperationReview && op.Mutation.Kind != "move" {
				report.NeedsReview++
				blocked[identity] = true
				continue
			}
			if op.Mutation.Kind == "move" && (op.State == OperationApplying || op.State == OperationReview) {
				receipt, err := mailbox.ReconcileMutation(service, op.Mutation)
				if err != nil {
					op.State, op.Error, op.Updated = OperationReview, "Move outcome uncertain; inspect source and destination: "+err.Error(), operationTime(journal, op)
					report.NeedsReview++
					blocked[identity] = true
				} else {
					op.State, op.Error, op.Updated, op.Receipt = OperationApplied, "", operationTime(journal, op), &receipt
					report.Applied = append(report.Applied, *op)
				}
				if err := saveOperationJournal(journal); err != nil {
					return err
				}
				continue
			}
			op.State, op.Attempts, op.Updated = OperationApplying, op.Attempts+1, operationTime(journal, op)
			if err := saveOperationJournal(journal); err != nil {
				return err
			}
			receipt, err := mailbox.Apply(service, op.Mutation)
			op.Updated = operationTime(journal, op)
			if err == nil {
				op.State, op.Error, op.Receipt = OperationApplied, "", &receipt
				report.Applied = append(report.Applied, *op)
			} else {
				op.Error = err.Error()
				op.State = OperationQueued
				if op.Mutation.Kind == "move" || errors.Is(err, mailbox.ErrMailboxChanged) || errors.Is(err, mailbox.ErrMessageGone) {
					op.State = OperationReview
					report.NeedsReview++
				} else {
					report.Pending++
				}
				blocked[identity] = true
			}
			if err := saveOperationJournal(journal); err != nil {
				return err
			}
		}
		return nil
	})
	if len(report.Applied) > 0 {
		invalidateOperationCounts(key)
	}
	return report, err
}

// UndoOperation cancels work that has never reached a provider. Applied receipts
// use the existing provider conflict checks. An interrupted undo is never retried
// automatically: its effect may already have happened.
func UndoOperation(key, id string, service mailbox.Service) error {
	return withOperations(key, func(journal *operationJournal) error {
		for i := range journal.Operations {
			op := &journal.Operations[i]
			if op.ID != id {
				continue
			}
			if op.State == OperationQueued && op.Attempts == 0 {
				op.State, op.Updated = OperationCanceled, operationTime(journal, op)
				return saveOperationJournal(journal)
			}
			if op.State != OperationApplied || op.Receipt == nil || !op.Receipt.Undoable {
				return mailbox.ErrUndoUnavailable
			}
			if err := checkOperationService(key, service); err != nil {
				return err
			}
			op.State, op.Error, op.Updated = OperationReview, "Undo may have run; inspect provider before further changes", operationTime(journal, op)
			op.UndoStarted = true
			if err := saveOperationJournal(journal); err != nil {
				return err
			}
			err := mailbox.Undo(service, *op.Receipt)
			if err == nil {
				op.State, op.Error = OperationUndone, ""
			}
			op.Updated = operationTime(journal, op)
			if saveErr := saveOperationJournal(journal); saveErr != nil {
				return saveErr
			}
			return err
		}
		return errors.New("operation not found")
	})
}

func operationIdentity(change mailbox.Mutation) string {
	if change.Message.GmailID != "" {
		return "gmail:" + change.Message.GmailID
	}
	if change.Message.RemoteID != "" {
		return "graph:" + change.Message.RemoteID
	}
	return fmt.Sprintf("%s:%d:%d", change.Folder, change.Message.Validity, change.Message.UID)
}

// ResolveOperationReview acknowledges that the user inspected the provider. It
// clears local pending intent only and never sends or retries the old operation.
func ResolveOperationReview(key, id string) error {
	return withOperations(key, func(journal *operationJournal) error {
		for i := range journal.Operations {
			op := &journal.Operations[i]
			if op.ID != id {
				continue
			}
			if op.State != OperationReview {
				return errors.New("operation does not need review")
			}
			op.State, op.Error, op.Updated = "reviewed", "Outcome reviewed by user; no retry performed", operationTime(journal, op)
			return saveOperationJournal(journal)
		}
		return errors.New("operation not found")
	})
}

const retainedOperationHistory = 1000

func terminalOperation(state string) bool {
	return state == OperationApplied || state == OperationCanceled || state == OperationUndone || state == "reviewed"
}

func operationBefore(a, b Operation) bool {
	if !a.Updated.Equal(b.Updated) {
		return a.Updated.Before(b.Updated)
	}
	if a.Sequence != b.Sequence {
		return a.Sequence < b.Sequence
	}
	return a.ID < b.ID
}

func operationTime(journal *operationJournal, op *Operation) time.Time {
	now := time.Now()
	if now.Before(journal.Updated) {
		now = journal.Updated
	}
	journal.Sequence++
	journal.Updated = now
	op.Sequence = journal.Sequence
	return now
}

// Terminal receipts are bounded; queued/uncertain intent is never evicted.
// Before dropping corrections, fence older cache snapshots. The cache can be
// rebuilt, while forgetting a committed correction against stale mail cannot.
func pruneOperationHistory(journal *operationJournal) error {
	var terminal []Operation
	for _, op := range journal.Operations {
		if terminalOperation(op.State) {
			terminal = append(terminal, op)
		}
	}
	if len(terminal) <= retainedOperationHistory {
		return nil
	}
	sort.Slice(terminal, func(i, j int) bool { return operationBefore(terminal[i], terminal[j]) })
	dropped := terminal[:len(terminal)-retainedOperationHistory]
	store, err := mailbox.OpenStore(journal.Account)
	if err != nil {
		return err
	}
	if err := store.AdvanceProjectionFloor(dropped[len(dropped)-1].Updated); err != nil {
		return err
	}
	remove := make(map[string]bool, len(dropped))
	for _, op := range dropped {
		remove[op.ID] = true
	}
	kept := journal.Operations[:0]
	for _, op := range journal.Operations {
		if !remove[op.ID] {
			kept = append(kept, op)
		}
	}
	journal.Operations = kept
	return saveOperationJournal(journal)
}
