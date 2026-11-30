// Package notify delivers local desktop notifications and keeps arrival tracking
// independent of body downloads, cache eviction, and the lifetime of the TUI.
package notify

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/hacke-rc/poste/internal/localfs"
	"github.com/hacke-rc/poste/internal/mailbox"

	"github.com/gofrs/flock"
)

// QuietHours uses local wall-clock time. Start is inclusive, End exclusive;
// equal endpoints mean the whole day. Quiet arrivals are consumed, not replayed.
type QuietHours struct {
	Enabled    bool
	Start, End string
}

func (q QuietHours) Contains(now time.Time) (bool, error) {
	if !q.Enabled {
		return false, nil
	}
	start, err := time.Parse("15:04", q.Start)
	if err != nil {
		return false, errors.New("notification quiet start must be HH:MM")
	}
	end, err := time.Parse("15:04", q.End)
	if err != nil {
		return false, errors.New("notification quiet end must be HH:MM")
	}
	a, b, current := minuteOfDay(start), minuteOfDay(end), minuteOfDay(now)
	if a == b {
		return true, nil
	}
	if a < b {
		return current >= a && current < b, nil
	}
	return current >= a || current < b, nil
}

func minuteOfDay(t time.Time) int {
	return t.Hour()*60 + t.Minute()
}

type Options struct {
	Enabled, Sound, Muted, HideEmailAddresses bool
	QuietHours                                QuietHours
}

type Target struct {
	AccountID string
	Folder    string
	Message   mailbox.Message
}

// Notification contains display text, not message bodies. Key optionally makes
// successful delivery durable and idempotent (for example reminder ID + due time).
type Notification struct {
	Summary, Body string
	Sound         bool
	Action        *Target
	Key           string
}

type Result struct {
	Baseline, Delivered, Suppressed bool
	New                             int
}

// Checker can use a synthetic Sender and clock. Separate instances coordinate
// through the same private Directory, including across the TUI and worker.
type Checker struct {
	Directory string
	Sender    func(context.Context, Notification) error
	Now       func() time.Time
}

const maxArrivalIdentities = 4096

type arrivalBatch struct {
	Keys         []string     `json:"keys"`
	Count        int          `json:"count"`
	Notification Notification `json:"notification"`
}

type arrivalState struct {
	Initialized bool            `json:"initialized"`
	Validity    uint32          `json:"validity"`
	MaxUID      uint32          `json:"max_uid"`
	Latest      time.Time       `json:"latest"`
	Seen        map[string]bool `json:"seen"`
	Order       []string        `json:"order,omitempty"`
	Frontier    map[string]bool `json:"frontier,omitempty"`
	Batch       *arrivalBatch   `json:"batch,omitempty"`
	Ack         string          `json:"ack,omitempty"`
}

// CheckInbox scans the whole interval since the persisted arrival boundary.
// initial may supply a freshly fetched first page; nil fetches it here. No body
// is downloaded, and an incomplete/offline scan never advances the boundary.
func CheckInbox(ctx context.Context, accountID, folder string, service mailbox.Service, initial *mailbox.Page, options Options) (Result, error) {
	return (Checker{}).CheckInbox(ctx, accountID, folder, service, initial, options)
}

func (c Checker) CheckInbox(ctx context.Context, accountID, folder string, service mailbox.Service, initial *mailbox.Page, options Options) (Result, error) {
	return c.check(ctx, accountID, folder, options, func(state arrivalState) ([]mailbox.Message, error) {
		return scanArrivalInterval(ctx, service, folder, initial, state)
	})
}

// ErrIncompleteSnapshot reports that a mailbox page returned a cached/partial
// fallback rather than a live snapshot, so arrival scanning must wait.
var ErrIncompleteSnapshot = errors.New("notification scan requires a complete live mailbox snapshot")

// scanArrivalInterval pages back from the newest message until a page reaches
// the persisted arrival boundary or the mailbox ends.
func scanArrivalInterval(ctx context.Context, service mailbox.Service, folder string, initial *mailbox.Page, state arrivalState) ([]mailbox.Message, error) {
	var messages []mailbox.Message
	var before, validity uint32
	anchors := map[[2]uint32]bool{}
	baselineLatest := state.Latest
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var page mailbox.Page
		if initial != nil {
			page, initial = *initial, nil
		} else {
			var err error
			page, err = service.ListPage(ctx, folder, "", before, validity, mailbox.PageSize)
			if err != nil {
				return nil, err
			}
		}
		if page.Notice != "" {
			return nil, ErrIncompleteSnapshot
		}
		messages = append(messages, page.Messages...)
		boundary := false
		for _, message := range page.Messages {
			if message.RemoteID != "" {
				if !state.Initialized && message.Date.After(baselineLatest) {
					baselineLatest = message.Date
				}
				if message.Date.Before(baselineLatest) {
					boundary = true
				}
			} else if !state.Initialized || (state.Validity != 0 && message.Validity != state.Validity) || message.UID <= state.MaxUID {
				boundary = true
			}
		}
		if boundary || page.NextBefore == 0 {
			return messages, nil
		}
		anchor := [2]uint32{page.NextBefore, page.Validity}
		if anchors[anchor] {
			return nil, errors.New("mailbox repeated a page during notification scan")
		}
		anchors[anchor] = true
		before, validity = page.NextBefore, page.Validity
	}
}

func (c Checker) check(ctx context.Context, accountID, folder string, options Options, collect func(arrivalState) ([]mailbox.Message, error)) (result Result, err error) {
	accountID = strings.TrimSpace(accountID)
	if accountID == "" || folder == "" {
		return result, errors.New("notification check requires account and Inbox identities")
	}
	now := time.Now()
	if c.Now != nil {
		now = c.Now()
	}
	quiet, err := options.QuietHours.Contains(now)
	if err != nil {
		return result, err
	}
	silent := !options.Enabled || options.Muted || quiet
	directory, err := privateDirectory(c.Directory)
	if err != nil {
		return result, err
	}
	name := "arrivals-" + digest(strings.ToLower(accountID)+"\x00"+folder)
	err = withLock(ctx, directory, name, func() error {
		ledger, err := openArrivalLedger(directory, name)
		if err != nil {
			return err
		}
		messages, err := collect(ledger.state)
		if err != nil {
			return err
		}
		result.Baseline = !ledger.state.Initialized
		// Complete the exact persisted burst first. A newly arrived message must
		// never change the idempotency key of a delivery already accepted by DBus.
		if err := ledger.acknowledge(ctx); err != nil {
			return err
		}
		if err := c.finishBatch(ctx, ledger, options, silent, &result); err != nil {
			return err
		}
		arrivals, keys, dirty, err := ledger.state.observe(folder, messages)
		if err != nil {
			return err
		}
		if len(keys) > 0 {
			sort.Strings(keys)
			n := arrivalNotification(accountID, folder, arrivals, options)
			n.Key = "mail:" + name + ":" + digest(strings.Join(keys, "\x00"))
			// The watermark covers older IDs; retain only a bounded recent set
			// while the exact burst key and count cover arbitrarily large intervals.
			ledger.state.Batch = &arrivalBatch{Keys: keys[max(0, len(keys)-maxArrivalIdentities):], Count: len(keys), Notification: n}
			dirty = true
		}
		if dirty {
			if err := ledger.save(); err != nil {
				return err
			}
		}
		return c.finishBatch(ctx, ledger, options, silent, &result)
	})
	return result, err
}

// arrivalLedger is one account folder's persisted arrival state. It may only
// be opened and saved while that folder's lock is held.
type arrivalLedger struct {
	directory string
	path      string
	state     arrivalState
}

func openArrivalLedger(directory, name string) (*arrivalLedger, error) {
	ledger := &arrivalLedger{directory: directory, path: filepath.Join(directory, name+".json")}
	if err := readJSON(ledger.path, &ledger.state); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if ledger.state.Seen == nil {
		ledger.state.Seen = map[string]bool{}
	}
	if ledger.state.Frontier == nil {
		ledger.state.Frontier = map[string]bool{}
	}
	return ledger, nil
}

func (l *arrivalLedger) save() error {
	return atomicJSON(l.path, l.state)
}

// acknowledge releases the delivery receipt of the last finished burst.
func (l *arrivalLedger) acknowledge(ctx context.Context) error {
	if l.state.Ack == "" {
		return nil
	}
	if err := acknowledgeReceipt(ctx, l.directory, l.state.Ack); err != nil {
		return err
	}
	l.state.Ack = ""
	return l.save()
}

// finishBatch delivers the persisted burst unless silent, then records its
// messages as seen and releases its delivery receipt.
func (c Checker) finishBatch(ctx context.Context, ledger *arrivalLedger, options Options, silent bool, result *Result) error {
	batch := ledger.state.Batch
	if batch == nil {
		return nil
	}
	if silent {
		result.Suppressed = true
	} else {
		sender := c.Sender
		if sender == nil {
			sender = Deliver
		}
		if err := sender(ctx, batch.display(options)); err != nil {
			return err
		}
		result.Delivered = true
	}
	result.New += batch.Count
	for _, key := range batch.Keys {
		ledger.state.remember(key)
	}
	ledger.state.Ack, ledger.state.Batch = batch.Notification.Key, nil
	if err := ledger.save(); err != nil {
		return err
	}
	return ledger.acknowledge(ctx)
}

// display applies the current sound and privacy settings to a burst whose text
// may have been persisted under earlier ones.
func (b arrivalBatch) display(options Options) Notification {
	n := b.Notification
	n.Sound = options.Sound
	if options.HideEmailAddresses {
		n.Summary, n.Body = "New mail", "Open Poste to read your new mail."
		if b.Count > 1 {
			n.Summary = fmt.Sprintf("%d new messages", b.Count)
		}
	}
	return n
}

// observe folds a live snapshot into the arrival watermarks and returns the
// unread messages that are new since the previous snapshot, their keys, and
// whether the persisted arrival state changed.
// After an error the state is half updated and must not be saved.
func (s *arrivalState) observe(folder string, messages []mailbox.Message) ([]mailbox.Message, []string, bool, error) {
	var arrivals []mailbox.Message
	var keys []string
	observed := map[string]bool{}
	dirty := !s.Initialized
	maxUID, validity, latest := s.MaxUID, s.Validity, s.Latest
	frontier := make(map[string]bool, len(s.Frontier))
	maps.Copy(frontier, s.Frontier)
	for _, message := range messages {
		if message.Source != nil {
			return nil, nil, false, errors.New("notification snapshots must contain provider, not merged, message identities")
		}
		key, err := messageKey(folder, message)
		if err != nil {
			return nil, nil, false, err
		}
		if observed[key] {
			continue
		}
		observed[key] = true
		newer := false
		if message.RemoteID != "" {
			newer = !message.Date.IsZero() && (message.Date.After(s.Latest) || (message.Date.Equal(s.Latest) && !s.Frontier[key]))
			if message.Date.After(latest) {
				latest, frontier = message.Date, map[string]bool{}
			}
			if message.Date.Equal(latest) {
				frontier[key] = true
				if len(frontier) > maxArrivalIdentities {
					return nil, nil, false, errors.New("too many notification identities share one arrival timestamp")
				}
			}
		} else {
			newer = (s.Validity == 0 || message.Validity == s.Validity) && message.UID > s.MaxUID
			if validity != message.Validity {
				validity, maxUID = message.Validity, 0
			}
			maxUID = max(maxUID, message.UID)
		}
		if s.Seen[key] {
			continue
		}
		if s.Initialized && message.Unread && newer {
			arrivals = append(arrivals, message)
			keys = append(keys, key)
		} else {
			s.remember(key)
			dirty = true
		}
	}
	if maxUID != s.MaxUID || validity != s.Validity || !latest.Equal(s.Latest) || !maps.Equal(frontier, s.Frontier) {
		dirty = true
	}
	s.Initialized = true
	s.MaxUID, s.Validity = maxUID, validity
	s.Latest, s.Frontier = latest, frontier
	return arrivals, keys, dirty, nil
}

func (s *arrivalState) remember(key string) {
	if s.Seen[key] {
		return
	}
	s.Seen[key] = true
	s.Order = append(s.Order, key)
	if len(s.Order) > maxArrivalIdentities {
		delete(s.Seen, s.Order[0])
		s.Order[0] = ""
		s.Order = s.Order[1:]
		if cap(s.Order) > 2*maxArrivalIdentities {
			compact := make([]string, len(s.Order), maxArrivalIdentities+64)
			copy(compact, s.Order)
			s.Order = compact
		}
	}
}

func arrivalNotification(accountID, folder string, messages []mailbox.Message, options Options) Notification {
	latest := messages[0]
	for _, message := range messages[1:] {
		if (message.RemoteID != "" && message.Date.After(latest.Date)) || (message.RemoteID == "" && message.UID > latest.UID) {
			latest = message
		}
	}
	n := Notification{
		Summary: "New mail",
		Body:    "You have a new message in Poste.",
		Sound:   options.Sound,
		Action:  &Target{AccountID: accountID, Folder: folder, Message: identityOnly(latest)},
	}
	if len(messages) > 1 {
		n.Summary = fmt.Sprintf("%d new messages", len(messages))
		n.Body = "Open Poste to read your new mail."
	} else if !options.HideEmailAddresses {
		n.Summary = plain(latest.From)
		if n.Summary == "" {
			n.Summary = "New mail"
		}
		n.Body = plain(latest.Subject)
	}
	return n
}

func messageKey(folder string, message mailbox.Message) (string, error) {
	switch {
	case message.RemoteID != "":
		return digest("graph\x00" + message.RemoteID), nil
	case message.GmailID != "":
		return digest("gmail\x00" + message.GmailID), nil
	case message.UID != 0 && message.Validity != 0:
		return digest(fmt.Sprintf("imap\x00%s\x00%d\x00%d", folder, message.Validity, message.UID)), nil
	default:
		return "", errors.New("notification message has no stable provider identity")
	}
}

func identityOnly(message mailbox.Message) mailbox.Message {
	return mailbox.Message{
		UID:       message.UID,
		Validity:  message.Validity,
		GmailID:   message.GmailID,
		RemoteID:  message.RemoteID,
		MessageID: message.MessageID,
	}
}

func plain(value string) string {
	value = strings.Join(strings.Fields(mailbox.Clean(value)), " ")
	if len(value) > 500 {
		runes := []rune(value)
		value = string(runes[:min(160, len(runes))])
	}
	return value
}

func digest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func privateDirectory(override string) (string, error) {
	directory := override
	if directory == "" {
		root, err := localfs.ConfigDir()
		if err != nil {
			return "", err
		}
		directory = filepath.Join(root, "notifications")
	}
	if err := os.MkdirAll(directory, 0700); err != nil {
		return "", err
	}
	info, err := os.Lstat(directory)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("notification directory is not a private directory")
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); !ok || stat.Uid != uint32(os.Geteuid()) {
		return "", errors.New("notification directory is not owned by the current user")
	}
	if info.Mode().Perm() != 0700 {
		if err := os.Chmod(directory, 0700); err != nil {
			return "", err
		}
	}
	return directory, nil
}

// withLock waits for the state lock until ctx ends. A deadline that passes
// while another process keeps the lock is reported as busy.
func withLock(ctx context.Context, directory, name string, run func() error) error {
	lock := flock.New(filepath.Join(directory, name+".lock"))
	locked, err := lock.TryLockContext(ctx, 25*time.Millisecond)
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if !locked {
		return errors.New("notification state is busy")
	}
	defer lock.Unlock()
	return run()
}

func readJSON(path string, value any) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return errors.New("notification state must be a private regular file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, value)
}

func atomicJSON(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return localfs.AtomicWrite(path, ".notification-*", data, localfs.SyncData|localfs.SyncDirectory)
}
