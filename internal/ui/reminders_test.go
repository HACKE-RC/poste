package ui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/account"
	"poste/internal/mailbox"
)

func TestReminderExactLocalTimeRejectsGapsAndAmbiguity(t *testing.T) {
	location, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, location)
	for _, input := range []string{"2026-03-08 02:30", "2026-11-01 01:30", "2026-02-30 12:00", "2025-12-31 23:59", "tomorrow afternoon"} {
		if _, err := reminderDeadline(input, now); err == nil {
			t.Fatalf("accepted invalid or ambiguous local deadline %q", input)
		}
	}
	due, err := reminderDeadline("2026-03-08 03:30", now)
	if err != nil || due.Hour() != 3 || due.Minute() != 30 || due.Location() != location {
		t.Fatalf("exact local deadline changed: %v, %v", due, err)
	}
	beforeClockChange := time.Date(2026, 3, 7, 12, 0, 0, 0, location)
	tomorrow, err := reminderDeadline("tomorrow", beforeClockChange)
	if err != nil || tomorrow.Day() != 8 || tomorrow.Hour() != 9 || tomorrow.Sub(beforeClockChange) != 20*time.Hour {
		t.Fatalf("tomorrow preset ignored local calendar/DST: %v, %v", tomorrow, err)
	}
}

func TestReminderPresentationPreservesCacheAndReappearsOffline(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.prefs.MarkRead = false
	original := append([]mailbox.Message(nil), m.messages[:3]...)
	now := time.Date(2026, 9, 22, 10, 0, 0, 0, time.UTC)
	r := account.Reminder{ID: "synthetic", Account: m.email, Folder: m.folderPath(), Message: original[0], Kind: account.ReminderSnooze, Due: now.Add(time.Hour), State: account.ReminderScheduled}
	m.reminders.records = []account.Reminder{r}
	m.messages = m.setReminderPage(original, now)
	if len(m.messages) != 2 || m.messages[0].UID != original[1].UID {
		t.Fatalf("snoozed message stayed visible: %+v", m.messages)
	}
	m.messages[0].Starred = !original[1].Starred
	m.messages = m.messages[:1] // A different visible message was moved away.
	cache := m.reminderCacheMessages()
	if len(cache) != 2 || cache[0].UID != original[0].UID || cache[1].UID != original[1].UID || cache[1].Starred == original[1].Starred {
		t.Fatalf("local snooze damaged cache or dropped visible mutation: %+v", cache)
	}
	m.online = false
	m.refreshReminderPresentation(r.Due)
	if len(m.messages) != 2 || m.messages[0].UID != original[0].UID || m.messages[1].UID != original[1].UID {
		t.Fatalf("due snooze failed to reappear offline or revived moved mail: %+v", m.messages)
	}
	if m.messages[1].Starred == original[1].Starred {
		t.Fatal("clock transition rolled back an unrelated flag")
	}
}

func TestReminderFollowUpStaysVisibleAndEarlyUnsnoozeCancels(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.prefs.MarkRead = false
	original := append([]mailbox.Message(nil), m.messages...)
	m.messages = m.setReminderPage(original, time.Now())
	selected := m.messages[m.cursor]
	m.openReminderPicker(account.ReminderFollowUp)
	m.saveReminder(time.Now().Add(time.Hour), time.Now())
	if len(m.messages) != len(original) {
		t.Fatal("follow-up reminder hid mail")
	}
	m.openReminderPicker(account.ReminderSnooze)
	m.saveReminder(time.Now().Add(time.Hour), time.Now())
	for _, message := range m.messages {
		if message.UID == selected.UID {
			t.Fatal("snoozed message is still visible")
		}
	}
	m.openReminderList()
	for _, r := range m.reminders.records {
		if r.Kind == account.ReminderSnooze {
			m.chooseReminderItem(r.ID)
			m.chooseReminderItem("cancel")
			break
		}
	}
	found := false
	for _, message := range m.messages {
		found = found || message.UID == selected.UID
	}
	if !found {
		t.Fatal("early unsnooze did not restore the message")
	}
}

func TestReminderExactTimeValidationLeavesEditorAndDeadlineIntact(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.openReminderPicker(account.ReminderSnooze)
	m.chooseReminderItem("custom")
	m.menu.filter.SetValue("2020-01-01 09:00")
	_, handled := m.reminderMenuKey(tea.KeyMsg{Type: tea.KeyEnter})
	if !handled || m.menu.kind != "edit-reminder-time" || !m.failure || len(m.reminders.records) != 0 {
		t.Fatal("invalid deadline dismissed editor or persisted a reminder")
	}
	if !strings.Contains(m.status, "future") {
		t.Fatalf("validation did not explain how to correct deadline: %q", m.status)
	}
}

func TestReminderSummarySurvivesDisabledDeliveryUntilDismissed(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	now := time.Date(2026, 9, 22, 10, 0, 0, 0, time.UTC)
	m.reminders.records = []account.Reminder{{Account: m.email, Kind: account.ReminderSnooze, Due: now, State: account.ReminderDue, DeliveryDisabled: true}}
	if summary := m.reminderSummaryAt(now); !strings.Contains(summary, "due") || !strings.Contains(summary, "disabled") {
		t.Fatalf("disabled delivery silently lost local reminder: %q", summary)
	}
	m.reminders.records[0].State = account.ReminderCanceled
	if summary := m.reminderSummaryAt(now); summary != "" {
		t.Fatalf("dismissed reminder still shown due: %q", summary)
	}
}
