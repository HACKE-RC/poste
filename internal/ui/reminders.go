package ui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
)

// Reminder menus retain Poste's calm reading-room treatment: semantic theme
// roles, border-only overlays, terminal monospace, and one-cell spacing. Deadline
// and device-only scope lead; notification state is secondary, never hidden.
type reminderState struct {
	records     []account.Reminder
	raw         []mailbox.Message
	hidden      map[string]bool
	pageKey     string
	target      *account.Reminder
	lastSummary string
}

type reminderTick time.Time

func (m Model) reminderTimer() tea.Cmd {
	return tea.Tick(15*time.Second, func(now time.Time) tea.Msg { return reminderTick(now) })
}

func (m *Model) loadReminders() error {
	if m.demo {
		return nil
	}
	records, err := account.ReminderRecords("")
	if err != nil {
		return err
	}
	m.reminders.records = records
	return nil
}

func (m *Model) reminderPageMessages(messages []mailbox.Message) []mailbox.Message {
	if err := m.loadReminders(); err != nil {
		m.setStatus("Could not load local reminders: "+err.Error(), true)
	}
	return m.setReminderPage(messages, time.Now())
}

func (m *Model) setReminderPage(messages []mailbox.Message, now time.Time) []mailbox.Message {
	m.reminders.raw = append([]mailbox.Message(nil), messages...)
	m.reminders.pageKey = m.pageKey()
	visible := account.FilterReminders(messages, m.email, m.folderPath(), m.reminders.records, now)
	m.reminders.hidden = nil
	if len(visible) != len(messages) {
		seen := make(map[string]bool, len(visible))
		for _, message := range visible {
			seen[m.reminderRowKey(message)] = true
		}
		m.reminders.hidden = make(map[string]bool, len(messages)-len(visible))
		for _, message := range messages {
			key := m.reminderRowKey(message)
			if !seen[key] {
				m.reminders.hidden[key] = true
			}
		}
	}
	return append([]mailbox.Message(nil), visible...)
}

func (m Model) reminderRowKey(message mailbox.Message) string {
	key, err := account.ReminderMessageKey(m.email, m.folderPath(), message)
	if err != nil {
		return fmt.Sprintf("%d:%d", message.Validity, message.UID)
	}
	return key
}

// reminderCacheMessages merges current flag/move edits into the retained source
// page. Hidden rows must not disappear from disk just because another row changed.
func (m Model) reminderCacheMessages() []mailbox.Message {
	if len(m.reminders.hidden) == 0 || m.reminders.pageKey != m.pageKey() {
		return m.messages
	}
	current := make(map[string]mailbox.Message, len(m.messages))
	for _, message := range m.messages {
		current[m.reminderRowKey(message)] = message
	}
	merged := make([]mailbox.Message, 0, len(m.reminders.raw))
	for _, original := range m.reminders.raw {
		key := m.reminderRowKey(original)
		if changed, ok := current[key]; ok {
			merged = append(merged, changed)
			delete(current, key)
		} else if m.reminders.hidden[key] {
			merged = append(merged, original)
		}
	}
	for _, message := range m.messages {
		if _, ok := current[m.reminderRowKey(message)]; ok {
			merged = append(merged, message)
		}
	}
	return merged
}

func (m *Model) refreshReminderPresentation(now time.Time) tea.Cmd {
	if m.reminders.pageKey != m.pageKey() {
		return nil
	}
	selected, hadSelection := m.selected()
	before := ""
	if hadSelection {
		before = m.reminderRowKey(selected)
	}
	raw := m.reminderCacheMessages()
	m.messages = m.setReminderPage(raw, now)
	m.applyOfflineOperations()
	m.applyPendingFlagsToMessages()
	m.applyPendingMovesToMessages()
	m.cursor = min(m.cursor, max(0, len(m.messages)-1))
	for i, message := range m.messages {
		if m.reminderRowKey(message) == before {
			m.cursor = i
			break
		}
	}
	m.ensureVisible()
	after, hasSelection := m.selected()
	if hadSelection != hasSelection || hasSelection && m.reminderRowKey(after) != before {
		return m.preview()
	}
	return nil
}

func (m *Model) acceptReminderTick(v reminderTick) tea.Cmd {
	if err := m.loadReminders(); err != nil {
		m.setStatus("Could not load local reminders: "+err.Error(), true)
		return m.reminderTimer()
	}
	var refresh tea.Cmd
	if m.mode == modeMail {
		refresh = m.refreshReminderPresentation(time.Time(v))
	}
	summary := m.reminderSummaryAt(time.Time(v))
	if summary != "" && summary != m.reminders.lastSummary {
		m.setStatus(summary+" · open Reminders to review", false)
	}
	m.reminders.lastSummary = summary
	return tea.Batch(refresh, m.reminderTimer())
}

func (m Model) reminderSummary() string {
	return m.reminderSummaryAt(time.Now())
}

func (m Model) reminderSummaryAt(now time.Time) string {
	due, snoozed, disabled, failed := 0, 0, 0, 0
	for _, r := range m.reminders.records {
		if !m.reminderInAccount(r) || r.State == account.ReminderCanceled {
			continue
		}
		if r.Hidden(now) {
			snoozed++
		}
		if !now.Before(r.Due) {
			due++
			if r.DeliveryDisabled {
				disabled++
			}
			if r.Error != "" {
				failed++
			}
		}
	}
	if due > 0 {
		text := fmt.Sprintf("%d local reminder(s) due", due)
		if disabled > 0 {
			text += " · notifications disabled"
		} else if failed > 0 {
			text += " · notification retry pending"
		}
		return text
	}
	if snoozed > 0 {
		return fmt.Sprintf("%d snoozed on this device", snoozed)
	}
	return ""
}

func (m Model) reminderInAccount(r account.Reminder) bool {
	return m.email == allAccountsKey || strings.EqualFold(m.email, r.Account)
}
