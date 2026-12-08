package ui

import (
	tea "charm.land/bubbletea/v2"
	"errors"
	"fmt"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
	"strconv"
	"strings"
	"time"
)

type actionResult struct {
	receipt *mailbox.Receipt
	uid     uint32
	kind    mailbox.MutationKind
	flag    mailbox.Flag
	value   bool
	before  bool
	err     error
}

type batchResult struct {
	change   mailbox.Mutation
	title    string
	kind     mailbox.MutationKind
	results  []actionResult
	failures []actionResult
}

type undoResult struct {
	index     int
	remaining []mailbox.Receipt
	failures  []string
}

type pendingFlag struct {
	uid  uint32
	flag mailbox.Flag
}

type pendingMove struct {
	message mailbox.Message
	folder  string
	index   int
}

func (m *Model) flag(flag mailbox.Flag, value bool) tea.Cmd {
	return m.applyBatch(mailbox.Mutation{Kind: mailbox.MutationFlag, Flag: flag, Value: value})
}

// move sends the selection, or the message under the cursor, to the mailbox
// that plays a role such as "all" (archive) or "trash".
func (m *Model) move(role mailbox.FolderRole) tea.Cmd {
	if _, ok := m.selected(); !ok {
		return nil
	}
	dest := ""
	for _, f := range m.folders {
		if f.Role == role {
			dest = f.Path
			break
		}
	}
	if dest == "" {
		m.setStatus(m.currentIdentity().ProviderLabel()+" did not expose that mailbox through IMAP", true)
		return nil
	}
	if dest == m.folderPath() {
		m.setStatus("Already in that mailbox", false)
		return nil
	}
	return m.applyBatch(mailbox.Mutation{Kind: mailbox.MutationMove, Destination: dest})
}

func canUndo(r account.ActionRecord) bool {
	for _, receipt := range r.Receipts {
		if receipt.Undoable {
			return !r.Undone
		}
	}
	return false
}
func (m *Model) recordAction(title string, receipts []mailbox.Receipt) error {
	if len(receipts) == 0 {
		return nil
	}
	m.history = append(m.history, account.ActionRecord{Title: title, At: time.Now(), Receipts: receipts})
	if len(m.history) > 30 {
		m.history = m.history[len(m.history)-30:]
	}
	return m.persistHistory()
}
func (m *Model) persistHistory() error {
	if !m.demo {
		return account.SaveHistory(m.email, m.history)
	}
	return nil
}
func (m *Model) toggleSelection(all bool) {
	m.mailRange = mailRange{}
	if m.batchSelection == nil {
		m.batchSelection = map[uint32]bool{}
	}
	if all {
		selectAll := len(m.batchSelection) != len(m.messages)
		m.batchSelection = map[uint32]bool{}
		if selectAll {
			for _, item := range m.messages {
				m.batchSelection[item.UID] = true
			}
		}
	} else if item, ok := m.selected(); ok {
		if m.batchSelection[item.UID] {
			delete(m.batchSelection, item.UID)
		} else {
			m.batchSelection[item.UID] = true
		}
	}
	m.setStatus(fmt.Sprintf("%d selected · Space toggle · * select page · Esc clear", len(m.batchSelection)), false)
}

// setLocalFlag updates every visible representation of a message. Gmail is
// synchronized by the command returned from flag/applyBatch; this local change
// is what makes flag actions feel immediate.
func (m *Model) setLocalFlag(uid uint32, flag mailbox.Flag, value bool) {
	var updated mailbox.Message
	found := false
	for i := range m.messages {
		if m.messages[i].UID != uid {
			continue
		}
		mailbox.SetMessageFlag(&m.messages[i], flag, value)
		updated = m.messages[i]
		found = true
		break
	}
	updateLetter := func(letter *mailbox.Letter) {
		if letter == nil {
			return
		}
		if letter.UID == uid || (found && sameMessage(letter.Message, updated)) {
			mailbox.SetMessageFlag(&letter.Message, flag, value)
		}
	}
	updateLetter(m.letter)
	updateLetter(m.thread.letter)
	for i := range m.thread.entries {
		if m.thread.entries[i].UID == uid || (found && sameMessage(m.thread.entries[i].Message, updated)) {
			mailbox.SetMessageFlag(&m.thread.entries[i].Message, flag, value)
		}
	}
}

func (m *Model) beginPendingFlag(uid uint32, flag mailbox.Flag, value bool) {
	if m.pendingFlagValues == nil {
		m.pendingFlagValues = make(map[pendingFlag]bool)
	}
	m.pendingFlagValues[pendingFlag{uid: uid, flag: flag}] = value
	m.setLocalFlag(uid, flag, value)
}

func (m *Model) finishPendingFlag(uid uint32, flag mailbox.Flag) {
	delete(m.pendingFlagValues, pendingFlag{uid: uid, flag: flag})
}

func (m *Model) applyPendingFlags(letter *mailbox.Letter) {
	if letter == nil {
		return
	}
	for pending, value := range m.pendingFlagValues {
		matches := letter.UID == pending.uid
		if !matches {
			for _, item := range m.messages {
				if item.UID == pending.uid && sameMessage(letter.Message, item) {
					matches = true
					break
				}
			}
		}
		if matches {
			mailbox.SetMessageFlag(&letter.Message, pending.flag, value)
		}
	}
}

func (m *Model) applyPendingFlagsToMessages() {
	for pending, value := range m.pendingFlagValues {
		for i := range m.messages {
			if m.messages[i].UID == pending.uid {
				mailbox.SetMessageFlag(&m.messages[i], pending.flag, value)
				break
			}
		}
	}
}

func (m *Model) beginPendingMove(selected []mailbox.Message, folder string) bool {
	if len(selected) == 0 {
		return false
	}
	if m.pendingMoves == nil {
		m.pendingMoves = make(map[uint32]pendingMove)
	}
	remove := make(map[uint32]bool, len(selected))
	for _, item := range selected {
		remove[item.UID] = true
	}
	current := uint32(0)
	if item, ok := m.selected(); ok {
		current = item.UID
	}
	removedCurrent := false
	kept := make([]mailbox.Message, 0, len(m.messages))
	removed := 0
	for i, item := range m.messages {
		if !remove[item.UID] {
			kept = append(kept, item)
			continue
		}
		if _, exists := m.pendingMoves[item.UID]; !exists {
			m.pendingMoves[item.UID] = pendingMove{message: item, folder: folder, index: i}
		}
		delete(m.batchSelection, item.UID)
		if item.UID == current {
			removedCurrent = true
		}
		removed++
	}
	if removed == 0 {
		return false
	}
	m.messages = kept
	m.total = max(0, m.total-removed)
	m.cursor = min(m.cursor, max(0, len(m.messages)-1))
	m.saveVisiblePage()
	return removedCurrent
}

func (m *Model) finishPendingMove(uid uint32) {
	delete(m.pendingMoves, uid)
}

func (m *Model) applyPendingMovesToMessages() {
	if len(m.pendingMoves) == 0 {
		return
	}
	kept := make([]mailbox.Message, 0, len(m.messages))
	for _, item := range m.messages {
		if pending, ok := m.pendingMoves[item.UID]; ok && pending.folder == m.folderPath() {
			m.total = max(0, m.total-1)
			continue
		}
		kept = append(kept, item)
	}
	m.messages = kept
	m.cursor = min(m.cursor, max(0, len(kept)-1))
}

func (m *Model) restorePendingMove(uid uint32) bool {
	pending, ok := m.pendingMoves[uid]
	if !ok {
		return false
	}
	delete(m.pendingMoves, uid)
	if pending.folder != m.folderPath() {
		return false
	}
	for _, item := range m.messages {
		if item.UID == uid {
			return false
		}
	}
	index := min(max(0, pending.index), len(m.messages))
	m.messages = append(m.messages, mailbox.Message{})
	copy(m.messages[index+1:], m.messages[index:])
	m.messages[index] = pending.message
	m.total++
	if len(m.messages) == 1 {
		m.cursor = 0
	} else if index <= m.cursor {
		m.cursor = min(m.cursor+1, len(m.messages)-1)
	}
	m.saveVisiblePage()
	return true
}

// settlePendingMutation releases optimistic state, restoring rejected edits.
// Accepted values come from provider results or the durable journal.
func (m *Model) settlePendingMutation(result actionResult) bool {
	switch result.kind {
	case mailbox.MutationFlag:
		if result.err != nil {
			m.setLocalFlag(result.uid, result.flag, result.before)
		}
		m.finishPendingFlag(result.uid, result.flag)
	case mailbox.MutationMove:
		if result.err != nil {
			return m.restorePendingMove(result.uid)
		}
		m.finishPendingMove(result.uid)
	}
	return false
}

func (m *Model) applyBatch(change mailbox.Mutation) tea.Cmd {
	m.mailRange = mailRange{}
	var selected []mailbox.Message
	for _, item := range m.messages {
		if m.batchSelection[item.UID] {
			selected = append(selected, item)
		}
	}
	if len(selected) == 0 {
		if item, ok := m.selected(); ok {
			selected = append(selected, item)
		}
	}
	if len(selected) == 0 {
		return nil
	}
	s := m.service
	change.Folder = m.folderPath()
	removedCurrent := false
	switch change.Kind {
	case mailbox.MutationFlag:
		for _, item := range selected {
			m.beginPendingFlag(item.UID, change.Flag, change.Value)
		}
	case mailbox.MutationMove:
		removedCurrent = m.beginPendingMove(selected, change.Folder)
	}
	if m.demo {
		if change.Kind == mailbox.MutationFlag || change.Kind == mailbox.MutationMove {
			m.setStatus("", false)
		} else {
			m.setStatus(fmt.Sprintf("Updating %d messages in background…", len(selected)), false)
		}
	}
	var render tea.Cmd
	if removedCurrent {
		render = m.preview()
	}
	if !m.demo {
		m.setStatus("Saving local operation…", false)
		return tea.Batch(m.offlineMutationCmd(change, selected), render)
	}
	return tea.Batch(m.batchMutationCmd(s, change, selected), render)
}

func (m *Model) batchMutationCmd(s mailbox.Service, change mailbox.Mutation, selected []mailbox.Message) tea.Cmd {
	return func() tea.Msg {
		result := batchResult{change: change, title: fmt.Sprintf("%s · %d messages", mutationTitle(change), len(selected)), kind: change.Kind}
		for _, item := range selected {
			change.Message = item
			before := mailbox.MessageFlagValue(item, change.Flag)
			r, err := mailbox.Apply(s, change)
			if err != nil {
				result.failures = append(result.failures, actionResult{uid: item.UID, kind: change.Kind, flag: change.Flag, value: change.Value, before: before, err: err})
				continue
			}
			result.results = append(result.results, actionResult{uid: item.UID, kind: change.Kind, flag: change.Flag, value: change.Value, before: before, receipt: &r})
		}
		return result
	}
}

func mutationTitle(change mailbox.Mutation) string {
	switch change.Kind {
	case mailbox.MutationMove:
		return "Move to " + change.Destination
	case mailbox.MutationLabel:
		if change.Value {
			return "Add label " + change.Label
		}
		return "Remove label " + change.Label
	case mailbox.MutationFlag:
		if change.Flag == mailbox.FlagSeen {
			if change.Value {
				return "Mark read"
			}
			return "Mark unread"
		}
		if change.Value {
			return "Star"
		}
		return "Unstar"
	}
	return "Update mail"
}
func (m *Model) acceptBatch(v batchResult) tea.Cmd {
	refreshAfterFlags := m.syncing && v.kind == mailbox.MutationFlag && len(v.results) > 0
	missing := 0
	var failures []actionResult
	m.busy = false
	var receipts []mailbox.Receipt
	for _, result := range v.results {
		if result.receipt != nil {
			receipts = append(receipts, *result.receipt)
		}
		if result.kind == mailbox.MutationFlag {
			m.setLocalFlag(result.uid, result.flag, result.value)
		}
		m.settlePendingMutation(result)
		delete(m.batchSelection, result.uid)
	}
	for _, failure := range v.failures {
		if failure.kind == mailbox.MutationMove && errors.Is(failure.err, mailbox.ErrMessageGone) {
			// The server confirms this cached row has already left the folder.
			// Restoring it would invite the same failed operation indefinitely.
			m.finishPendingMove(failure.uid)
			delete(m.batchSelection, failure.uid)
			missing++
			continue
		}
		failures = append(failures, failure)
		if m.settlePendingMutation(failure) {
			if m.batchSelection == nil {
				m.batchSelection = map[uint32]bool{}
			}
			m.batchSelection[failure.uid] = true
		}
	}
	m.cursor = min(m.cursor, max(0, len(m.messages)-1))
	m.saveVisiblePage()
	historyErr := m.recordAction(v.title, receipts)
	status := fmt.Sprintf("%d updated", len(v.results))
	if missing > 0 {
		status += fmt.Sprintf(" · %d already moved; refreshing", missing)
	}
	if canUndo(account.ActionRecord{Receipts: receipts}) {
		status += " · z undo"
	}
	if len(failures) > 0 {
		if v.kind == mailbox.MutationFlag || v.kind == mailbox.MutationMove {
			status += fmt.Sprintf(" · %d restored: %s", len(failures), failures[0].err)
		} else {
			status += fmt.Sprintf(" · %d failed: %s", len(failures), failures[0].err)
		}
	}
	if historyErr != nil {
		status += " · history not saved: " + historyErr.Error()
	}
	m.setStatus(status, len(failures) > 0 || historyErr != nil)
	if text := m.changeToast(v.change, len(v.results)); text != "" && len(v.results) > 0 && len(failures) == 0 && historyErr == nil && missing == 0 {
		if canUndo(account.ActionRecord{Receipts: receipts}) {
			text += " · z undo"
		}
		m.setStatus("", false)
		m.toast(text, toastDone)
	}
	if refreshAfterFlags || missing > 0 {
		return m.load()
	}
	return nil
}
func (m *Model) undoAction(index int) tea.Cmd {
	if index < 0 && !m.demo {
		if cmd := m.undoJournalOperation(""); cmd != nil {
			return cmd
		}
	}
	if m.busy || m.syncing || !m.online || len(m.pendingMoves) > 0 || len(m.pendingFlagValues) > 0 {
		m.setStatus("Reconnect and wait for pending work before undo", true)
		return nil
	}
	if index < 0 {
		index = len(m.history) - 1
		for index >= 0 && !canUndo(m.history[index]) {
			index--
		}
	}
	if index < 0 || index >= len(m.history) {
		m.setStatus("Nothing to undo", false)
		return nil
	}
	record := m.history[index]
	if record.Undone {
		return nil
	}
	m.busy = true
	s := m.service
	m.setStatus("Undoing…", false)
	return func() tea.Msg {
		r := undoResult{index: index}
		for i := len(record.Receipts) - 1; i >= 0; i-- {
			receipt := record.Receipts[i]
			if err := mailbox.Undo(s, receipt); err != nil {
				r.remaining = append([]mailbox.Receipt{receipt}, r.remaining...)
				r.failures = append(r.failures, err.Error())
			}
		}
		return r
	}
}
func (m *Model) acceptUndo(v undoResult) tea.Cmd {
	m.busy = false
	if v.index < 0 || v.index >= len(m.history) {
		return nil
	}
	m.history[v.index].Undone = len(v.remaining) == 0
	m.history[v.index].Receipts = v.remaining
	if len(v.failures) > 0 {
		m.history[v.index].Note = strings.Join(v.failures, "; ")
		m.setStatus("Some changes could not be undone: "+v.failures[0], true)
	} else {
		m.setStatus("", false)
		m.toast("Undone", toastUndo)
	}
	if err := m.persistHistory(); err != nil {
		m.setStatus(m.status+" · history not saved: "+err.Error(), true)
	}
	m.connectionNotice = m.status
	// A refresh re-resolves UIDs and invalidates the current summary after move.
	return m.load()
}

// historyMenu lists queued local operations, newest first, then the changes
// already made at the provider.
func historyMenu() menuSpec {
	return menuSpec{
		title: "Recent actions",
		hints: hints(keyHint{"Enter", "undo/cancel"}, keyHint{"r", "resolve reviewed operation"}, keyHint{"Esc", "back"}),
		items: Model.historyItems,
		choose: func(m *Model, item menuItem) tea.Cmd {
			m.menu = overlay{}
			if strings.HasPrefix(item.id, journalItemPrefix) {
				return m.undoJournalOperation(item.id)
			}
			index, _ := strconv.Atoi(item.id)
			return m.undoAction(index)
		},
		key: func(m *Model, key string) tea.Cmd {
			item, ok := m.menuSelection()
			if key == "r" && ok && strings.HasPrefix(item.id, journalItemPrefix) {
				return m.acknowledgeJournalOperation(item.id)
			}
			return nil
		},
	}
}

func (m Model) historyItems() []menuItem {
	items := m.queuedHistoryItems()
	for i := len(m.history) - 1; i >= 0; i-- {
		r := m.history[i]
		state := "Enter to undo"
		if r.Undone {
			state = "Undone"
		} else if !canUndo(r) {
			state = "Undo unavailable"
		}
		if r.Note != "" {
			state = r.Note
		}
		items = append(items, menuItem{strconv.Itoa(i), r.At.Format("15:04"), r.Title, state, "z"})
	}
	return items
}
