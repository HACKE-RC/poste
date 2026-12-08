package account

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hacke-rc/poste/internal/localfs"
	"github.com/hacke-rc/poste/internal/mailbox"
)

type OperationState string

const (
	OperationQueued   OperationState = "queued"
	OperationApplying OperationState = "applying"
	OperationApplied  OperationState = "applied"
	OperationReview   OperationState = "needs-review"
	OperationReviewed OperationState = "reviewed"
	OperationCanceled OperationState = "canceled"
	OperationUndone   OperationState = "undone"
)

// pendingOperation states still carry local intent: the provider has not
// confirmed the change, or its outcome needs the user's review.
func pendingOperation(state OperationState) bool {
	return state == OperationQueued || state == OperationApplying || state == OperationReview
}

func terminalOperation(state OperationState) bool {
	return state == OperationApplied || state == OperationCanceled || state == OperationUndone || state == OperationReviewed
}

type Operation struct {
	ID, Account      string
	State            OperationState
	Mutation         mailbox.Mutation
	Created, Updated time.Time
	Attempts         int
	UndoStarted      bool   `json:",omitempty"`
	Sequence         uint64 `json:",omitempty"`
	Error            string
	Receipt          *mailbox.Receipt `json:",omitempty"`
}

func (op Operation) undoable() bool {
	return op.State == OperationApplied && op.Receipt != nil && op.Receipt.Undoable
}

type operationJournal struct {
	Account    string
	Sequence   uint64
	Updated    time.Time
	Operations []Operation
}

func (journal *operationJournal) find(id string) *Operation {
	for i := range journal.Operations {
		if journal.Operations[i].ID == id {
			return &journal.Operations[i]
		}
	}
	return nil
}

type ReplayReport struct {
	Applied              []Operation
	Pending, NeedsReview int
	// NewReviews counts the operations that came to need review in this
	// pass; NeedsReview also counts ones still waiting from earlier passes.
	NewReviews int
}

// Provider serialization is separate from the short-lived journal lock. Always
// acquire the provider lock first when both are needed; local queue/cancel never
// acquire it and therefore never wait for network I/O.
const (
	journalLock  = ".lock"
	providerLock = ".replay.lock"
)

var errOperationsBusy = errors.New("mail operations are busy in another process; retry shortly")

func withOperationLock(key, suffix string, fn func() error) error {
	key = strings.ToLower(strings.TrimSpace(key))
	if key == "" {
		return errors.New("operation account is missing")
	}
	return withFileLock(operationsFile(key)+suffix, lockTimeout(2*time.Second, 25*time.Millisecond), errOperationsBusy, fn)
}

func withOperations(key string, fn func(*operationJournal) error) error {
	key = strings.ToLower(strings.TrimSpace(key))
	return withOperationLock(key, journalLock, func() error {
		journal, err := loadOperationJournalFromDisk(key)
		if err != nil {
			return err
		}
		if err := fn(&journal); err != nil {
			return err
		}
		return pruneOperationHistory(&journal)
	})
}

type cachedOperationJournal struct {
	info    os.FileInfo
	journal operationJournal
}

var (
	opJournalMu    sync.RWMutex
	opJournalCache = map[string]cachedOperationJournal{}
)

func loadOperationJournalCached(key string) (operationJournal, error) {
	key = strings.ToLower(key)
	d, err := localfs.ConfigDir()
	if err != nil {
		return operationJournal{Account: key}, err
	}
	path := filepath.Join(d, operationsFile(key))
	info, statErr := os.Stat(path)
	if errors.Is(statErr, os.ErrNotExist) {
		opJournalMu.Lock()
		delete(opJournalCache, path)
		opJournalMu.Unlock()
		return operationJournal{Account: key}, nil
	}
	if statErr != nil {
		return operationJournal{Account: key}, statErr
	}
	opJournalMu.RLock()
	if cached, ok := opJournalCache[path]; ok && os.SameFile(cached.info, info) && cached.info.Size() == info.Size() && cached.info.ModTime().Equal(info.ModTime()) {
		j := cached.journal
		opJournalMu.RUnlock()
		return j, nil
	}
	opJournalMu.RUnlock()

	journal, err := loadOperationJournalFromDisk(key)
	if err != nil {
		return journal, err
	}
	if after, err := os.Stat(path); err == nil && os.SameFile(info, after) && info.Size() == after.Size() && info.ModTime().Equal(after.ModTime()) {
		opJournalMu.Lock()
		if len(opJournalCache) > 32 {
			clear(opJournalCache)
		}
		opJournalCache[path] = cachedOperationJournal{info: after, journal: journal}
		opJournalMu.Unlock()
	}
	return journal, nil
}

func loadOperationJournalFromDisk(key string) (operationJournal, error) {
	journal := operationJournal{Account: strings.ToLower(key)}
	err := readJSON(operationsFile(key), &journal)
	if errors.Is(err, os.ErrNotExist) {
		return journal, nil
	}
	if err != nil {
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
	if _, err := trimOperationHistory(journal); err != nil {
		return err
	}
	if err := writeJSON(operationsFile(journal.Account), journal); err != nil {
		return err
	}
	if d, err := localfs.ConfigDir(); err == nil {
		path := filepath.Join(d, operationsFile(journal.Account))
		opJournalMu.Lock()
		delete(opJournalCache, path)
		opJournalMu.Unlock()
	}
	return nil
}

// NativeOperation strips the merged UI identity and resolves destination roles
// against the originating account's cached folder list, without network access.
func NativeOperation(key string, change mailbox.Mutation) (string, mailbox.Mutation, error) {
	if source := change.Message.Source; source != nil {
		key, change.Folder, change.Message = source.Account, source.Folder, source.Message
		if change.Message.Source != nil {
			return "", change, errors.New("nested message source is invalid")
		}
		if change.Kind == mailbox.MutationMove {
			destination, err := cachedFolderPath(key, mailbox.FolderRole(change.Destination))
			if err != nil {
				return "", change, err
			}
			change.Destination = destination
		}
	}
	key = strings.ToLower(strings.TrimSpace(key))
	if err := validateOperation(key, change); err != nil {
		return "", change, err
	}
	return key, change, nil
}

func cachedFolderPath(key string, role mailbox.FolderRole) (string, error) {
	store, err := mailbox.OpenStore(key)
	if err != nil {
		return "", err
	}
	folders, err := store.Folders()
	if err != nil {
		return "", fmt.Errorf("cache the originating account's folders before queuing a move: %w", err)
	}
	path := ""
	for _, folder := range folders {
		if folder.Role == role {
			path = folder.Path
			break
		}
	}
	if path == "" {
		return "", errors.New("move destination is not cached for the originating account")
	}
	return path, nil
}

func validateOperation(key string, change mailbox.Mutation) error {
	if key == "" || change.Folder == "" {
		return errors.New("operation account and folder are required")
	}
	if change.Message.RemoteID == "" && (change.Message.UID == 0 || change.Message.Validity == 0) {
		return errors.New("message UID and UIDVALIDITY are required; refresh before queuing")
	}
	microsoft := strings.HasPrefix(key, "microsoft:")
	if microsoft && change.Message.RemoteID == "" {
		return errors.New("Outlook message identity is missing")
	}
	switch change.Kind {
	case mailbox.MutationFlag:
		if change.Flag != mailbox.FlagSeen && change.Flag != mailbox.FlagStarred {
			return errors.New("unsupported queued flag")
		}
	case mailbox.MutationMove:
		if change.Destination == "" || change.Destination == change.Folder || strings.ContainsAny(change.Destination, "\r\n\x00") {
			return errors.New("choose a different valid destination")
		}
	case mailbox.MutationLabel:
		if microsoft {
			return errors.New("Outlook uses folders; use Move instead of labels")
		}
		if strings.TrimSpace(change.Label) == "" || strings.HasPrefix(change.Label, "\\") || strings.ContainsAny(change.Label, "\r\n\x00") {
			return errors.New("invalid queued user label")
		}
	default:
		return fmt.Errorf("unsupported queued operation %q", change.Kind)
	}
	return nil
}

func sameOperationTarget(a, b mailbox.Mutation) bool {
	return a.Kind == b.Kind && a.Folder == b.Folder && a.Flag == b.Flag && a.Label == b.Label && mailbox.SameNativeMessage(a.Folder, a.Message, b.Folder, b.Message)
}

// sameIntent finds a pending operation that already asks for exactly this
// change. Only the latest live operation on the target counts: an older match
// behind a different later intent would be overridden when replayed.
func (journal *operationJournal) sameIntent(change mailbox.Mutation) (Operation, bool) {
	for i := len(journal.Operations) - 1; i >= 0; i-- {
		op := journal.Operations[i]
		if !sameOperationTarget(op.Mutation, change) || op.State == OperationCanceled || op.State == OperationUndone {
			continue
		}
		same := !op.UndoStarted && pendingOperation(op.State) && op.Mutation.Value == change.Value && op.Mutation.Destination == change.Destination
		return op, same
	}
	return Operation{}, false
}

func QueueOperation(key string, change mailbox.Mutation) (Operation, error) {
	key, change, err := NativeOperation(key, change)
	if err != nil {
		return Operation{}, err
	}
	var result Operation
	err = withOperations(key, func(journal *operationJournal) error {
		if existing, ok := journal.sameIntent(change); ok {
			result = existing
			return nil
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
	journal, err := loadOperationJournalCached(strings.ToLower(key))
	return slices.Clone(journal.Operations), err
}

func PendingOperations(key string) ([]Operation, error) {
	operations, err := LoadOperations(key)
	if err != nil {
		return nil, err
	}
	pending := make([]Operation, 0)
	for _, op := range operations {
		if pendingOperation(op.State) {
			pending = append(pending, op)
		}
	}
	return pending, nil
}

func invalidateOperationCounts(key string) {
	if store, err := mailbox.OpenStore(key); err == nil {
		store.InvalidateUnreadCounts()
	}
}

func OperationChanges(key string, since time.Time) ([]mailbox.Mutation, error) {
	journal, err := loadOperationJournalCached(strings.ToLower(key))
	if err != nil {
		return nil, err
	}
	operations := journal.Operations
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
	var changes []mailbox.Mutation
	for _, op := range append(terminal, pending...) {
		if op.UndoStarted && op.State == OperationReview {
			continue
		}
		if pendingOperation(op.State) || (op.State == OperationApplied && op.Updated.After(since)) {
			changes = append(changes, op.Mutation)
		}
		if op.State == OperationUndone && op.Updated.After(since) && op.Receipt != nil {
			changes = append(changes, undoneEffect(op.Mutation, op.Receipt))
		}
	}
	return changes, nil
}

// undoneEffect is the change that restores what the receipt recorded before
// the undone operation ran.
func undoneEffect(change mailbox.Mutation, receipt *mailbox.Receipt) mailbox.Mutation {
	switch change.Kind {
	case mailbox.MutationFlag:
		change.Value = mailbox.MessageFlagValue(receipt.Before.Message, change.Flag)
	case mailbox.MutationLabel:
		change.Value = slices.Contains(receipt.Before.Labels, change.Label)
	case mailbox.MutationMove:
		change.Folder, change.Message, change.Destination = receipt.After.Folder, receipt.After.Message, receipt.Before.Folder
	}
	return change
}

func AttachOperationJournal(service mailbox.Service, key string) {
	if setter, ok := mailbox.As[interface {
		SetPendingChanges(func(time.Time) ([]mailbox.Mutation, error))
	}](service); ok {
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

// ReplayOperations holds the provider lock across replay, but releases the journal
// lock between durable write-ahead marking and durable receipt commit. Local
// enqueues can proceed meanwhile; receipts are merged by ID into the latest file.
// Only idempotent flags/labels retry; interrupted moves require reconciliation.
func ReplayOperations(key string, service mailbox.Service) (ReplayReport, error) {
	if err := checkOperationService(key, service); err != nil {
		return ReplayReport{}, err
	}
	pass := replayPass{key: key, service: service, blocked: map[string]bool{}}
	err := withOperationLock(key, providerLock, func() error {
		operations, err := PendingOperations(key)
		if err != nil {
			return err
		}
		for _, queued := range operations {
			if err := pass.replay(queued.ID); err != nil {
				return err
			}
		}
		return nil
	})
	if len(pass.report.Applied) > 0 {
		invalidateOperationCounts(key)
	}
	return pass.report, err
}

type replayPass struct {
	key     string
	service mailbox.Service
	report  ReplayReport
	// blocked holds messages whose earlier operation did not apply in this
	// pass. Their later operations stay pending so effects keep their order.
	blocked map[string]bool
}

// replayClaim is an operation this pass may send to the provider.
type replayClaim struct {
	op Operation
	// reconcile means an interrupted move may already have happened: its
	// outcome is looked up at the provider instead of being sent again.
	reconcile bool
}

func (pass *replayPass) needsReview(identity string, before OperationState) {
	pass.report.NeedsReview++
	if before != OperationReview {
		pass.report.NewReviews++
	}
	pass.blocked[identity] = true
}

func (pass *replayPass) replay(id string) error {
	claim, ok, err := pass.claim(id)
	if err != nil || !ok {
		return err
	}
	var receipt mailbox.Receipt
	var providerErr error
	if claim.reconcile {
		receipt, providerErr = mailbox.ReconcileMutation(pass.service, claim.op.Mutation)
	} else {
		receipt, providerErr = mailbox.Apply(pass.service, claim.op.Mutation)
	}
	committed, err := pass.commit(claim, receipt, providerErr)
	if err != nil {
		return err
	}
	identity := operationIdentity(claim.op.Mutation)
	switch committed.State {
	case OperationApplied:
		pass.report.Applied = append(pass.report.Applied, committed)
	case OperationReview:
		pass.needsReview(identity, claim.op.State)
	default:
		pass.report.Pending++
		pass.blocked[identity] = true
	}
	return nil
}

// claim decides under the journal lock whether the operation may be sent now.
// A fresh attempt is durably marked applying first; a reconciliation keeps its
// recorded state. An operation that is held back is counted in the report.
func (pass *replayPass) claim(id string) (replayClaim, bool, error) {
	var claim replayClaim
	claimed := false
	err := withOperations(pass.key, func(journal *operationJournal) error {
		op := journal.find(id)
		if op == nil || !pendingOperation(op.State) {
			return nil // The operation was canceled or pruned before this turn.
		}
		identity := operationIdentity(op.Mutation)
		if pass.blocked[identity] {
			pass.report.Pending++
			return nil
		}
		if op.UndoStarted {
			pass.needsReview(identity, op.State)
			return nil
		}
		if _, _, err := NativeOperation(pass.key, op.Mutation); err != nil {
			before := op.State
			op.State, op.Error, op.Updated = OperationReview, err.Error(), operationTime(journal, op)
			pass.needsReview(identity, before)
			return saveOperationJournal(journal)
		}
		if op.State == OperationReview && op.Mutation.Kind != mailbox.MutationMove {
			pass.needsReview(identity, op.State)
			return nil
		}
		claim.reconcile = op.Mutation.Kind == mailbox.MutationMove && (op.State == OperationApplying || op.State == OperationReview)
		if !claim.reconcile {
			op.State, op.Attempts, op.Updated = OperationApplying, op.Attempts+1, operationTime(journal, op)
			if err := saveOperationJournal(journal); err != nil {
				return err
			}
		}
		claim.op, claimed = *op, op.ID != ""
		return nil
	})
	return claim, claimed, err
}

// commit merges the provider outcome into the latest journal, which may have
// gained other operations while the request was in flight.
func (pass *replayPass) commit(claim replayClaim, receipt mailbox.Receipt, providerErr error) (Operation, error) {
	var committed Operation
	err := withOperations(pass.key, func(journal *operationJournal) error {
		op := journal.find(claim.op.ID)
		if op == nil {
			return errors.New("in-flight operation disappeared from journal")
		}
		if op.Sequence != claim.op.Sequence || op.State != claim.op.State {
			return errors.New("operation changed while provider request was in flight")
		}
		op.Updated = operationTime(journal, op)
		if providerErr == nil {
			op.State, op.Error, op.Receipt = OperationApplied, "", &receipt
		} else {
			op.State, op.Error = OperationQueued, providerErr.Error()
			if claim.reconcile {
				op.Error = "Move outcome uncertain; inspect source and destination: " + providerErr.Error()
			}
			if claim.op.Mutation.Kind == mailbox.MutationMove || errors.Is(providerErr, mailbox.ErrMailboxChanged) || errors.Is(providerErr, mailbox.ErrMessageGone) {
				op.State = OperationReview
			}
		}
		if err := saveOperationJournal(journal); err != nil {
			return err
		}
		committed = *op
		return nil
	})
	return committed, err
}

// UndoOperation cancels work that has never reached a provider. Applied receipts
// use the existing provider conflict checks. An interrupted undo is never retried
// automatically: its effect may already have happened.
func UndoOperation(key, id string, service mailbox.Service) error {
	// Unsent work can be canceled even while another operation contacts the provider.
	canceled, err := cancelUnsentOperation(key, id)
	if err != nil {
		return err
	}
	if canceled {
		invalidateOperationCounts(key)
		return nil
	}
	var stateChanged bool
	err = withOperationLock(key, providerLock, func() error {
		claimed, priorUpdated, err := claimUndo(key, id, service)
		if err != nil {
			return err
		}
		providerErr := mailbox.Undo(service, *claimed.Receipt)
		if err := commitUndo(key, claimed, priorUpdated, providerErr); err != nil {
			return err
		}
		stateChanged = true
		return providerErr
	})
	if stateChanged {
		invalidateOperationCounts(key)
	}
	return err
}

// cancelUnsentOperation reports false, without an error, for an applied
// operation whose undo has to go through the provider.
func cancelUnsentOperation(key, id string) (bool, error) {
	canceled := false
	err := withOperations(key, func(journal *operationJournal) error {
		op := journal.find(id)
		if op == nil {
			return errors.New("operation not found")
		}
		if op.State == OperationQueued && op.Attempts == 0 {
			op.State, op.Updated = OperationCanceled, operationTime(journal, op)
			canceled = true
			return saveOperationJournal(journal)
		}
		if !op.undoable() {
			return mailbox.ErrUndoUnavailable
		}
		return nil
	})
	return canceled, err
}

// claimUndo durably marks the operation for review before the provider is
// contacted, so a crash mid-undo leaves it for the user instead of a retry.
func claimUndo(key, id string, service mailbox.Service) (Operation, time.Time, error) {
	var claimed Operation
	var priorUpdated time.Time
	err := withOperations(key, func(journal *operationJournal) error {
		op := journal.find(id)
		if op == nil {
			return errors.New("operation not found")
		}
		if !op.undoable() {
			return mailbox.ErrUndoUnavailable
		}
		if err := checkOperationService(key, service); err != nil {
			return err
		}
		priorUpdated = op.Updated
		op.State, op.Error, op.Updated = OperationReview, "Undo may have run; inspect provider before further changes", operationTime(journal, op)
		op.UndoStarted = true
		if err := saveOperationJournal(journal); err != nil {
			return err
		}
		claimed = *op
		return nil
	})
	return claimed, priorUpdated, err
}

// undoRefused reports errors returned before the provider performs any write,
// where retrying the undo cannot succeed.
func undoRefused(err error) bool {
	return errors.Is(err, mailbox.ErrUndoConflict) ||
		errors.Is(err, mailbox.ErrUndoUnavailable) ||
		errors.Is(err, mailbox.ErrMessageGone) ||
		errors.Is(err, mailbox.ErrMailboxChanged)
}

func commitUndo(key string, claimed Operation, priorUpdated time.Time, providerErr error) error {
	return withOperations(key, func(journal *operationJournal) error {
		op := journal.find(claimed.ID)
		if op == nil {
			return errors.New("in-flight undo disappeared from journal")
		}
		if op.Sequence != claimed.Sequence || op.State != claimed.State {
			return errors.New("operation changed while provider undo was in flight")
		}
		switch {
		case providerErr == nil:
			op.State, op.Error = OperationUndone, ""
			op.Updated = operationTime(journal, op)
		case undoRefused(providerErr):
			op.State, op.Error = OperationApplied, providerErr.Error()
			op.UndoStarted = false
			if op.Receipt != nil {
				receipt := *op.Receipt
				receipt.Undoable = false
				op.Receipt = &receipt
			}
			journal.Sequence++
			op.Sequence = journal.Sequence
			op.Updated = priorUpdated
		default:
			op.Updated = operationTime(journal, op)
		}
		return saveOperationJournal(journal)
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
	err := withOperationLock(key, providerLock, func() error {
		return withOperations(key, func(journal *operationJournal) error {
			op := journal.find(id)
			if op == nil {
				return errors.New("operation not found")
			}
			if op.State != OperationReview {
				return errors.New("operation does not need review")
			}
			op.State, op.Error, op.Updated = OperationReviewed, "Outcome reviewed by user; no retry performed", operationTime(journal, op)
			return saveOperationJournal(journal)
		})
	})
	if err == nil {
		invalidateOperationCounts(key)
	}
	return err
}

const retainedOperationHistory = 1000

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

// trimOperationHistory advances the cache projection fence and drops excess
// terminal receipts from journal in memory, reporting whether any were removed.
func trimOperationHistory(journal *operationJournal) (bool, error) {
	var terminal []Operation
	for _, op := range journal.Operations {
		if terminalOperation(op.State) {
			terminal = append(terminal, op)
		}
	}
	if len(terminal) <= retainedOperationHistory {
		return false, nil
	}
	sort.Slice(terminal, func(i, j int) bool { return operationBefore(terminal[i], terminal[j]) })
	dropped := terminal[:len(terminal)-retainedOperationHistory]
	store, err := mailbox.OpenStore(journal.Account)
	if err != nil {
		return false, err
	}
	if err := store.AdvanceProjectionFloor(dropped[len(dropped)-1].Updated); err != nil {
		return false, err
	}
	remove := make(map[string]bool, len(dropped))
	for _, op := range dropped {
		remove[op.ID] = true
	}
	kept := make([]Operation, 0, len(journal.Operations)-len(dropped))
	for _, op := range journal.Operations {
		if !remove[op.ID] {
			kept = append(kept, op)
		}
	}
	journal.Operations = kept
	return true, nil
}

// Terminal receipts are bounded; queued/uncertain intent is never evicted.
// Before dropping corrections, fence older cache snapshots. The cache can be
// rebuilt, while forgetting a committed correction against stale mail cannot.
func pruneOperationHistory(journal *operationJournal) error {
	trimmed, err := trimOperationHistory(journal)
	if err != nil || !trimmed {
		return err
	}
	return saveOperationJournal(journal)
}
