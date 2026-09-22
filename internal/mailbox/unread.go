package mailbox

import (
	"errors"
	"time"
)

// UnreadCounter returns counts keyed by Folder.Path. An absent entry is unknown,
// not zero. A non-nil error means any returned counts are cached, not current.
// Folder counts must not be added together: Gmail labels can overlap.
type UnreadCounter interface {
	UnreadCounts() (map[string]uint32, error)
}

var ErrUnreadUnsupported = errors.New("unread counts are unavailable for this account")
var ErrUnreadPending = errors.New("unread counts await queued changes")

func unreadCounts(service Service) (map[string]uint32, error) {
	if counter, ok := service.(UnreadCounter); ok {
		return counter.UnreadCounts()
	}
	return nil, ErrUnreadUnsupported
}

func (c *Cached) UnreadCounts() (map[string]uint32, error) {
	return unreadCounts(c.Service)
}

func (p *Persistent) UnreadCounts() (map[string]uint32, error) {
	started := time.Now()
	pending, err := p.PendingChanges(started)
	if err != nil {
		return nil, err
	}
	if len(pending) > 0 {
		p.Store.InvalidateUnreadCounts()
		return nil, ErrUnreadPending
	}
	counts, err := unreadCounts(p.Service)
	// A mutation can be queued or replayed while the provider reads its counts.
	// Never cache that response as if it included the concurrent change.
	changes, journalErr := p.PendingChanges(started)
	if journalErr != nil {
		return nil, journalErr
	}
	if len(changes) > 0 {
		p.Store.InvalidateUnreadCounts()
		return nil, ErrUnreadPending
	}
	if err == nil {
		p.Store.SaveUnreadCounts(counts)
		return counts, nil
	}
	if cached, _, cacheErr := p.Store.UnreadCounts(); cacheErr == nil {
		return cached, err
	}
	return nil, err
}

func (Offline) UnreadCounts() (map[string]uint32, error) { return nil, ErrOffline }

type unreadSnapshot struct {
	Counts map[string]uint32
	Saved  time.Time
}

// UnreadCounts reads only this account's private cache. A missing snapshot must
// stay unknown rather than becoming a misleading empty-inbox badge.
func (s *Store) UnreadCounts() (map[string]uint32, time.Time, error) {
	var snapshot unreadSnapshot
	if err := s.read("unread.json", &snapshot); err != nil {
		return nil, time.Time{}, err
	}
	if snapshot.Counts == nil || snapshot.Saved.IsZero() {
		return nil, time.Time{}, ErrUnreadUnsupported
	}
	return snapshot.Counts, snapshot.Saved, nil
}

func (s *Store) SaveUnreadCounts(counts map[string]uint32) {
	s.write("unread.json", unreadSnapshot{Counts: counts, Saved: time.Now()})
}

// An atomic tombstone cannot be confused with known zero after a restart.
func (s *Store) InvalidateUnreadCounts() {
	s.write("unread.json", unreadSnapshot{})
}

// InboxUnread deliberately chooses one Inbox and never sums overlapping labels.
func InboxUnread(folders []Folder, counts map[string]uint32) (uint32, bool) {
	for _, folder := range folders {
		if folder.Role == "inbox" {
			count, known := counts[folder.Path]
			return count, known
		}
	}
	return 0, false
}
