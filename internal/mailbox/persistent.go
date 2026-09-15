package mailbox

import "errors"

var ErrOffline = errors.New("message is not cached yet; reconnect with R")

type Persistent struct {
	Service
	Store *Store
}

func WithStore(service Service, store *Store) Service {
	if store == nil {
		return service
	}
	return &Persistent{service, store}
}
func (p *Persistent) Folders() ([]Folder, error) {
	f, e := p.Service.Folders()
	if e == nil {
		p.Store.SaveFolders(f)
	}
	return f, e
}
func (p *Persistent) List(folder, query string, limit int) (Page, error) {
	return p.ListPage(folder, query, 0, 0, limit)
}
func (p *Persistent) ListPage(folder, query string, before, validity uint32, limit int) (Page, error) {
	result, e := p.Service.ListPage(folder, query, before, validity, limit)
	p.savePageResult(folder, query, before, result, e)
	return result, e
}
func (p *Persistent) ListPageBackground(folder, query string, before, validity uint32, limit int) (Page, error) {
	result, e := ListPageBackground(p.Service, folder, query, before, validity, limit)
	p.savePageResult(folder, query, before, result, e)
	return result, e
}
func (p *Persistent) savePageResult(folder, query string, before uint32, result Page, err error) {
	if err == nil {
		for _, page := range SplitPages(result) {
			p.Store.SavePage(folder, query, before, page)
			before = page.NextBefore
		}
	}
}
func (p *Persistent) Read(folder string, m Message) (Letter, error) {
	cached, cacheErr := p.Store.Letter(folder, m)
	if cacheErr == nil && cached.HTMLKnown {
		return cached, nil
	}
	l, e := p.Service.Read(folder, m)
	if e == nil {
		p.Store.SaveLetter(folder, l)
	} else if cacheErr == nil {
		// Old caches remain readable offline. Upgrade their MIME content on
		// the next successful read without discarding the existing body.
		return cached, nil
	}
	return l, e
}

// Offline permits reading cached messages before the keyring or network is ready.
type Offline struct{}

func (Offline) Folders() ([]Folder, error)                                 { return nil, ErrOffline }
func (Offline) List(string, string, int) (Page, error)                     { return Page{}, ErrOffline }
func (Offline) ListPage(string, string, uint32, uint32, int) (Page, error) { return Page{}, ErrOffline }
func (Offline) Read(string, Message) (Letter, error)                       { return Letter{}, ErrOffline }
func (Offline) Flag(string, Message, string, bool) error                   { return ErrOffline }
func (Offline) Move(string, Message, string) error                         { return ErrOffline }
func (Offline) Send(Draft) error                                           { return ErrOffline }
