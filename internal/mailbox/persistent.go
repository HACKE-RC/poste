package mailbox

import (
	"context"
	"errors"
	"fmt"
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

func (p *Persistent) listPage(ctx context.Context, list pageLister, folder, query string, before, validity uint32, limit int) (Page, error) {
	if before != 0 && p.isLocalPage(folder, query, validity) {
		return p.Store.searchCached(folder, query, before, validity, limit, p.PendingChanges)
	}
	started := time.Now()
	result, err := list(ctx, p.Service, folder, query, before, validity, limit)
	if err != nil && ctx.Err() != nil {
		// An abandoned listing is not a provider outage; nobody wants the
		// cached page or the local search that would stand in for it.
		return Page{}, ctx.Err()
	}
	return p.pageResult(folder, query, before, validity, limit, result, err, started)
}

func (p *Persistent) pageResult(folder, query string, before, validity uint32, limit int, result Page, err error, started time.Time) (Page, error) {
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
	local, localErr := p.Store.searchCached(folder, query, before, validity, limit, p.PendingChanges)
	if localErr == nil {
		p.rememberLocalPage(folder, query, local.Validity)
	}
	return local, localErr
}

func (p *Persistent) savePages(folder, query string, before uint32, result Page, started time.Time) {
	for _, page := range SplitPages(result) {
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
		page.Notice += " · local queued changes"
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
	cached, cacheErr := p.Store.Letter(folder, m)
	if !m.IsDraft && cacheErr == nil && cached.HTMLKnown {
		return cached, nil
	}
	l, e := p.Service.Read(ctx, folder, m)
	if e == nil {
		p.Store.SaveLetter(folder, l)
	} else if ctx.Err() != nil {
		return Letter{}, ctx.Err()
	} else if cacheErr == nil {
		// Keep draft snapshots and older cached bodies readable offline; refresh
		// them on the next successful provider read.
		return cached, nil
	}
	return l, e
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
