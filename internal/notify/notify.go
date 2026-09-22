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
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/gofrs/flock"
	"poste/internal/mailbox"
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
	a, b, current := start.Hour()*60+start.Minute(), end.Hour()*60+end.Minute(), now.Hour()*60+now.Minute()
	if a == b {
		return true, nil
	}
	if a < b {
		return current >= a && current < b, nil
	}
	return current >= a || current < b, nil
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

// Check accepts only a successful, unfiltered live Inbox envelope snapshot. Call
// once with all fetched pages, even when notifications are disabled. Cached pages,
// searches and body-download counts are not arrival evidence.
func Check(ctx context.Context, accountID, folder string, messages []mailbox.Message, options Options) (Result, error) {
	return (Checker{}).Check(ctx, accountID, folder, messages, options)
}

func (c Checker) Check(ctx context.Context, accountID, folder string, messages []mailbox.Message, options Options) (Result, error) {
	return c.check(ctx, accountID, folder, options, func(arrivalState) ([]mailbox.Message, error) { return messages, nil })
}

// CheckInbox scans the whole interval since the persisted arrival boundary.
// initial may supply a freshly fetched first page; nil fetches it here. No body
// is downloaded, and an incomplete/offline scan never advances the boundary.
func CheckInbox(ctx context.Context, accountID, folder string, service mailbox.Service, initial *mailbox.Page, options Options) (Result, error) {
	return (Checker{}).CheckInbox(ctx, accountID, folder, service, initial, options)
}

func (c Checker) CheckInbox(ctx context.Context, accountID, folder string, service mailbox.Service, initial *mailbox.Page, options Options) (Result, error) {
	return c.check(ctx, accountID, folder, options, func(state arrivalState) ([]mailbox.Message, error) {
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
				page, err = service.ListPage(folder, "", before, validity, mailbox.PageSize)
				if err != nil {
					return nil, err
				}
			}
			if page.Notice != "" {
				return nil, errors.New("notification scan requires a complete live mailbox snapshot")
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
	})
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
	directory, err := privateDirectory(c.Directory)
	if err != nil {
		return result, err
	}
	name := "arrivals-" + digest(strings.ToLower(accountID)+"\x00"+folder)
	err = withLock(ctx, directory, name, func() error {
		state := arrivalState{Seen: map[string]bool{}, Frontier: map[string]bool{}}
		path := filepath.Join(directory, name+".json")
		if err := readJSON(path, &state); err != nil && !os.IsNotExist(err) {
			return err
		}
		if state.Seen == nil {
			state.Seen = map[string]bool{}
		}
		if state.Frontier == nil {
			state.Frontier = map[string]bool{}
		}
		messages, err := collect(state)
		if err != nil {
			return err
		}
		result.Baseline = !state.Initialized
		acknowledge := func() error {
			if state.Ack == "" {
				return nil
			}
			if err := acknowledgeReceipt(ctx, directory, state.Ack); err != nil {
				return err
			}
			state.Ack = ""
			return atomicJSON(path, state)
		}
		finishBatch := func() error {
			if state.Batch == nil {
				return nil
			}
			batch := state.Batch
			if !options.Enabled || options.Muted || quiet {
				result.Suppressed = true
			} else {
				n := batch.Notification
				n.Sound = options.Sound
				if options.HideEmailAddresses {
					n.Summary, n.Body = "New mail", "Open Poste to read your new mail."
					if batch.Count > 1 {
						n.Summary = fmt.Sprintf("%d new messages", batch.Count)
					}
				}
				sender := c.Sender
				if sender == nil {
					sender = Deliver
				}
				if err := sender(ctx, n); err != nil {
					return err
				}
				result.Delivered = true
			}
			result.New += batch.Count
			for _, key := range batch.Keys {
				state.remember(key)
			}
			state.Ack, state.Batch = batch.Notification.Key, nil
			if err := atomicJSON(path, state); err != nil {
				return err
			}
			return acknowledge()
		}
		// Complete the exact persisted burst first. A newly arrived message must
		// never change the idempotency key of a delivery already accepted by DBus.
		if err := acknowledge(); err != nil {
			return err
		}
		if err := finishBatch(); err != nil {
			return err
		}
		var candidates []mailbox.Message
		var keys []string
		observed := map[string]bool{}
		maxUID, validity, latest := state.MaxUID, state.Validity, state.Latest
		frontier := make(map[string]bool, len(state.Frontier))
		for key := range state.Frontier {
			frontier[key] = true
		}
		for _, message := range messages {
			if message.Source != nil {
				return errors.New("notification snapshots must contain provider, not merged, message identities")
			}
			key, err := messageKey(folder, message)
			if err != nil {
				return err
			}
			if observed[key] {
				continue
			}
			observed[key] = true
			newer := false
			if message.RemoteID != "" {
				newer = !message.Date.IsZero() && (message.Date.After(state.Latest) || (message.Date.Equal(state.Latest) && !state.Frontier[key]))
				if message.Date.After(latest) {
					latest, frontier = message.Date, map[string]bool{}
				}
				if message.Date.Equal(latest) {
					frontier[key] = true
					if len(frontier) > maxArrivalIdentities {
						return errors.New("too many notification identities share one arrival timestamp")
					}
				}
			} else {
				newer = (state.Validity == 0 || message.Validity == state.Validity) && message.UID > state.MaxUID
				if validity != message.Validity {
					validity, maxUID = message.Validity, 0
				}
				maxUID = max(maxUID, message.UID)
			}
			if state.Seen[key] {
				continue
			}
			if state.Initialized && message.Unread && newer {
				candidates = append(candidates, message)
				keys = append(keys, key)
			} else {
				state.remember(key)
			}
		}
		state.Initialized, state.MaxUID, state.Validity, state.Latest, state.Frontier = true, maxUID, validity, latest, frontier
		if len(keys) > 0 {
			sort.Strings(keys)
			n := arrivalNotification(accountID, folder, candidates, options)
			n.Key = "mail:" + name + ":" + digest(strings.Join(keys, "\x00"))
			// The watermark covers older IDs; retain only a bounded recent set
			// while the exact burst key and count cover arbitrarily large intervals.
			state.Batch = &arrivalBatch{Keys: keys[max(0, len(keys)-maxArrivalIdentities):], Count: len(keys), Notification: n}
		}
		if err := atomicJSON(path, state); err != nil {
			return err
		}
		return finishBatch()
	})
	return result, err
}

func (s *arrivalState) remember(key string) {
	if s.Seen[key] {
		return
	}
	s.Seen[key] = true
	s.Order = append(s.Order, key)
	if len(s.Order) > maxArrivalIdentities {
		delete(s.Seen, s.Order[0])
		s.Order = s.Order[1:]
	}
}

func arrivalNotification(accountID, folder string, messages []mailbox.Message, options Options) Notification {
	latest := messages[0]
	for _, message := range messages[1:] {
		if (message.RemoteID != "" && message.Date.After(latest.Date)) || (message.RemoteID == "" && message.UID > latest.UID) {
			latest = message
		}
	}
	n := Notification{Summary: "New mail", Body: "You have a new message in Poste.", Sound: options.Sound, Action: &Target{AccountID: accountID, Folder: folder, Message: identityOnly(latest)}}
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
	return mailbox.Message{UID: message.UID, Validity: message.Validity, GmailID: message.GmailID, RemoteID: message.RemoteID, MessageID: message.MessageID}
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
		root, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		directory = filepath.Join(root, "poste", "notifications")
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
	if err := os.Chmod(directory, 0700); err != nil {
		return "", err
	}
	return directory, nil
}

func withLock(ctx context.Context, directory, name string, run func() error) error {
	lock := flock.New(filepath.Join(directory, name+".lock"))
	locked, err := lock.TryLockContext(ctx, 25*time.Millisecond)
	if err != nil {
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
	file, err := os.CreateTemp(filepath.Dir(path), ".notification-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err = file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	if err = os.Rename(file.Name(), path); err != nil {
		return err
	}
	directory, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}
