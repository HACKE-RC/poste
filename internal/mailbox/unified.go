package mailbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Source preserves the provider's identity independently of the merged row UID.
// Never send a merged UID to a provider.
type Source struct {
	Account, Folder string
	Message         Message
}
type UnifiedSource struct {
	Key     string
	Service Service
	Store   *Store
	Open    func() (Service, error)
	// PendingChanges permits journal projection before Open has connected.
	PendingChanges func(time.Time) ([]Mutation, error)
	mu             sync.Mutex
	folders        []Folder
}

func (s *UnifiedSource) connect() (Service, []Folder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Service == nil {
		if s.Open == nil {
			return nil, nil, errors.New("account unavailable")
		}
		service, err := s.Open()
		if err != nil {
			return nil, nil, err
		}
		s.Service = service
	}
	if len(s.folders) == 0 {
		f, err := s.Service.Folders()
		if err != nil {
			return nil, nil, err
		}
		s.folders = f
	}
	return s.Service, s.folders, nil
}
func sourceFolder(folders []Folder, role FolderRole) (string, error) {
	for _, f := range folders {
		if f.Role == role {
			return f.Path, nil
		}
	}
	return "", fmt.Errorf("mailbox %s is unavailable", role)
}

type unifiedPart struct {
	messages       []Message
	next, validity uint32
	total          int
	started        bool
}
type unifiedPage struct {
	role  FolderRole
	query string
	parts []unifiedPart
}
type Unified struct {
	sources []*UnifiedSource
	listMu  sync.Mutex
	pages   map[uint32]*unifiedPage
	epoch   uint32
	mu      sync.Mutex
	ids     map[string]uint32
}

func NewUnified(sources []*UnifiedSource) *Unified {
	return &Unified{sources: sources, pages: map[uint32]*unifiedPage{}, ids: map[string]uint32{}}
}
func (u *Unified) Folders() ([]Folder, error) {
	return []Folder{{"Inbox", "inbox", FolderInbox}, {"Starred", "starred", FolderStarred}, {"Sent", "sent", FolderSent}, {"All mail", "all", FolderAll}, {"Trash", "trash", FolderTrash}}, nil
}
func (u *Unified) source(key string) (*UnifiedSource, error) {
	for _, s := range u.sources {
		if s.Key == key {
			return s, nil
		}
	}
	return nil, errors.New("the message's account is no longer available")
}
func (u *Unified) Wrap(key, folder string, msg Message) Message {
	if msg.Source != nil {
		return msg
	}
	original := msg
	identity := fmt.Sprintf("%s\x00%s\x00%d:%d:%s:%s", key, folder, msg.Validity, msg.UID, msg.RemoteID, msg.GmailID)
	u.mu.Lock()
	id := u.ids[identity]
	if id == 0 {
		id = uint32(len(u.ids) + 1)
		u.ids[identity] = id
	}
	u.mu.Unlock()
	msg.UID = id
	msg.Validity = 1
	msg.Source = &Source{key, folder, original}
	if msg.ThreadID != "" {
		b, _ := json.Marshal([]string{key, folder, msg.ThreadID})
		msg.ThreadID = string(b)
	}
	return msg
}
func (u *Unified) CachedLetter(msg Message) (Letter, error) {
	if msg.Source == nil {
		return Letter{}, errors.New("message account missing")
	}
	s, err := u.source(msg.Source.Account)
	if err != nil {
		return Letter{}, err
	}
	if s.Store == nil {
		return Letter{}, errors.New("message is not cached")
	}
	l, err := s.Store.Letter(msg.Source.Folder, msg.Source.Message)
	l.Message = msg
	return l, err
}

func (u *Unified) connect(account string) (Service, []Folder, error) {
	s, err := u.source(account)
	if err != nil {
		return nil, nil, err
	}
	return s.connect()
}

func (u *Unified) List(folder, query string, limit int) (Page, error) {
	return u.ListPage(context.Background(), folder, query, 0, 0, limit)
}

// SearchPreview merges only sources with a cached role mapping. In particular,
// it never calls connect, Open, Folders on a provider, or the live page machinery.
func (u *Unified) SearchPreview(ctx context.Context, folder, query string, limit int) (Page, error) {
	if err := ctx.Err(); err != nil {
		return Page{}, err
	}
	if limit <= 0 {
		return Page{}, errors.New("invalid local page size")
	}
	limit = min(limit, searchIndexRows)
	if _, err := localTerms(query); err != nil {
		return Page{}, err
	}
	type cachedRow struct {
		message         Message
		account, folder string
	}
	var rows []cachedRow
	result := Page{Notice: localPreviewNotice}
	var unavailable bool
	for _, src := range u.sources {
		if err := ctx.Err(); err != nil {
			return Page{}, err
		}
		store, pending := src.Store, src.PendingChanges
		// connect holds mu during sign-in. A preview must never wait for it.
		// The explicitly supplied journal is usable even during that interval.
		if src.mu.TryLock() {
			service := src.Service
			src.mu.Unlock()
			if persistent, ok := As[*Persistent](service); ok {
				if store == nil {
					store = persistent.Store
				}
				if pending == nil {
					pending = persistent.PendingChanges
				}
			}
		} else if pending == nil {
			unavailable = true
			continue
		}
		if store == nil {
			unavailable = true
			continue
		}
		folders, err := store.Folders()
		if err != nil {
			unavailable = true
			continue
		}
		path, err := sourceFolder(folders, FolderRole(folder))
		if err != nil {
			unavailable = true
			continue
		}
		page, err := store.searchCached(ctx, path, query, 0, 0, limit, pending, true)
		if err != nil {
			if ctx.Err() != nil {
				return Page{}, ctx.Err()
			}
			unavailable = true
			continue
		}
		result.Total += page.Total
		if page.Notice != LocalCacheNotice {
			result.Notice = appendNotice("Incomplete local preview", page.Notice)
		}
		for _, msg := range page.Messages {
			rows = append(rows, cachedRow{msg, src.Key, path})
		}
		sort.Slice(rows, func(i, j int) bool {
			if !rows[i].message.Date.Equal(rows[j].message.Date) {
				return rows[i].message.Date.After(rows[j].message.Date)
			}
			if rows[i].account != rows[j].account {
				return rows[i].account < rows[j].account
			}
			return localMessageKey(rows[i].message) < localMessageKey(rows[j].message)
		})
		// Keep at most one page between sources, not all account matches.
		rows = rows[:min(len(rows), limit)]
	}
	if err := ctx.Err(); err != nil {
		return Page{}, err
	}
	if unavailable {
		result.Notice = appendNotice(result.Notice, "some account caches or mailbox mappings unavailable")
	}
	for _, row := range rows {
		result.Messages = append(result.Messages, u.Wrap(row.account, row.folder, row.message))
	}
	return result, nil
}

// ListPage holds listMu for the whole fan-out, so an abandoned listing must
// stop every account's request or the listing that replaced it would wait.
func (u *Unified) ListPage(ctx context.Context, folder, query string, before, validity uint32, limit int) (Page, error) {
	u.listMu.Lock()
	defer u.listMu.Unlock()
	if err := ctx.Err(); err != nil {
		return Page{}, err
	}
	if limit <= 0 {
		return Page{}, errors.New("invalid page size")
	}
	state, validity, err := u.snapshot(folder, query, before, validity)
	if err != nil {
		return Page{}, err
	}
	offset := 0
	if before > 0 {
		offset = int(before) - 1
	}
	warnings := u.fillParts(ctx, state, before != 0, offset+limit)
	if err := ctx.Err(); err != nil {
		return Page{}, err
	}
	var merged []Message
	total := 0
	more := false
	started := false
	for _, p := range state.parts {
		merged = append(merged, p.messages...)
		total += p.total
		more = more || p.next != 0
		started = started || p.started
	}
	if !started && len(warnings) > 0 {
		return Page{}, errors.New(strings.Join(warnings, "; "))
	}
	sort.SliceStable(merged, func(i, j int) bool {
		if merged[i].Date.Equal(merged[j].Date) {
			return merged[i].UID < merged[j].UID
		}
		return merged[i].Date.After(merged[j].Date)
	})
	start := min(offset, len(merged))
	end := min(start+limit, len(merged))
	next := uint32(0)
	if end < len(merged) || more {
		next = uint32(end + 1)
	}
	return Page{
		Messages:   append([]Message(nil), merged[start:end]...),
		Total:      total,
		NextBefore: next,
		Validity:   validity,
		Notice:     strings.Join(warnings, "; "),
	}, nil
}

// snapshot opens a new merged listing for a first page and resumes the recorded
// one for later pages: an offset only has meaning within the listing it came from.
func (u *Unified) snapshot(folder, query string, before, validity uint32) (*unifiedPage, uint32, error) {
	if before != 0 {
		state := u.pages[validity]
		if state == nil || state.role != FolderRole(folder) || state.query != query {
			return nil, 0, ErrMailboxChanged
		}
		return state, validity, nil
	}
	u.epoch++
	state := &unifiedPage{role: FolderRole(folder), query: query, parts: make([]unifiedPart, len(u.sources))}
	u.pages[u.epoch] = state
	// Keep recent pagination snapshots, not an unbounded search archive.
	for id := range u.pages {
		if id+8 < u.epoch {
			delete(u.pages, id)
		}
	}
	return state, u.epoch, nil
}

// fillParts buffers every account concurrently and reports, in account order,
// which of them could not contribute.
func (u *Unified) fillParts(ctx context.Context, state *unifiedPage, continuing bool, need int) []string {
	notices := make([]string, len(u.sources))
	var wg sync.WaitGroup
	for i, src := range u.sources {
		wg.Go(func() {
			part := &state.parts[i]
			if continuing && !part.started {
				notices[i] = src.Key + ": refresh to retry this account"
				return
			}
			if err := u.fillPart(ctx, src, part, state.role, state.query, need); err != nil {
				notices[i] = src.Key + ": " + err.Error()
			}
		})
	}
	wg.Wait()
	var warnings []string
	for _, notice := range notices {
		if notice != "" {
			warnings = append(warnings, notice)
		}
	}
	return warnings
}

func (u *Unified) fillPart(ctx context.Context, src *UnifiedSource, part *unifiedPart, role FolderRole, query string, need int) error {
	service, folders, err := src.connect()
	if err != nil {
		return err
	}
	path, err := sourceFolder(folders, role)
	if err != nil {
		return err
	}
	for !part.started || (len(part.messages) < need && part.next != 0) {
		page, err := ListPageBackground(ctx, service, path, query, part.next, part.validity, PageSize)
		if err != nil {
			return err
		}
		for _, msg := range page.Messages {
			part.messages = append(part.messages, u.Wrap(src.Key, path, msg))
		}
		prior := part.next
		part.started = true
		part.total = page.Total
		part.next = page.NextBefore
		part.validity = page.Validity
		if part.next != 0 && part.next == prior {
			return errors.New("mailbox pagination did not advance")
		}
	}
	return nil
}

func (u *Unified) Read(ctx context.Context, _ string, msg Message) (Letter, error) {
	if msg.Source == nil {
		return Letter{}, errors.New("message account missing")
	}
	service, _, err := u.connect(msg.Source.Account)
	if err != nil {
		return Letter{}, err
	}
	l, err := service.Read(ctx, msg.Source.Folder, msg.Source.Message)
	l.Message = msg
	return l, err
}

func (u *Unified) Flag(folder string, msg Message, flag Flag, value bool) error {
	_, err := u.Apply(Mutation{Kind: MutationFlag, Folder: folder, Message: msg, Flag: flag, Value: value})
	return err
}

func (u *Unified) Move(folder string, msg Message, destination string) error {
	_, err := u.Apply(Mutation{Kind: MutationMove, Folder: folder, Message: msg, Destination: destination})
	return err
}

func (u *Unified) Send(Draft) error { return errors.New("choose a sending account first") }

func (u *Unified) Apply(change Mutation) (Receipt, error) {
	if change.Message.Source == nil {
		return Receipt{}, errors.New("message account missing")
	}
	origin := change.Message.Source
	service, folders, err := u.connect(origin.Account)
	if err != nil {
		return Receipt{}, err
	}
	native := change
	native.Folder = origin.Folder
	native.Message = origin.Message
	if native.Kind == MutationMove {
		native.Destination, err = sourceFolder(folders, FolderRole(change.Destination))
		if err != nil {
			return Receipt{}, err
		}
	}
	receipt, err := Apply(service, native)
	if err != nil {
		return Receipt{}, err
	}
	u.updateSnapshots(change)
	afterFolder := change.Folder
	if change.Kind == MutationMove {
		afterFolder = change.Destination
	}
	return Receipt{
		Mutation:      change,
		Before:        MailState{Folder: change.Folder, Message: change.Message},
		After:         MailState{Folder: afterFolder, Message: u.Wrap(origin.Account, receipt.After.Folder, receipt.After.Message)},
		Undoable:      receipt.Undoable,
		SourceAccount: origin.Account,
		SourceReceipt: &receipt,
	}, nil
}

func (u *Unified) updateSnapshots(change Mutation) {
	u.listMu.Lock()
	defer u.listMu.Unlock()
	if change.Kind != MutationFlag {
		// Offsets from before a move cannot safely describe the new merged order.
		// The UI handles ErrMailboxChanged by refreshing the first page.
		u.pages = make(map[uint32]*unifiedPage)
		return
	}
	for _, page := range u.pages {
		for i := range page.parts {
			for j := range page.parts[i].messages {
				msg := &page.parts[i].messages[j]
				if msg.UID == change.Message.UID {
					SetMessageFlag(msg, change.Flag, change.Value)
				}
			}
		}
	}
}

func (u *Unified) Undo(receipt Receipt) error {
	if receipt.SourceReceipt == nil {
		return ErrUndoUnavailable
	}
	service, _, err := u.connect(receipt.SourceAccount)
	if err != nil {
		return err
	}
	if err := Undo(service, *receipt.SourceReceipt); err != nil {
		return err
	}
	u.listMu.Lock()
	u.pages = make(map[uint32]*unifiedPage)
	u.listMu.Unlock()
	return nil
}

func (u *Unified) Thread(folder, id string, before, validity uint32) (Thread, error) {
	var identity []string
	if json.Unmarshal([]byte(id), &identity) != nil || len(identity) != 3 {
		return Thread{}, ErrThreadUnavailable
	}
	service, folders, err := u.connect(identity[0])
	if err != nil {
		return Thread{}, err
	}
	t, ok := As[Threader](service)
	if !ok {
		return Thread{}, ErrThreadUnavailable
	}
	path := identity[1]
	if folder == "all" {
		if p, e := sourceFolder(folders, FolderAll); e == nil {
			path = p
		}
	}
	result, err := t.Thread(path, identity[2], before, validity)
	for i := range result.Entries {
		entry := &result.Entries[i]
		entry.Message = u.Wrap(identity[0], entry.Folder, entry.Message)
	}
	return result, err
}
