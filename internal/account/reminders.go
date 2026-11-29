package account

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/hacke-rc/poste/internal/mailbox"
	"github.com/hacke-rc/poste/internal/notify"
)

type ReminderKind string

type ReminderState string

const (
	ReminderSnooze    ReminderKind  = "snooze"
	ReminderFollowUp  ReminderKind  = "follow-up"
	ReminderScheduled ReminderState = "scheduled"
	ReminderDue       ReminderState = "due"
	ReminderNotified  ReminderState = "notified"
	ReminderCanceled  ReminderState = "canceled"
)

// Reminder never changes the provider mailbox. Message is the provider identity,
// not an ephemeral merged-inbox row ID. Due is an absolute instant; the picker
// converts local wall time before saving it.
type Reminder struct {
	ID                       string
	Account, Folder          string
	Message                  mailbox.Message
	Kind                     ReminderKind
	Due, Created, Updated    time.Time
	State                    ReminderState
	NotifiedAt, RetryAt      time.Time
	Attempts                 int
	DeliveryDisabled         bool
	Error                    string
	RetiredNotificationKeys  []string `json:",omitempty"`
	NotificationAcknowledged bool     `json:",omitempty"`
}

func reminderSource(key, folder string, message mailbox.Message) (string, string, mailbox.Message, error) {
	for depth := 0; message.Source != nil; depth++ {
		if depth == 16 {
			return "", "", mailbox.Message{}, errors.New("invalid nested message source")
		}
		key, folder, message = message.Source.Account, message.Source.Folder, message.Source.Message
	}
	key = strings.ToLower(strings.TrimSpace(key))
	if key == "" || folder == "" {
		return "", "", mailbox.Message{}, errors.New("message account and mailbox are required")
	}
	return key, folder, message, nil
}

// ReminderMessageKey remains stable across refreshes, merged UID changes, and
// account switches. IMAP's UID is safe only with both folder and UIDVALIDITY.
func ReminderMessageKey(key, folder string, message mailbox.Message) (string, error) {
	key, folder, message, err := reminderSource(key, folder, message)
	if err != nil {
		return "", err
	}
	var identity string
	switch {
	case message.RemoteID != "":
		identity = "graph\x00" + message.RemoteID
	case message.GmailID != "":
		identity = "gmail\x00" + message.GmailID
	case message.UID != 0 && message.Validity != 0:
		identity = fmt.Sprintf("imap\x00%s\x00%d\x00%d", folder, message.Validity, message.UID)
	default:
		return "", errors.New("message has no stable provider identity; refresh its mailbox first")
	}
	sum := sha256.Sum256([]byte(key + "\x00" + identity))
	return hex.EncodeToString(sum[:]), nil
}

func (r Reminder) Hidden(now time.Time) bool {
	return r.Kind == ReminderSnooze && r.State == ReminderScheduled && now.Before(r.Due)
}

func (r Reminder) Pending() bool {
	return r.State == ReminderScheduled || r.State == ReminderDue
}

// NotificationKey distinguishes rescheduling from a retry of the same deadline.
func (r Reminder) NotificationKey() string {
	return "reminder:" + r.ID + ":" + r.Due.UTC().Format(time.RFC3339Nano)
}

func ScheduleReminder(key, folder string, message mailbox.Message, kind ReminderKind, due, now time.Time) (Reminder, error) {
	if kind != ReminderSnooze && kind != ReminderFollowUp {
		return Reminder{}, errors.New("invalid reminder kind")
	}
	if !due.After(now) {
		return Reminder{}, errors.New("choose a future reminder time")
	}
	key, folder, message, err := reminderSource(key, folder, message)
	if err != nil {
		return Reminder{}, err
	}
	identity, err := ReminderMessageKey(key, folder, message)
	if err != nil {
		return Reminder{}, err
	}
	sum := sha256.Sum256([]byte(string(kind) + "\x00" + identity))
	r := Reminder{
		ID:      hex.EncodeToString(sum[:]),
		Account: key,
		Folder:  folder,
		Message: message,
		Kind:    kind,
		Due:     due,
		Created: now,
		Updated: now,
		State:   ReminderScheduled,
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err = withReminderLock(ctx, r.ID, func() error {
		old, err := readReminder(r.ID)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err == nil {
			if err := prepareReminderReplacement(ctx, old, &r); err != nil {
				return err
			}
			r.Created = old.Created
		}
		return writeReminder(r)
	})
	return r, err
}

// RescheduleReminder also resumes an early-unsnoozed or canceled reminder.
func RescheduleReminder(id string, due, now time.Time) error {
	if !due.After(now) {
		return errors.New("choose a future reminder time")
	}
	return changeReminder(id, func(r *Reminder) {
		r.Due, r.Updated, r.State = due, now, ReminderScheduled
		r.NotifiedAt, r.RetryAt = time.Time{}, time.Time{}
		r.Attempts, r.Error, r.DeliveryDisabled = 0, "", false
		r.NotificationAcknowledged = false
	})
}

// CancelReminder releases a snooze immediately and prevents future delivery.
func CancelReminder(id string, now time.Time) error {
	return changeReminder(id, func(r *Reminder) {
		r.State, r.Updated, r.Error = ReminderCanceled, now, ""
		r.RetryAt, r.DeliveryDisabled = time.Time{}, false
	})
}

func changeReminder(id string, change func(*Reminder)) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	return withReminderLock(ctx, id, func() error {
		r, err := readReminder(id)
		if err != nil {
			return err
		}
		updated := r
		change(&updated)
		if updated.NotificationKey() != r.NotificationKey() || !r.Pending() && updated.Pending() {
			if err := prepareReminderReplacement(ctx, r, &updated); err != nil {
				return err
			}
		}
		if err := writeReminder(updated); err != nil {
			return err
		}
		if !updated.Pending() {
			return acknowledgeReminder(ctx, &updated)
		}
		return nil
	})
}

const maxRetiredReminderKeys = 8

// Carry obsolete receipts in the same atomic write as the replacement deadline.
// Never terminate the accepted old schedule before its replacement is durable.
func prepareReminderReplacement(ctx context.Context, old Reminder, replacement *Reminder) error {
	keys := make([]string, 0, len(old.RetiredNotificationKeys)+1)
	for _, key := range old.RetiredNotificationKeys {
		if key == replacement.NotificationKey() {
			// Returning to a previously retired instant must not leave its old
			// receipt suppressing the newly accepted occurrence.
			if err := notify.Acknowledge(ctx, key); err != nil {
				return err
			}
			continue
		}
		keys = append(keys, key)
	}
	oldKey := old.NotificationKey()
	switch {
	case oldKey == replacement.NotificationKey():
		// Reopening an already-terminal occurrence is safe to acknowledge before
		// replacing it: the persisted old record cannot deliver again.
		if !old.Pending() {
			if err := notify.Acknowledge(ctx, oldKey); err != nil {
				return err
			}
		}
	case !slices.Contains(keys, oldKey):
		if len(keys) >= maxRetiredReminderKeys {
			return errors.New("notification receipt cleanup is pending; current reminder unchanged, retry shortly")
		}
		keys = append(keys, oldKey)
	}
	replacement.RetiredNotificationKeys = keys
	return nil
}

func cleanupReminderReceipts(ctx context.Context, r *Reminder) error {
	if len(r.RetiredNotificationKeys) == 0 {
		return nil
	}
	var pending []string
	var failures []error
	for _, key := range r.RetiredNotificationKeys {
		if err := notify.Acknowledge(ctx, key); err != nil {
			pending = append(pending, key)
			failures = append(failures, err)
		}
	}
	if len(pending) != len(r.RetiredNotificationKeys) {
		updated := *r
		updated.RetiredNotificationKeys = pending
		if err := writeReminder(updated); err != nil {
			failures = append(failures, err)
		} else {
			*r = updated
		}
	}
	return errors.Join(failures...)
}

func acknowledgeReminder(ctx context.Context, r *Reminder) error {
	if r.NotificationAcknowledged {
		return nil
	}
	if err := notify.Acknowledge(ctx, r.NotificationKey()); err != nil {
		return err
	}
	updated := *r
	updated.NotificationAcknowledged = true
	if err := writeReminder(updated); err != nil {
		return err
	}
	*r = updated
	return nil
}

// ReminderRecords returns persisted reminders without consulting any provider.
// An empty account key includes every account, for the local worker/manager.
func ReminderRecords(key string) ([]Reminder, error) {
	names, err := configFiles(reminderPrefix, ".json")
	if err != nil {
		return nil, err
	}
	var records []Reminder
	for _, name := range names {
		id := strings.TrimSuffix(strings.TrimPrefix(name, reminderPrefix), ".json")
		r, err := readReminder(id)
		if err != nil {
			return nil, fmt.Errorf("read local reminder: %w", err)
		}
		if key == "" || strings.EqualFold(strings.TrimSpace(key), r.Account) {
			records = append(records, r)
		}
	}
	sort.Slice(records, func(i, j int) bool {
		if records[i].Due.Equal(records[j].Due) {
			return records[i].ID < records[j].ID
		}
		return records[i].Due.Before(records[j].Due)
	})
	return records, nil
}

// FilterReminders only removes still-snoozed rows from this local presentation.
// It never mutates the source slice or saves a filtered page to the mail cache.
func FilterReminders(messages []mailbox.Message, key, folder string, records []Reminder, now time.Time) []mailbox.Message {
	var hidden map[string]struct{}
	for _, r := range records {
		if !r.Hidden(now) {
			continue
		}
		identity, err := ReminderMessageKey(r.Account, r.Folder, r.Message)
		if err == nil {
			if hidden == nil {
				hidden = make(map[string]struct{})
			}
			hidden[identity] = struct{}{}
		}
	}
	if len(hidden) == 0 {
		return messages
	}
	var visible []mailbox.Message
	for i, message := range messages {
		identity, _ := ReminderMessageKey(key, folder, message)
		_, hide := hidden[identity]
		if hide && visible == nil {
			visible = make([]mailbox.Message, 0, len(messages)-1)
			visible = append(visible, messages[:i]...)
		} else if !hide && visible != nil {
			visible = append(visible, message)
		}
	}
	if visible == nil {
		return messages
	}
	return visible
}

type ReminderStats struct {
	Due, Delivered, Disabled, Failed int
}

// ProcessReminders is safe to run in both the TUI and the local systemd worker.
// A per-record OS lock is the claim: cancel/reschedule and delivery are serialized,
// and a crashed process automatically releases its claim. Delivery failures remain
// due and retryable. A successful external notification followed by a process crash
// before persistence can be retried; the delivery adapter should honor NotificationKey.
func ProcessReminders(ctx context.Context, now time.Time, enabled func(string) bool, deliver func(context.Context, Reminder) error) (ReminderStats, error) {
	records, err := ReminderRecords("")
	if err != nil {
		return ReminderStats{}, err
	}
	run := reminderRun{now: now, enabled: enabled, deliver: deliver}
	var failures []error
	for _, candidate := range records {
		if err := ctx.Err(); err != nil {
			return run.stats, errors.Join(append(failures, err)...)
		}
		if !candidate.needsWork(now) {
			continue
		}
		// Already persisted as due with delivery disabled: skip claiming the
		// OS lock and re-reading the file every tick until delivery is re-enabled.
		if len(candidate.RetiredNotificationKeys) == 0 && candidate.State == ReminderDue && candidate.DeliveryDisabled && (enabled == nil || !enabled(candidate.Account)) {
			run.stats.Due++
			run.stats.Disabled++
			continue
		}
		err := claimReminder(candidate.ID, func() error {
			return run.process(ctx, candidate.ID)
		})
		if err != nil {
			failures = append(failures, fmt.Errorf("reminder %s: %w", candidate.ID, err))
		}
	}
	return run.stats, errors.Join(failures...)
}

func (r Reminder) notYetDue(now time.Time) bool {
	return now.Before(r.Due) || now.Before(r.RetryAt)
}

// needsWork reports whether a worker pass has anything to do for r: receipts
// to retire, a completion to acknowledge, or a delivery that has come due.
func (r Reminder) needsWork(now time.Time) bool {
	if len(r.RetiredNotificationKeys) > 0 {
		return true
	}
	if !r.Pending() {
		return !r.NotificationAcknowledged
	}
	return !r.notYetDue(now)
}

// reminderRun is one ProcessReminders pass.
type reminderRun struct {
	now     time.Time
	enabled func(string) bool
	deliver func(context.Context, Reminder) error
	stats   ReminderStats
}

// process handles one claimed reminder. It rereads the record: the candidate
// was listed before the claim and may have been changed since.
func (run *reminderRun) process(ctx context.Context, id string) error {
	r, err := readReminder(id)
	if err != nil {
		return err
	}
	if err := cleanupReminderReceipts(ctx, &r); err != nil {
		return err
	}
	if !r.Pending() {
		// Completion is already durable; retry receipt cleanup after a
		// crash or transient notification-store failure without redelivery.
		return acknowledgeReminder(ctx, &r)
	}
	if r.notYetDue(run.now) {
		return nil
	}
	run.stats.Due++
	disabled := run.enabled == nil || !run.enabled(r.Account)
	if r.State != ReminderDue || r.DeliveryDisabled != disabled {
		r.State, r.Updated, r.DeliveryDisabled = ReminderDue, run.now, disabled
		if err := writeReminder(r); err != nil {
			return err
		}
	}
	if disabled {
		run.stats.Disabled++
		return nil
	}
	err = run.send(ctx, r)
	r.Attempts++
	r.Updated = run.now
	if err != nil {
		run.stats.Failed++
		r.Error = err.Error()
		r.RetryAt = run.now.Add(time.Minute)
		return errors.Join(err, writeReminder(r))
	}
	r.State, r.NotifiedAt, r.Error = ReminderNotified, run.now, ""
	r.RetryAt = time.Time{}
	if err := writeReminder(r); err != nil {
		return err
	}
	run.stats.Delivered++
	return acknowledgeReminder(ctx, &r)
}

func (run *reminderRun) send(ctx context.Context, r Reminder) error {
	if run.deliver == nil {
		return errors.New("desktop notification delivery is unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return run.deliver(ctx, r)
}

const reminderPrefix = "reminder-"

// reminderFile names the record (".json") or its lock (".lock").
func reminderFile(id, extension string) (string, error) {
	decoded, err := hex.DecodeString(id)
	if err != nil || len(decoded) != sha256.Size || strings.ToLower(id) != id {
		return "", errors.New("invalid reminder ID")
	}
	return reminderPrefix + id + extension, nil
}

func readReminder(id string) (Reminder, error) {
	name, err := reminderFile(id, ".json")
	if err != nil {
		return Reminder{}, err
	}
	var r Reminder
	if err := readJSON(name, &r); err != nil {
		return Reminder{}, err
	}
	if r.ID != id || r.Due.IsZero() || r.Message.Source != nil || (r.Kind != ReminderSnooze && r.Kind != ReminderFollowUp) {
		return Reminder{}, errors.New("invalid local reminder record")
	}
	if len(r.RetiredNotificationKeys) > maxRetiredReminderKeys {
		return Reminder{}, errors.New("too many retired notification receipts")
	}
	for _, key := range r.RetiredNotificationKeys {
		if !strings.HasPrefix(key, "reminder:"+r.ID+":") || key == r.NotificationKey() {
			return Reminder{}, errors.New("invalid retired notification receipt")
		}
	}
	if _, err := ReminderMessageKey(r.Account, r.Folder, r.Message); err != nil {
		return Reminder{}, err
	}
	switch r.State {
	case ReminderScheduled, ReminderDue, ReminderNotified, ReminderCanceled:
	default:
		return Reminder{}, errors.New("invalid local reminder state")
	}
	return r, nil
}

func writeReminder(r Reminder) error {
	name, err := reminderFile(r.ID, ".json")
	if err != nil {
		return err
	}
	return writeJSON(name, r)
}

var errReminderBusy = errors.New("reminder is being delivered; retry shortly")

// withReminderLock serializes an edit with delivery, waiting until ctx ends.
func withReminderLock(ctx context.Context, id string, fn func() error) error {
	name, err := reminderFile(id, ".lock")
	if err != nil {
		return err
	}
	return withFileLock(name, lockPolling(ctx, 20*time.Millisecond), errReminderBusy, fn)
}

// claimReminder runs fn only when nobody else holds the reminder. A held
// reminder is its holder's to deliver, so it is skipped without an error.
func claimReminder(id string, fn func() error) error {
	name, err := reminderFile(id, ".lock")
	if err != nil {
		return err
	}
	return withFileLock(name, lockNow, nil, fn)
}
