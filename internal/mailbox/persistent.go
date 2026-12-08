package mailbox

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

var ErrOffline = errors.New("message is not cached yet; reconnect with R")

type Persistent struct {
	Service
	Store          *Store
	pendingChanges func(time.Time) ([]Mutation, error)
	mu             sync.RWMutex
	localPages     map[string]bool
}

func WithStore(service Service, store *Store) Service {
	if store == nil {
		return service
	}
	return &Persistent{Service: service, Store: store}
}

func (p *Persistent) Unwrap() Service { return p.Service }

func (p *Persistent) Folders() ([]Folder, error) {
	f, e := p.Service.Folders()
	if e == nil {
		p.Store.SaveFolders(f)
	} else if cached, err := p.Store.Folders(); err == nil {
		return cached, nil
	}
	return f, e
}
func (p *Persistent) List(folder, query string, limit int) (Page, error) {
	return p.ListPage(context.Background(), folder, query, 0, 0, limit)
}

// pageLister is either the interactive or the background listing of a service.
type pageLister func(ctx context.Context, s Service, folder, query string, before, validity uint32, limit int) (Page, error)

func interactivePage(ctx context.Context, s Service, folder, query string, before, validity uint32, limit int) (Page, error) {
	return s.ListPage(ctx, folder, query, before, validity, limit)
}

func (p *Persistent) ListPage(ctx context.Context, folder, query string, before, validity uint32, limit int) (Page, error) {
	return p.listPage(ctx, interactivePage, folder, query, before, validity, limit)
}

func (p *Persistent) ListPageBackground(ctx context.Context, folder, query string, before, validity uint32, limit int) (Page, error) {
	return p.listPage(ctx, ListPageBackground, folder, query, before, validity, limit)
}

// SearchPreview searches only this account's cache. It never consults Service,
// so it remains usable while a provider is connecting or a live query is pending.
func (p *Persistent) SearchPreview(ctx context.Context, folder, query string, limit int) (Page, error) {
	if p.Store == nil {
		return Page{}, ErrOffline
	}
	page, err := p.Store.searchCached(ctx, folder, query, 0, 0, limit, p.PendingChanges, true)
	if err != nil {
		return Page{}, err
	}
	page.NextBefore, page.Validity = 0, 0
	page.Notice = appendNotice("Incomplete local preview", page.Notice)
	return page, nil
}

func (p *Persistent) listPage(ctx context.Context, list pageLister, folder, query string, before, validity uint32, limit int) (Page, error) {
	if before != 0 && p.isLocalPage(folder, query, validity) {
		return p.Store.searchCached(ctx, folder, query, before, validity, limit, p.PendingChanges, false)
	}
	started := time.Now()
	result, err := list(ctx, p.Service, folder, query, before, validity, limit)
	if err != nil && ctx.Err() != nil {
		// An abandoned listing is not a provider outage; nobody wants the
		// cached page or the local search that would stand in for it.
		return Page{}, ctx.Err()
	}
	return p.pageResult(ctx, folder, query, before, validity, limit, result, err, started)
}

func (p *Persistent) pageResult(ctx context.Context, folder, query string, before, validity uint32, limit int, result Page, err error, started time.Time) (Page, error) {
	if err == nil {
		p.savePages(folder, query, before, result, started)
		return p.projectPage(folder, result, started)
	}
	if errors.Is(err, ErrMailboxChanged) {
		return Page{}, err
	}
	if query == "" {
		if cached, saved, cacheErr := p.Store.Page(folder, query, before); cacheErr == nil {
			if before != 0 && validity != cached.Validity {
				return Page{}, ErrMailboxChanged
			}
			cached.Notice = "Cached page · " + saved.Local().Format("Jan 2, 15:04") + " · provider unavailable"
			return p.projectPage(folder, cached, saved)
		}
	}
	local, localErr := p.Store.searchCached(ctx, folder, query, before, validity, limit, p.PendingChanges, false)
	if localErr == nil {
		p.rememberLocalPage(folder, query, local.Validity)
	}
	return local, localErr
}

func (p *Persistent) savePages(folder, query string, before uint32, result Page, started time.Time) {
	pages := []Page{result}
	if !hasOpaqueCursors(p.Service) {
		pages = SplitPages(result)
	}
	for _, page := range pages {
		p.Store.write(pageFile(folder, query, before), searchablePage{pageSnapshot{page, started}, folder, query})
		before = page.NextBefore
	}
}

func (p *Persistent) rememberLocalPage(folder, query string, validity uint32) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.localPages == nil || len(p.localPages) >= 32 {
		p.localPages = map[string]bool{}
	}
	p.localPages[localPageKey(folder, query, validity)] = true
}

func (p *Persistent) PendingChanges(since time.Time) ([]Mutation, error) {
	p.mu.RLock()
	fn := p.pendingChanges
	p.mu.RUnlock()
	if fn == nil {
		return nil, nil
	}
	return fn(since)
}

// SetPendingChanges installs the account journal without making mailbox depend
// on account. Configure wrappers before sharing them with concurrent readers.
func (p *Persistent) SetPendingChanges(fn func(time.Time) ([]Mutation, error)) {
	p.mu.Lock()
	p.pendingChanges = fn
	p.mu.Unlock()
}

func (p *Persistent) projectPage(folder string, page Page, since time.Time) (Page, error) {
	changes, err := p.PendingChanges(since)
	if err != nil {
		return Page{}, err
	}
	messages := make([]Message, 0, len(page.Messages))
	for _, msg := range page.Messages {
		projected, visible := ProjectMessage(folder, msg, changes)
		if visible {
			messages = append(messages, projected)
		} else if page.Total > 0 {
			page.Total--
		}
	}
	page.Messages = messages
	if len(changes) > 0 {
		page.Notice = appendNotice(page.Notice, "local queued changes")
	}
	floor, err := p.Store.ProjectionFloor()
	if err != nil {
		return Page{}, err
	}
	if !floor.IsZero() && !since.After(floor) {
		return Page{}, ErrMailboxChanged
	}
	return page, nil
}

func localPageKey(folder, query string, validity uint32) string {
	return fmt.Sprintf("%s\x00%s\x00%d", folder, query, validity)
}
func (p *Persistent) isLocalPage(folder, query string, validity uint32) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.localPages[localPageKey(folder, query, validity)]
}

// Read answers from the disk cache when it holds the complete message. An
// abandoned provider read reports ctx.Err() rather than an older cached copy:
// nobody is waiting for it, and a caller sharing the read must not take a
// stale draft for the provider's answer.
func (p *Persistent) Read(ctx context.Context, folder string, m Message) (Letter, error) {
	cached, have, complete := p.cachedCopy(folder, m)
	if complete {
		return cached, nil
	}
	letter, err := p.Service.Read(ctx, folder, m)
	read := p.settle(ctx, folder, ReadResult{letter, err}, cached, have)
	return read.Letter, read.Err
}

// ReadEach answers what it can from the disk cache and reads the rest from
// the provider together, saving each message as it arrives.
func (p *Persistent) ReadEach(ctx context.Context, folder string, msgs []Message, each func(n int, result ReadResult)) {
	type diskCopy struct {
		letter Letter
		have   bool
	}
	var missing []Message
	var at []int
	var copies []diskCopy
	for i, m := range msgs {
		cached, have, complete := p.cachedCopy(folder, m)
		if complete {
			each(i, ReadResult{Letter: cached})
			continue
		}
		missing, at, copies = append(missing, m), append(at, i), append(copies, diskCopy{cached, have})
	}
	ReadEach(ctx, p.Service, folder, missing, func(n int, read ReadResult) {
		each(at[n], p.settle(ctx, folder, read, copies[n].letter, copies[n].have))
	})
}

// cachedCopy returns the disk copy of m, whether there is one, and whether it
// answers the read without the provider. A draft is always read again.
func (p *Persistent) cachedCopy(folder string, m Message) (cached Letter, have, complete bool) {
	cached, err := p.Store.Letter(folder, m)
	return cached, err == nil, err == nil && !m.IsDraft && cached.HTMLKnown
}

// settle turns the provider's answer into the reader's: saved when it
// succeeded, ctx.Err() when it was abandoned, and the older disk copy when
// the provider failed, so drafts and cached bodies stay readable offline.
func (p *Persistent) settle(ctx context.Context, folder string, read ReadResult, cached Letter, have bool) ReadResult {
	switch {
	case read.Err == nil:
		p.Store.SaveLetter(folder, read.Letter)
	case ctx.Err() != nil:
		return ReadResult{Err: ctx.Err()}
	case have:
		return ReadResult{Letter: cached}
	}
	return read
}

func appendNotice(base, extra string) string {
	base = strings.TrimSpace(base)
	extra = strings.TrimSpace(extra)
	switch {
	case base == "":
		return extra
	case extra == "":
		return base
	default:
		return base + " · " + extra
	}
}

// Offline permits reading cached messages before the keyring or network is ready.
type Offline struct{ Provider string }

func (Offline) Folders() ([]Folder, error)             { return nil, ErrOffline }
func (Offline) List(string, string, int) (Page, error) { return Page{}, ErrOffline }
func (Offline) ListPage(context.Context, string, string, uint32, uint32, int) (Page, error) {
	return Page{}, ErrOffline
}
func (Offline) Read(context.Context, string, Message) (Letter, error) {
	return Letter{}, ErrOffline
}
func (Offline) Flag(string, Message, Flag, bool) error { return ErrOffline }
func (Offline) Move(string, Message, string) error     { return ErrOffline }
func (Offline) Send(Draft) error                       { return ErrOffline }
