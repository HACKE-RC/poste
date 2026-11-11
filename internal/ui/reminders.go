package ui

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/account"
	"poste/internal/mailbox"
	"poste/internal/notify"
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

func (m *Model) openReminderPicker(kind account.ReminderKind) {
	message, ok := m.selected()
	if !ok {
		m.setStatus("Select a message first", true)
		return
	}
	key, folder := m.email, m.folderPath()
	if message.Source != nil {
		key, folder, message = message.Source.Account, message.Source.Folder, message.Source.Message
	}
	if _, err := account.ReminderMessageKey(key, folder, message); err != nil {
		m.setStatus(err.Error(), true)
		return
	}
	m.reminders.target = &account.Reminder{Account: key, Folder: folder, Message: message, Kind: kind}
	m.openMenu("reminder-times")
}

func (m *Model) openReminderList() {
	if err := m.loadReminders(); err != nil {
		m.setStatus("Could not load local reminders: "+err.Error(), true)
		return
	}
	m.openMenu("reminders")
}

func (m Model) reminderMenuItems() []menuItem {
	switch m.menu.kind {
	case "reminders":
		var records []account.Reminder
		for _, r := range m.reminders.records {
			if m.reminderInAccount(r) && r.State != account.ReminderCanceled {
				records = append(records, r)
			}
		}
		sort.Slice(records, func(i, j int) bool { return records[i].Due.Before(records[j].Due) })
		var items []menuItem
		for _, r := range records {
			title := r.Message.Subject
			if title == "" {
				title = "(no subject)"
			}
			detail := r.Account + " · " + string(r.Kind) + " · " + reminderDescription(r, time.Now())
			items = append(items, menuItem{r.ID, "THIS DEVICE", title, detail, r.Due.Local().Format("Jan 2 15:04")})
		}
		return items
	case "reminder-times":
		now := time.Now()
		var items []menuItem
		for _, preset := range []struct{ id, title string }{{"1h", "In one hour"}, {"3h", "In three hours"}, {"tomorrow", "Tomorrow at 09:00"}, {"week", "In one week at 09:00"}} {
			due, _ := reminderDeadline(preset.id, now)
			items = append(items, menuItem{preset.id, "LOCAL TIME", preset.title, due.Format("Monday, 2 January 2006 at 15:04 MST"), ""})
		}
		return append(items, menuItem{"custom", "LOCAL TIME", "Choose date and time…", "Enter YYYY-MM-DD HH:MM in your local time zone", ""})
	case "reminder-actions":
		if m.reminders.target == nil {
			return nil
		}
		r := *m.reminders.target
		title, detail := "Dismiss reminder", "Stop this local reminder; the provider mailbox is unchanged"
		if r.Kind == account.ReminderSnooze && r.Hidden(time.Now()) {
			title, detail = "Unsnooze now", "Show the message in Poste now; cancel this deadline"
		}
		openTitle := "Open message"
		if r.Hidden(time.Now()) {
			openTitle = "Unsnooze and open message"
		}
		return []menuItem{{"open", "THIS DEVICE", openTitle, "Open the original account and message", ""}, {"cancel", "THIS DEVICE", title, detail, "x"}, {"reschedule", "THIS DEVICE", "Reschedule…", "Choose a new deadline on this device", ""}}
	}
	return nil
}

func reminderDescription(r account.Reminder, now time.Time) string {
	if now.Before(r.Due) {
		if r.Kind == account.ReminderSnooze {
			return "hidden only in Poste until " + r.Due.Local().Format("Jan 2 15:04 MST")
		}
		return "mail stays visible · due " + r.Due.Local().Format("Jan 2 15:04 MST")
	}
	if r.Error != "" {
		return "due · notification failed, retry pending: " + r.Error
	}
	if r.DeliveryDisabled {
		return "due · notifications disabled · mail is visible"
	}
	if r.State == account.ReminderNotified {
		return "due · desktop notification delivered"
	}
	return "due · mail is visible · awaiting local worker notification"
}

func (m *Model) chooseReminderItem(id string) tea.Cmd {
	switch m.menu.kind {
	case "reminders":
		for _, r := range m.reminders.records {
			if r.ID == id {
				copy := r
				m.reminders.target = &copy
				m.openMenu("reminder-actions")
				return nil
			}
		}
	case "reminder-times":
		if id == "custom" {
			m.openMenu("edit-reminder-time")
			m.menu.filter.Prompt = "When: "
			m.menu.filter.Placeholder = "YYYY-MM-DD HH:MM"
			m.menu.filter.CharLimit = 40
			m.menu.filter.SetValue(time.Now().Add(time.Hour).Format("2006-01-02 15:04"))
			m.menu.filter.CursorEnd()
			return m.menu.filter.Focus()
		}
		due, err := reminderDeadline(id, time.Now())
		if err != nil {
			m.setStatus(err.Error(), true)
			return nil
		}
		return m.saveReminder(due, time.Now())
	case "reminder-actions":
		if id == "open" && m.reminders.target != nil {
			r := *m.reminders.target
			var refresh tea.Cmd
			if r.Hidden(time.Now()) {
				refresh = m.chooseReminderItem("cancel")
				if m.menu.kind != "reminders" {
					return refresh
				}
			}
			m.menu = overlay{}
			return tea.Batch(refresh, m.acceptNotificationTarget(&notify.Target{AccountID: r.Account, Folder: r.Folder, Message: r.Message}))
		}
		if id == "reschedule" {
			m.openMenu("reminder-times")
			return nil
		}
		if id == "cancel" && m.reminders.target != nil {
			r := *m.reminders.target
			if m.demo {
				for i := range m.reminders.records {
					if m.reminders.records[i].ID == r.ID {
						m.reminders.records[i].State = account.ReminderCanceled
					}
				}
			} else if err := account.CancelReminder(r.ID, time.Now()); err != nil {
				m.setStatus("Could not cancel reminder: "+err.Error(), true)
				return nil
			}
			if err := m.loadReminders(); err != nil {
				m.setStatus("Reminder canceled, but could not reload: "+err.Error(), true)
				return nil
			}
			m.openMenu("reminders")
			m.setStatus("Local reminder canceled · mail is visible", false)
			return m.refreshReminderPresentation(time.Now())
		}
	}
	return nil
}

func (m *Model) saveReminder(due, now time.Time) tea.Cmd {
	if m.reminders.target == nil {
		return nil
	}
	r := *m.reminders.target
	var err error
	if m.demo {
		key, keyErr := account.ReminderMessageKey(r.Account, r.Folder, r.Message)
		if keyErr != nil {
			m.setStatus(keyErr.Error(), true)
			return nil
		}
		r.ID, r.Due, r.State = string(r.Kind)+":"+key, due, account.ReminderScheduled
		r.Error, r.DeliveryDisabled = "", false
		found := false
		for i := range m.reminders.records {
			if m.reminders.records[i].ID == r.ID {
				m.reminders.records[i], found = r, true
			}
		}
		if !found {
			m.reminders.records = append(m.reminders.records, r)
		}
	} else if r.ID != "" {
		err = account.RescheduleReminder(r.ID, due, now)
	} else {
		_, err = account.ScheduleReminder(r.Account, r.Folder, r.Message, r.Kind, due, now)
	}
	if err != nil {
		m.setStatus("Could not save reminder: "+err.Error(), true)
		return nil
	}
	if err := m.loadReminders(); err != nil {
		m.setStatus("Reminder saved, but could not reload: "+err.Error(), true)
		return nil
	}
	m.menu = overlay{}
	verb := "Follow-up reminder"
	if r.Kind == account.ReminderSnooze {
		verb = "Snoozed"
	}
	m.setStatus(verb+" until "+due.Local().Format("Jan 2 15:04 MST")+" · this device only", false)
	if m.demo {
		m.setStatus("Demo reminder · this session only · "+due.Local().Format("Jan 2 15:04 MST"), false)
	}
	return m.refreshReminderPresentation(now)
}

func reminderDeadline(value string, now time.Time) (time.Time, error) {
	switch value {
	case "1h":
		return now.Add(time.Hour), nil
	case "3h":
		return now.Add(3 * time.Hour), nil
	case "tomorrow", "week":
		days := 1
		if value == "week" {
			days = 7
		}
		day := now.AddDate(0, 0, days)
		return time.Date(day.Year(), day.Month(), day.Day(), 9, 0, 0, 0, now.Location()), nil
	}
	value = strings.TrimSpace(value)
	const layout = "2006-01-02 15:04"
	due, err := time.ParseInLocation(layout, value, now.Location())
	if err != nil || due.Format(layout) != value {
		return time.Time{}, errors.New("use YYYY-MM-DD HH:MM in local time; that date/time does not exist")
	}
	// Reject a repeated DST hour rather than quietly picking either occurrence.
	for _, delta := range []time.Duration{-2 * time.Hour, -time.Hour, -30 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour} {
		if due.Add(delta).In(now.Location()).Format(layout) == value {
			return time.Time{}, errors.New("that local time occurs twice when clocks change; choose an unambiguous time")
		}
	}
	if !due.After(now) {
		return time.Time{}, errors.New("choose a future date and time")
	}
	return due, nil
}

func (m *Model) reminderMenuKey(k tea.KeyMsg) (tea.Cmd, bool) {
	if m.menu.kind == "edit-reminder-time" {
		switch k.String() {
		case "esc":
			m.openMenu("reminder-times")
			return nil, true
		case "enter":
			now := time.Now()
			due, err := reminderDeadline(m.menu.filter.Value(), now)
			if err != nil {
				m.setStatus(err.Error(), true)
				return nil, true
			}
			return m.saveReminder(due, now), true
		default:
			var cmd tea.Cmd
			m.menu.filter, cmd = m.menu.filter.Update(k)
			return cmd, true
		}
	}
	if m.menu.kind == "reminder-actions" && k.String() == "x" {
		return m.chooseReminderItem("cancel"), true
	}
	if m.menu.kind == "reminders" && k.String() == "x" && !m.menu.editing {
		items := m.menuItems()
		if len(items) > 0 {
			m.chooseReminderItem(items[min(m.menu.cursor, len(items)-1)].id)
			return m.chooseReminderItem("cancel"), true
		}
		return nil, true
	}
	return nil, false
}

func (m Model) reminderMenuTitle() string {
	switch m.menu.kind {
	case "reminders":
		return "Reminders · this device"
	case "reminder-actions":
		return "Manage local reminder"
	case "reminder-times", "edit-reminder-time":
		if m.reminders.target != nil && m.reminders.target.Kind == account.ReminderSnooze {
			return "Snooze · this device only"
		}
		return "Follow-up · this device only"
	}
	return ""
}

func (m Model) reminderMenuContext() string {
	switch m.menu.kind {
	case "reminders":
		return "Local schedules · not synced to Gmail or Outlook"
	case "reminder-actions":
		if m.reminders.target != nil {
			return m.reminders.target.Message.Subject
		}
	case "reminder-times", "edit-reminder-time":
		if m.reminders.target != nil && m.reminders.target.Kind == account.ReminderSnooze {
			return "Hide in Poste until due · provider mailbox unchanged"
		}
		return "Remind me later · mail stays visible"
	}
	return ""
}

func (m Model) reminderMenuKeys() []keyHint {
	switch m.menu.kind {
	case "reminders":
		return []keyHint{{"Enter", "manage"}, {"x", "cancel / unsnooze"}, {"/", "filter"}, {"Esc", "back"}}
	case "reminder-actions":
		return []keyHint{{"Enter", "choose"}, {"x", "cancel / unsnooze"}, {"Esc", "back"}}
	case "reminder-times":
		return []keyHint{{"Enter", "select"}, {"↑/↓", "choose"}, {"Esc", "back"}, {"", "local time"}}
	case "edit-reminder-time":
		return []keyHint{{"Enter", "save"}, {"Esc", "back"}, {"", "YYYY-MM-DD HH:MM, local time"}}
	}
	return nil
}
