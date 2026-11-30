package ui

import (
	"errors"
	"io"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
)

// Shared by saved account views. Only the Bubble Tea update loop changes it;
// commands capture immutable inputs and return explicitly account-keyed results.
type unreadState struct {
	accounts map[string]*accountUnread
}

type accountUnread struct {
	counts                map[string]uint32
	folders               []mailbox.Folder
	saved                 time.Time
	token                 uint64
	inFlight              uint64
	loading, stale, dirty bool
}

type unreadResult struct {
	key     string
	token   uint64
	counts  map[string]uint32
	folders []mailbox.Folder
	saved   time.Time
	err     error
	cached  bool
	next    tea.Cmd
}

func (m *Model) unreadRegistry() *unreadState {
	if m.unread == nil {
		m.unread = &unreadState{accounts: map[string]*accountUnread{}}
	}
	return m.unread
}

func (m Model) unreadKeys() []string {
	keys := make([]string, 0, len(m.identities)+1)
	seen := map[string]bool{}
	add := func(key string) {
		key = strings.ToLower(strings.TrimSpace(key))
		if key != "" && key != allAccountsKey && !seen[key] {
			seen[key] = true
			keys = append(keys, key)
		}
	}
	for _, identity := range m.identities {
		add(identity.Key())
	}
	add(m.email)
	return keys
}

// refreshUnread schedules one request per account. Neither credential access nor
// cache I/O occurs until Bubble Tea executes a command. Cached results arrive
// before the live refresh, so an offline startup can still show marked totals.
func (m *Model) refreshUnread() tea.Cmd {
	state := m.unreadRegistry()
	var commands []tea.Cmd
	for _, key := range m.unreadKeys() {
		entry := state.accounts[key]
		if entry == nil {
			entry = &accountUnread{}
			state.accounts[key] = entry
		}
		if entry.loading {
			continue
		}
		entry.token++
		entry.loading = true
		entry.inFlight = entry.token
		token, dirty := entry.token, entry.dirty
		view := m.accountViews[key]
		if strings.EqualFold(m.email, key) {
			view = m
		}
		var service mailbox.Service
		var store *mailbox.Store
		var folders []mailbox.Folder
		if view != nil {
			store = view.store
			folders = append([]mailbox.Folder(nil), view.folders...)
			if view.online {
				service = view.service
			}
		}
		demo := m.demo
		commands = append(commands, func() tea.Msg {
			if store == nil && !demo {
				store, _ = mailbox.OpenStore(key)
			}
			if len(folders) == 0 && store != nil {
				folders, _ = store.Folders()
			}
			if dirty && store != nil {
				store.InvalidateUnreadCounts()
			}
			next := func() tea.Msg {
				result := unreadResult{key: key, token: token, folders: folders}
				svc := service
				if svc == nil {
					if demo {
						svc = mailbox.NewDemo()
					} else {
						var err error
						svc, err = account.OpenService(key)
						if err != nil {
							result.err = err
							return result
						}
						defer closeMailboxService(svc)
						svc = mailbox.WithStore(svc, store)
						account.AttachOperationJournal(svc, key)
					}
				}
				if len(result.folders) == 0 {
					var err error
					result.folders, err = svc.Folders()
					if err != nil {
						result.err = err
						return result
					}
					if store != nil {
						store.SaveFolders(result.folders)
					}
				}
				counter, ok := mailbox.As[mailbox.UnreadCounter](svc)
				if !ok {
					result.err = mailbox.ErrUnreadUnsupported
					return result
				}
				result.counts, result.err = counter.UnreadCounts()
				if result.err == nil {
					result.saved = time.Now()
				}
				return result
			}
			if store != nil && !dirty {
				counts, saved, err := store.UnreadCounts()
				if err == nil {
					return unreadResult{key: key, token: token, counts: counts, folders: folders, saved: saved, cached: true, next: next}
				}
			}
			return next()
		})
	}
	return tea.Batch(commands...)
}

func closeMailboxService(service mailbox.Service) {
	switch service := service.(type) {
	case interface{ Close() }:
		service.Close()
	case io.Closer:
		_ = service.Close()
	}
}

func (m *Model) acceptUnread(result unreadResult) tea.Cmd {
	if m.unread == nil {
		return nil
	}
	entry := m.unread.accounts[strings.ToLower(result.key)]
	if entry == nil {
		return nil
	}
	if !entry.loading || entry.inFlight != result.token {
		return nil
	}
	if entry.token != result.token {
		if result.cached {
			return result.next
		}
		entry.loading = false
		return m.refreshUnread()
	}
	entry.loading = result.cached
	if result.counts != nil || result.err == nil || errors.Is(result.err, mailbox.ErrUnreadUnsupported) {
		entry.counts = result.counts
	}
	if errors.Is(result.err, mailbox.ErrUnreadPending) {
		entry.counts = nil
	}
	if len(result.folders) > 0 {
		entry.folders = result.folders
	}
	if !result.saved.IsZero() {
		entry.saved = result.saved
	}
	entry.stale = result.cached || result.err != nil
	if !result.cached && result.err == nil {
		entry.dirty = false
	}
	return result.next
}

// Invalidate all labels for a changed account: a Gmail flag/move can affect many
// overlapping folders, so adjusting only the selected row would be misleading.
func (m *Model) invalidateUnread() tea.Cmd {
	keys := []string{m.email}
	if m.email == allAccountsKey {
		keys = m.unreadKeys()
	}
	return m.invalidateUnreadKeys(keys...)
}

func (m *Model) invalidateUnreadKeys(keys ...string) tea.Cmd {
	state := m.unreadRegistry()
	for _, key := range keys {
		key = strings.ToLower(key)
		entry := state.accounts[key]
		if entry == nil {
			entry = &accountUnread{}
			state.accounts[key] = entry
		}
		entry.counts = nil
		entry.token++
		entry.stale, entry.dirty = true, true
		// Let the one existing request finish before starting its replacement.
	}
	return m.refreshUnread()
}

// Numeric zero and unknown must remain visually distinct. A tilde says the last
// known count came from cache or its refresh failed, not that it is live.
func unreadBadge(count uint64, known, stale bool) string {
	if !known {
		return "?"
	}
	badge := strconv.FormatUint(count, 10)
	if stale {
		badge += "~"
	}
	return badge
}

func (m Model) folderUnreadBadge(path string) string {
	if m.email == allAccountsKey {
		if path == "inbox" {
			return m.accountUnreadBadge(allAccountsKey)
		}
		return "?"
	}
	if m.unread == nil {
		return "?"
	}
	entry := m.unread.accounts[strings.ToLower(m.email)]
	if entry == nil {
		return "?"
	}
	count, known := entry.counts[path]
	return unreadBadge(uint64(count), known, entry.stale)
}

// Account badges and the unified badge count Inbox only, never labels or virtual
// aggregates. The unified count is unknown until every included Inbox is known.
func (m Model) accountUnreadBadge(key string) string {
	if m.unread == nil {
		return "?"
	}
	keys := []string{strings.ToLower(key)}
	if key == allAccountsKey {
		keys = m.unreadKeys()
	}
	if len(keys) == 0 {
		return "?"
	}
	var total uint64
	stale := false
	for _, key := range keys {
		entry := m.unread.accounts[key]
		if entry == nil {
			return "?"
		}
		count, known := mailbox.InboxUnread(entry.folders, entry.counts)
		if !known {
			return "?"
		}
		total += uint64(count)
		stale = stale || entry.stale
	}
	return unreadBadge(total, true, stale)
}
