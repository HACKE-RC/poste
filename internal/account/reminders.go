package account

import (
	"context"
	"crypto/sha256"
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
	"poste/internal/notify"
)

type ReminderKind string

const (
	ReminderSnooze    ReminderKind = "snooze"
	ReminderFollowUp  ReminderKind = "follow-up"
	ReminderScheduled              = "scheduled"
	ReminderDue                    = "due"
	ReminderNotified               = "notified"
	ReminderCanceled               = "canceled"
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
	State                    string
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
	r := Reminder{ID: hex.EncodeToString(sum[:]), Account: key, Folder: folder, Message: message, Kind: kind, Due: due, Created: now, Updated: now, State: ReminderScheduled}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err = withReminderLock(ctx, r.ID, false, func() error {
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
	return withReminderLock(ctx, id, false, func() error {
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
	if oldKey == replacement.NotificationKey() {
		// Reopening an already-terminal occurrence is safe to acknowledge before
		// replacing it: the persisted old record cannot deliver again.
		if !old.Pending() {
			if err := notify.Acknowledge(ctx, oldKey); err != nil {
				return err
			}
		}
	} else {
		found := false
		for _, key := range keys {
			found = found || key == oldKey
		}
		if !found {
			if len(keys) >= maxRetiredReminderKeys {
				return errors.New("notification receipt cleanup is pending; current reminder unchanged, retry shortly")
			}
			keys = append(keys, oldKey)
		}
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
	d, err := dir()
	if err != nil {
		return nil, err
	}
	files, err := os.ReadDir(d)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var records []Reminder
	for _, file := range files {
		name := file.Name()
		if file.IsDir() || !strings.HasPrefix(name, "reminder-") || !strings.HasSuffix(name, ".json") {
			continue
		}
		id := strings.TrimSuffix(strings.TrimPrefix(name, "reminder-"), ".json")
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
	var stats ReminderStats
	records, err := ReminderRecords("")
	if err != nil {
		return stats, err
	}
	var failures []error
	for _, candidate := range records {
		if err := ctx.Err(); err != nil {
			return stats, errors.Join(append(failures, err)...)
		}
		if len(candidate.RetiredNotificationKeys) == 0 && (!candidate.Pending() && candidate.NotificationAcknowledged || candidate.Pending() && (now.Before(candidate.Due) || now.Before(candidate.RetryAt))) {
			continue
		}
		err := withReminderLock(ctx, candidate.ID, true, func() error {
			r, err := readReminder(candidate.ID)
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
			if now.Before(r.Due) || now.Before(r.RetryAt) {
				return nil
			}
			stats.Due++
			disabled := enabled == nil || !enabled(r.Account)
			if r.State != ReminderDue || r.DeliveryDisabled != disabled {
				r.State, r.Updated, r.DeliveryDisabled = ReminderDue, now, disabled
				if err := writeReminder(r); err != nil {
					return err
				}
			}
			if disabled {
				stats.Disabled++
				return nil
			}
			deliveryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			if deliver == nil {
				err = errors.New("desktop notification delivery is unavailable")
			} else {
				err = deliver(deliveryCtx, r)
			}
			cancel()
			r.Attempts++
			r.Updated = now
			if err != nil {
				stats.Failed++
				r.Error = err.Error()
				r.RetryAt = now.Add(time.Minute)
				return errors.Join(err, writeReminder(r))
			}
			r.State, r.NotifiedAt, r.Error = ReminderNotified, now, ""
			r.RetryAt = time.Time{}
			if err := writeReminder(r); err != nil {
				return err
			}
			stats.Delivered++
			return acknowledgeReminder(ctx, &r)
		})
		if err != nil {
			failures = append(failures, fmt.Errorf("reminder %s: %w", candidate.ID, err))
		}
	}
	return stats, errors.Join(failures...)
}

func reminderName(id string) (string, error) {
	decoded, err := hex.DecodeString(id)
	if err != nil || len(decoded) != sha256.Size || strings.ToLower(id) != id {
		return "", errors.New("invalid reminder ID")
	}
	return "reminder-" + id + ".json", nil
}

func readReminder(id string) (Reminder, error) {
	name, err := reminderName(id)
	if err != nil {
		return Reminder{}, err
	}
	d, err := dir()
	if err != nil {
		return Reminder{}, err
	}
	data, err := os.ReadFile(filepath.Join(d, name))
	if err != nil {
		return Reminder{}, err
	}
	var r Reminder
	if err := json.Unmarshal(data, &r); err != nil {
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
	name, err := reminderName(r.ID)
	if err != nil {
		return err
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return write(name, data)
}

func withReminderLock(ctx context.Context, id string, skipBusy bool, run func() error) error {
	name, err := reminderName(id)
	if err != nil {
		return err
	}
	d, err := dir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(d, 0700); err != nil {
		return err
	}
	lock := flock.New(filepath.Join(d, strings.TrimSuffix(name, ".json")+".lock"))
	var locked bool
	if skipBusy {
		locked, err = lock.TryLock()
	} else {
		locked, err = lock.TryLockContext(ctx, 20*time.Millisecond)
	}
	if err != nil {
		return err
	}
	if !locked {
		if skipBusy {
			return nil
		}
		return errors.New("reminder is being delivered; retry shortly")
	}
	defer lock.Unlock()
	return run()
}
