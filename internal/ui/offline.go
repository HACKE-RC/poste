package ui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
)

type offlineAction struct {
	operation account.Operation
	message   mailbox.Message
}

type offlineMutationResult struct {
	generation uint64
	folder     string
	actions    []offlineAction
	failures   []actionResult
}

type offlineReplayResult struct {
	generation uint64
	reports    map[string]account.ReplayReport
	err        error
}

type offlineUndoResult struct {
	generation uint64
	operation  account.Operation
	err        error
}

func (m Model) operationServices() map[string]mailbox.Service {
	services := map[string]mailbox.Service{}
	if m.online && m.email != allAccountsKey {
		services[strings.ToLower(m.email)] = m.service
	}
	for key, view := range m.accountViews {
		if view.online && !view.demo && key != allAccountsKey {
			services[strings.ToLower(key)] = view.service
		}
	}
	return services
}

type operationTarget struct {
	key  string
	open func() (mailbox.Service, error)
}

// Capture UI state now; resolve lazy merged providers only inside the command.
func (m Model) operationTargets(keys ...string) []operationTarget {
	services := m.operationServices()
	if len(keys) == 0 {
		for key := range services {
			keys = append(keys, key)
		}
		if m.online && m.email == allAccountsKey {
			for _, identity := range m.identities {
				keys = append(keys, identity.Key())
			}
		}
	}
	root, merged := mailbox.As[mailbox.NativeOperationResolver](m.service)
	targets := make([]operationTarget, 0, len(keys))
	seen := make(map[string]bool, len(keys))
	for _, key := range keys {
		key = strings.ToLower(key)
		if seen[key] {
			continue
		}
		seen[key] = true
		if service := services[key]; service != nil {
			targets = append(targets, operationTarget{key: key, open: func() (mailbox.Service, error) { return service, nil }})
		} else if m.online && m.email == allAccountsKey && merged {
			targets = append(targets, operationTarget{key: key, open: func() (mailbox.Service, error) { return root.NativeOperationService(key) }})
		}
	}
	sort.Slice(targets, func(i, j int) bool { return targets[i].key < targets[j].key })
	return targets
}

func (m Model) offlineMutationCmd(change mailbox.Mutation, selected []mailbox.Message) tea.Cmd {
	key, epoch := m.email, m.generation
	return func() tea.Msg {
		result := offlineMutationResult{generation: epoch, folder: change.Folder}
		for _, item := range selected {
			change.Message = item
			op, err := account.QueueOperation(key, change)
			if err != nil {
				result.failures = append(result.failures, actionResult{uid: item.UID, kind: change.Kind, flag: change.Flag, value: change.Value, before: mailbox.MessageFlagValue(item, change.Flag), err: err})
				continue
			}
			result.actions = append(result.actions, offlineAction{op, item})
		}
		return result
	}
}

func (m *Model) acceptOfflineMutation(result offlineMutationResult) tea.Cmd {
	if result.generation != m.generation {
		return nil
	}
	sameFolder := result.folder == m.folderPath()
	settle := func(action actionResult) {
		if !sameFolder {
			m.finishPendingFlag(action.uid, action.flag)
			m.finishPendingMove(action.uid)
			return
		}
		if action.err == nil {
			delete(m.batchSelection, action.uid)
		}
		if action.kind == mailbox.MutationFlag {
			// A journal acknowledgement must not clear a newer unsaved intent.
			value, pending := m.pendingFlagValues[pendingFlag{uid: action.uid, flag: action.flag}]
			if !pending || value != action.value {
				return
			}
		}
		m.settlePendingMutation(action)
	}
	for _, action := range result.actions {
		change := action.operation.Mutation
		settle(actionResult{uid: action.message.UID, kind: change.Kind, flag: change.Flag, value: change.Value})
	}
	for _, failure := range result.failures {
		settle(failure)
	}
	m.applyOfflineOperations()
	m.applyPendingFlagsToMessages()
	m.applyPendingFlags(m.letter)
	m.applyPendingFlags(m.thread.letter)
	if sameFolder {
		m.saveVisiblePage()
	}
	status := fmt.Sprintf("%d queued locally", len(result.actions))
	if len(result.actions) > 0 {
		status += " · z undo/cancel · history reviews pending work"
	}
	if len(result.failures) > 0 {
		status += " · not queued: " + result.failures[0].err.Error()
	}
	m.setStatus(status, len(result.failures) > 0)
	if len(result.actions) == 0 {
		return nil
	}
	if text := m.changeToast(result.actions[0].operation.Mutation, len(result.actions)); text != "" && len(result.failures) == 0 {
		m.setStatus("", false)
		m.toast(text+" · z undo", toastDone)
	}
	keys := make([]string, 0, len(result.actions))
	for _, action := range result.actions {
		keys = append(keys, action.operation.Account)
	}
	return m.replayOfflineOperations(keys...)
}

func (m Model) replayOfflineOperations(keys ...string) tea.Cmd {
	if m.demo {
		return nil
	}
	epoch, targets := m.generation, m.operationTargets(keys...)
	if len(targets) == 0 {
		return nil
	}
	return func() tea.Msg {
		result := offlineReplayResult{generation: epoch, reports: map[string]account.ReplayReport{}}
		for _, target := range targets {
			key := target.key
			pending, err := account.PendingOperations(key)
			if err != nil {
				result.err = err
				continue
			}
			if len(pending) == 0 {
				continue
			}
			service, err := target.open()
			if err != nil {
				result.err = err
				continue
			}
			report, err := account.ReplayOperations(key, service)
			result.reports[key] = report
			if err != nil {
				result.err = err
			}
		}
		return result
	}
}

func (m *Model) acceptOfflineReplay(result offlineReplayResult) tea.Cmd {
	if result.generation != m.generation {
		return nil
	}
	m.countHeldChanges()
	applied, review, pending := 0, 0, 0
	for _, report := range result.reports {
		applied += len(report.Applied)
		review += report.NewReviews
		pending += report.Pending
	}
	// Only news is announced: a change held for review was reported when
	// it first stopped, and stays listed in Recent actions (Z) after that.
	if applied == 0 && review == 0 && result.err == nil {
		return nil
	}
	m.applyOfflineOperations()
	status := statusCounts(
		count(applied, "queued change synced", "queued changes synced"),
		count(pending, "still queued", "still queued"),
		count(review, "queued change needs review · Z shows it", "queued changes need review · Z shows them"),
	)
	if result.err != nil {
		status = statusCounts(status, "Could not sync queued changes: "+result.err.Error())
	}
	m.setStatus(status, review > 0 || result.err != nil)
	if applied > 0 {
		m.connectionNotice = status
		return m.load()
	}
	return nil
}

// applyOfflineOperations covers direct Store.Page/hydrate paths as well as the
// normal service wrapper. Call after setting a visible page, before previewing.
func (m *Model) applyOfflineOperations() {
	if m.demo {
		return
	}
	byAccount := map[string][]mailbox.Mutation{}
	load := func(key string) []mailbox.Mutation {
		key = strings.ToLower(key)
		if changes, ok := byAccount[key]; ok {
			return changes
		}
		changes, err := account.OperationChanges(key, time.Now())
		if err != nil {
			m.setStatus("Local operation journal: "+err.Error(), true)
		}
		byAccount[key] = changes
		return changes
	}
	project := func(msg mailbox.Message) (mailbox.Message, bool) {
		key, folder, native := m.email, m.folderPath(), msg
		if msg.Source != nil {
			key, folder, native = msg.Source.Account, msg.Source.Folder, msg.Source.Message
		}
		updated, visible := mailbox.ProjectMessage(folder, native, load(key))
		msg.Unread, msg.Starred = updated.Unread, updated.Starred
		if msg.Source != nil {
			source := *msg.Source
			source.Message = updated
			msg.Source = &source
		}
		return msg, visible
	}
	messages := make([]mailbox.Message, 0, len(m.messages))
	for _, msg := range m.messages {
		updated, visible := project(msg)
		if visible {
			messages = append(messages, updated)
		} else {
			m.total = max(0, m.total-1)
		}
	}
	m.messages = messages
	for _, letter := range []*mailbox.Letter{m.letter, m.thread.letter} {
		if letter != nil {
			letter.Message, _ = project(letter.Message)
		}
	}
	m.cursor = min(m.cursor, max(0, len(m.messages)-1))
}

func (m Model) journalHistory() []account.Operation {
	if m.demo {
		return nil
	}
	keys := []string{m.email}
	if m.email == allAccountsKey {
		keys = nil
		for _, identity := range m.identities {
			keys = append(keys, identity.Key())
		}
	}
	var operations []account.Operation
	for _, key := range keys {
		items, err := account.LoadOperations(key)
		if err == nil {
			operations = append(operations, items...)
		}
	}
	sort.SliceStable(operations, func(i, j int) bool { return operations[i].Created.After(operations[j].Created) })
	if len(operations) > 100 {
		operations = operations[:100]
	}
	return operations
}

// History rows for journal operations carry this prefix; other rows are
// indexes into Model.history.
const journalItemPrefix = "operation:"

func journalItemID(op account.Operation) string {
	return journalItemPrefix + op.Account + ":" + op.ID
}

func (m Model) queuedHistoryItems() []menuItem {
	var items []menuItem
	for _, op := range m.journalHistory() {
		state := string(op.State)
		if op.State == account.OperationQueued && op.Attempts == 0 {
			state += " · Enter cancels before sending"
		}
		if op.State == account.OperationApplied && op.Receipt != nil && op.Receipt.Undoable {
			state += " · Enter undoes"
		}
		if op.State == account.OperationReview {
			state += " · r acknowledges after inspecting provider"
		}
		if op.Error != "" {
			state += " · " + op.Error
		}
		items = append(items, menuItem{journalItemID(op), op.Created.Format("15:04"), mutationTitle(op.Mutation), state, "z"})
	}
	return items
}

func (m *Model) undoJournalOperation(id string) tea.Cmd {
	operations := m.journalHistory()
	for _, op := range operations {
		if id != "" && id != journalItemID(op) {
			continue
		}
		eligible := op.State == account.OperationQueued && op.Attempts == 0 || op.State == account.OperationApplied && op.Receipt != nil && op.Receipt.Undoable
		if id == "" && !eligible {
			continue
		}
		epoch, services, root := m.generation, m.operationServices(), m.service
		m.setStatus("Canceling or undoing local operation…", false)
		return func() tea.Msg {
			service := services[op.Account]
			if service == nil && op.State == account.OperationApplied {
				if unified, ok := mailbox.As[mailbox.NativeOperationResolver](root); ok {
					var err error
					service, err = unified.NativeOperationService(op.Account)
					if err != nil {
						return offlineUndoResult{epoch, op, err}
					}
				}
			}
			err := account.UndoOperation(op.Account, op.ID, service)
			return offlineUndoResult{epoch, op, err}
		}
	}
	return nil
}

func (m *Model) acceptOfflineUndo(result offlineUndoResult) tea.Cmd {
	if result.generation != m.generation {
		return nil
	}
	m.countHeldChanges()
	if result.err != nil {
		m.setStatus("Local operation: "+result.err.Error(), true)
		return nil
	}
	if result.operation.State == account.OperationReview {
		m.setStatus("Review acknowledged · no operation retried", false)
	} else {
		m.setStatus("", false)
		m.toast("Undone", toastUndo)
	}
	m.preloaded = nil
	m.resetPages()
	return m.load()
}

func (m *Model) acknowledgeJournalOperation(id string) tea.Cmd {
	for _, op := range m.journalHistory() {
		if id != journalItemID(op) {
			continue
		}
		if op.State != account.OperationReview {
			m.setStatus("This operation does not need review", true)
			return nil
		}
		epoch := m.generation
		return func() tea.Msg { return offlineUndoResult{epoch, op, account.ResolveOperationReview(op.Account, op.ID)} }
	}
	m.setStatus("Local operation not found", true)
	return nil
}

// countHeldChanges counts this account's queued changes held for review,
// which the footer marks with ⚠ until they are resolved in Recent actions.
func (m *Model) countHeldChanges() {
	m.heldChanges = 0
	if m.demo {
		return
	}
	operations, _ := account.LoadOperations(m.email)
	for _, op := range operations {
		if op.State == account.OperationReview {
			m.heldChanges++
		}
	}
}
