package ui

import (
	"fmt"
	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/account"
	"poste/internal/mailbox"
	"strconv"
	"strings"
	"time"
)

type batchResult struct {
	title    string
	kind     string
	results  []actionResult
	failures []actionResult
}
type undoResult struct {
	index     int
	remaining []mailbox.Receipt
	failures  []string
}

func actionNotice(title string, r *mailbox.Receipt) string {
	if r != nil && r.Undoable {
		return title + " · z undo"
	}
	return title + " · undo unavailable"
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

func messageFlagValue(item mailbox.Message, flag string) bool {
	if flag == `\Seen` {
		return !item.Unread
	}
	return item.Starred
}

func setMessageFlag(item *mailbox.Message, flag string, value bool) {
	if flag == `\Seen` {
		item.Unread = !value
	} else {
		item.Starred = value
	}
}

// setLocalFlag updates every visible representation of a message. Gmail is
// synchronized by the command returned from flag/applyBatch; this local change
// is what makes flag actions feel immediate.
func (m *Model) setLocalFlag(uid uint32, flag string, value bool) {
	var updated mailbox.Message
	found := false
	for i := range m.messages {
		if m.messages[i].UID != uid {
			continue
		}
		setMessageFlag(&m.messages[i], flag, value)
		updated = m.messages[i]
		found = true
		break
	}
	updateLetter := func(letter *mailbox.Letter) {
		if letter == nil {
			return
		}
		if letter.UID == uid || (found && sameMessage(letter.Message, updated)) {
			setMessageFlag(&letter.Message, flag, value)
		}
	}
	updateLetter(m.letter)
	updateLetter(m.thread.letter)
}

func (m *Model) beginPendingFlag(uid uint32, flag string, value bool) {
	if m.pendingFlagValues == nil {
		m.pendingFlagValues = make(map[pendingFlag]bool)
	}
	m.pendingFlagValues[pendingFlag{uid: uid, flag: flag}] = value
	m.setLocalFlag(uid, flag, value)
}

func (m *Model) finishPendingFlag(uid uint32, flag string) {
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
			setMessageFlag(&letter.Message, pending.flag, value)
		}
	}
}

func (m *Model) applyBatch(change mailbox.Mutation) tea.Cmd {
	m.mailRange = mailRange{}
	if m.busy || !m.online || m.syncing {
		m.setStatus("Wait for Gmail before changing messages", true)
		return nil
	}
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
	if change.Kind == "flag" {
		for _, item := range selected {
			m.beginPendingFlag(item.UID, change.Flag, change.Value)
		}
	}
	m.busy = true
	m.setStatus(fmt.Sprintf("Updating %d messages in background…", len(selected)), false)
	return func() tea.Msg {
		result := batchResult{title: fmt.Sprintf("%s · %d messages", mutationTitle(change), len(selected)), kind: change.Kind}
		for _, item := range selected {
			change.Message = item
			before := messageFlagValue(item, change.Flag)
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
	case "move":
		return "Move to " + change.Destination
	case "label":
		if change.Value {
			return "Add label " + change.Label
		}
		return "Remove label " + change.Label
	case "flag":
		if change.Flag == `\Seen` {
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
	m.busy = false
	var receipts []mailbox.Receipt
	for _, result := range v.results {
		if result.receipt != nil {
			receipts = append(receipts, *result.receipt)
		}
		for i, item := range m.messages {
			if item.UID != result.uid {
				continue
			}
			if result.kind == "move" {
				m.messages = append(m.messages[:i], m.messages[i+1:]...)
				m.total--
			} else if result.kind == "flag" {
				m.setLocalFlag(result.uid, result.flag, result.value)
				m.finishPendingFlag(result.uid, result.flag)
			}
			break
		}
		delete(m.batchSelection, result.uid)
	}
	for _, failure := range v.failures {
		if failure.kind == "flag" {
			m.setLocalFlag(failure.uid, failure.flag, failure.before)
			m.finishPendingFlag(failure.uid, failure.flag)
		}
	}
	m.cursor = min(m.cursor, max(0, len(m.messages)-1))
	m.saveVisiblePage()
	historyErr := m.recordAction(v.title, receipts)
	status := fmt.Sprintf("%d updated", len(v.results))
	if canUndo(account.ActionRecord{Receipts: receipts}) {
		status += " · z undo"
	}
	if len(v.failures) > 0 {
		if v.kind == "flag" {
			status += fmt.Sprintf(" · %d restored: %s", len(v.failures), v.failures[0].err)
		} else {
			status += fmt.Sprintf(" · %d failed: %s", len(v.failures), v.failures[0].err)
		}
	}
	if historyErr != nil {
		status += " · history not saved: " + historyErr.Error()
	}
	m.setStatus(status, len(v.failures) > 0 || historyErr != nil)
	if v.kind == "move" {
		return m.preview()
	}
	return nil
}
func (m *Model) undoAction(index int) tea.Cmd {
	if m.busy || m.syncing || !m.online {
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
		m.setStatus("Undone", false)
	}
	if err := m.persistHistory(); err != nil {
		m.setStatus(m.status+" · history not saved: "+err.Error(), true)
	}
	m.connectionNotice = m.status
	// A refresh re-resolves UIDs and invalidates the current summary after move.
	return m.load()
}
func (m Model) historyItems() []menuItem {
	var items []menuItem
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
