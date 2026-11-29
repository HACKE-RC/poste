package ui

import (
	"errors"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/notify"
)

// The reminder popups act on Model.reminders.target: the reminder being
// scheduled, rescheduled or managed.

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
	m.openMenu(menuReminderTimes)
}

func (m *Model) openReminderList() {
	if err := m.loadReminders(); err != nil {
		m.setStatus("Could not load local reminders: "+err.Error(), true)
		return
	}
	m.openMenu(menuReminders)
}

func quietContext(text func(Model) string) func(Model, int) string {
	return func(m Model, width int) string {
		if line := text(m); line != "" {
			return themeStyles().quiet.Render(m.clip(line, width))
		}
		return ""
	}
}

// remindersMenu lists this device's reminders, soonest first.
func remindersMenu() menuSpec {
	return menuSpec{
		title:   "Reminders · this device",
		context: quietContext(func(Model) string { return "Local schedules · not synced to Gmail or Outlook" }),
		hints:   hints(keyHint{"Enter", "manage"}, keyHint{"x", "cancel / unsnooze"}, keyHint{"/", "filter"}, keyHint{"Esc", "back"}),
		items:   Model.reminderItems,
		choose: func(m *Model, item menuItem) tea.Cmd {
			m.manageReminder(item.id)
			return nil
		},
		key: func(m *Model, key string) tea.Cmd {
			item, ok := m.menuSelection()
			if key != "x" || !ok || !m.manageReminder(item.id) {
				return nil
			}
			return m.cancelReminder()
		},
	}
}

func (m Model) reminderItems() []menuItem {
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

// manageReminder opens the actions for one reminder. It reports false when
// the reminder is no longer known.
func (m *Model) manageReminder(id string) bool {
	for _, r := range m.reminders.records {
		if r.ID == id {
			target := r
			m.reminders.target = &target
			m.openMenu(menuReminderActions)
			return true
		}
	}
	return false
}

func reminderActionsMenu() menuSpec {
	return menuSpec{
		title: "Manage local reminder",
		context: quietContext(func(m Model) string {
			if m.reminders.target == nil {
				return ""
			}
			return m.reminders.target.Message.Subject
		}),
		hints:  hints(keyHint{"Enter", "choose"}, keyHint{"x", "cancel / unsnooze"}, keyHint{"Esc", "back"}),
		items:  Model.reminderActionItems,
		choose: (*Model).chooseReminderAction,
		key: func(m *Model, key string) tea.Cmd {
			if key == "x" {
				return m.cancelReminder()
			}
			return nil
		},
	}
}

func (m Model) reminderActionItems() []menuItem {
	if m.reminders.target == nil {
		return nil
	}
	r := *m.reminders.target
	hidden := r.Hidden(time.Now())
	cancelTitle, cancelDetail := "Dismiss reminder", "Stop this local reminder; the provider mailbox is unchanged"
	if r.Kind == account.ReminderSnooze && hidden {
		cancelTitle, cancelDetail = "Unsnooze now", "Show the message in Poste now; cancel this deadline"
	}
	openTitle := "Open message"
	if hidden {
		openTitle = "Unsnooze and open message"
	}
	return []menuItem{
		{"open", "THIS DEVICE", openTitle, "Open the original account and message", ""},
		{"cancel", "THIS DEVICE", cancelTitle, cancelDetail, "x"},
		{"reschedule", "THIS DEVICE", "Reschedule…", "Choose a new deadline on this device", ""},
	}
}

func (m *Model) chooseReminderAction(item menuItem) tea.Cmd {
	switch item.id {
	case "open":
		return m.openReminderMessage()
	case "cancel":
		return m.cancelReminder()
	case "reschedule":
		m.openMenu(menuReminderTimes)
	}
	return nil
}

// openReminderMessage shows the reminder's message. A snoozed message is
// unsnoozed first, since it is hidden from the list it would open in.
func (m *Model) openReminderMessage() tea.Cmd {
	if m.reminders.target == nil {
		return nil
	}
	r := *m.reminders.target
	var refresh tea.Cmd
	if r.Hidden(time.Now()) {
		refresh = m.cancelReminder()
		if m.menu.kind != menuReminders {
			return refresh // the cancel failed and said why
		}
	}
	m.menu = overlay{}
	return tea.Batch(refresh, m.acceptNotificationTarget(&notify.Target{AccountID: r.Account, Folder: r.Folder, Message: r.Message}))
}

// cancelReminder cancels the target reminder and returns to the list.
func (m *Model) cancelReminder() tea.Cmd {
	if m.reminders.target == nil {
		return nil
	}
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
	m.openMenu(menuReminders)
	m.setStatus("Local reminder canceled · mail is visible", false)
	return m.refreshReminderPresentation(time.Now())
}

// The deadline popups: presets, then a prompt for any other time.

func reminderTimesTitle(m Model) string {
	if m.reminders.target != nil && m.reminders.target.Kind == account.ReminderSnooze {
		return "Snooze · this device only"
	}
	return "Follow-up · this device only"
}

func reminderTimesContext(m Model) string {
	if m.reminders.target != nil && m.reminders.target.Kind == account.ReminderSnooze {
		return "Hide in Poste until due · provider mailbox unchanged"
	}
	return "Remind me later · mail stays visible"
}

func reminderTimesMenu() menuSpec {
	return menuSpec{
		heading: reminderTimesTitle,
		context: quietContext(reminderTimesContext),
		hints:   hints(keyHint{"Enter", "select"}, keyHint{"↑/↓", "choose"}, keyHint{"Esc", "back"}, keyHint{"", "local time"}),
		items:   func(Model) []menuItem { return reminderTimeItems(time.Now()) },
		choose:  (*Model).chooseReminderTime,
	}
}

func reminderTimeItems(now time.Time) []menuItem {
	presets := []struct{ id, title string }{
		{"1h", "In one hour"},
		{"3h", "In three hours"},
		{"tomorrow", "Tomorrow at 09:00"},
		{"week", "In one week at 09:00"},
	}
	var items []menuItem
	for _, preset := range presets {
		due, _ := reminderDeadline(preset.id, now)
		items = append(items, menuItem{preset.id, "LOCAL TIME", preset.title, due.Format("Monday, 2 January 2006 at 15:04 MST"), ""})
	}
	return append(items, menuItem{"custom", "LOCAL TIME", "Choose date and time…", "Enter YYYY-MM-DD HH:MM in your local time zone", ""})
}

func (m *Model) chooseReminderTime(item menuItem) tea.Cmd {
	now := time.Now()
	if item.id == "custom" {
		m.openMenu(menuEditReminderTime)
		m.menu.filter.Prompt = "When: "
		m.menu.filter.Placeholder = "YYYY-MM-DD HH:MM"
		m.menu.filter.CharLimit = 40
		m.menu.filter.SetValue(now.Add(time.Hour).Format("2006-01-02 15:04"))
		m.menu.filter.CursorEnd()
		return m.menu.filter.Focus()
	}
	due, err := reminderDeadline(item.id, now)
	if err != nil {
		m.setStatus(err.Error(), true)
		return nil
	}
	return m.saveReminder(due, now)
}

func reminderTimePrompt() menuSpec {
	return menuSpec{
		heading: reminderTimesTitle,
		context: quietContext(reminderTimesContext),
		hints:   hints(keyHint{"Enter", "save"}, keyHint{"Esc", "back"}, keyHint{"", "YYYY-MM-DD HH:MM, local time"}),
		parent:  menuReminderTimes,
		save: func(m *Model) tea.Cmd {
			now := time.Now()
			due, err := reminderDeadline(m.menu.filter.Value(), now)
			if err != nil {
				m.setStatus(err.Error(), true)
				return nil
			}
			return m.saveReminder(due, now)
		},
	}
}

func (m *Model) saveReminder(due, now time.Time) tea.Cmd {
	if m.reminders.target == nil {
		return nil
	}
	r := *m.reminders.target
	if m.demo {
		if err := m.saveDemoReminder(r, due); err != nil {
			m.setStatus(err.Error(), true)
			return nil
		}
	} else {
		var err error
		if r.ID != "" {
			err = account.RescheduleReminder(r.ID, due, now)
		} else {
			_, err = account.ScheduleReminder(r.Account, r.Folder, r.Message, r.Kind, due, now)
		}
		if err != nil {
			m.setStatus("Could not save reminder: "+err.Error(), true)
			return nil
		}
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

// saveDemoReminder keeps the reminder in memory only, replacing an earlier
// one for the same message.
func (m *Model) saveDemoReminder(r account.Reminder, due time.Time) error {
	key, err := account.ReminderMessageKey(r.Account, r.Folder, r.Message)
	if err != nil {
		return err
	}
	r.ID, r.Due, r.State = string(r.Kind)+":"+key, due, account.ReminderScheduled
	r.Error, r.DeliveryDisabled = "", false
	for i := range m.reminders.records {
		if m.reminders.records[i].ID == r.ID {
			m.reminders.records[i] = r
			return nil
		}
	}
	m.reminders.records = append(m.reminders.records, r)
	return nil
}

// reminderDeadline resolves a preset ("1h", "3h", "tomorrow", "week") or a
// typed local date and time to a future instant.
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
