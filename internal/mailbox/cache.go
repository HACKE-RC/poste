package mailbox

import (
	"container/list"
	"sync"
)

type messageKey struct {
	folder        string
	validity, uid uint32
}
type cachedLetter struct {
	key    messageKey
	letter Letter
	bytes  int
}
type pendingRead struct {
	done    chan struct{}
	letter  Letter
	err     error
	isDraft bool
}

const (
	cacheEntries = 32
	cacheBytes   = 32 << 20
)

// Cached keeps at most 32 messages / 32 MiB in memory. No mail is written to disk.
// Non-draft bodies are immutable for a mailbox UID; current metadata comes from List.
type Cached struct {
	Service
	mu      sync.Mutex
	entries map[messageKey]*list.Element
	lru     *list.List
	pending map[messageKey]*pendingRead
	bytes   int
}

func NewCache(s Service) *Cached {
	return &Cached{
		Service: s,
		entries: make(map[messageKey]*list.Element),
		lru:     list.New(),
		pending: make(map[messageKey]*pendingRead),
	}
}

func (c *Cached) Unwrap() Service { return c.Service }

func (c *Cached) Read(folder string, msg Message) (Letter, error) {
	key := messageKey{folder, msg.Validity, msg.UID}
	c.mu.Lock()
	for p := c.pending[key]; p != nil && p.isDraft != msg.IsDraft; p = c.pending[key] {
		c.mu.Unlock()
		<-p.done
		c.mu.Lock()
	}
	if e := c.entries[key]; e != nil {
		if !msg.IsDraft {
			c.lru.MoveToFront(e)
			letter := e.Value.(cachedLetter).letter
			c.mu.Unlock()
			letter.Message = msg
			return letter, nil
		}
		c.evictLocked(e)
	}
	if p := c.pending[key]; p != nil {
		c.mu.Unlock()
		<-p.done
		letter := p.letter
		letter.Message = msg
		return letter, p.err
	}
	p := &pendingRead{done: make(chan struct{}), isDraft: msg.IsDraft}
	c.pending[key] = p
	c.mu.Unlock()
	letter, err := c.Service.Read(folder, msg)
	c.mu.Lock()
	defer c.mu.Unlock()
	p.letter, p.err = letter, err
	delete(c.pending, key)
	close(p.done)
	if err == nil && letter.HTMLKnown && !msg.IsDraft {
		c.rememberLocked(key, letter)
	}
	return letter, err
}

func (c *Cached) rememberLocked(key messageKey, letter Letter) {
	size := len(letter.Body) + len(letter.HTML)
	for _, a := range letter.Attachments {
		size += len(a.Data)
	}
	if size > cacheBytes {
		return
	}
	c.entries[key] = c.lru.PushFront(cachedLetter{key, letter, size})
	c.bytes += size
	for c.lru.Len() > cacheEntries || c.bytes > cacheBytes {
		c.evictLocked(c.lru.Back())
	}
}

func (c *Cached) evictLocked(e *list.Element) {
	entry := e.Value.(cachedLetter)
	c.bytes -= entry.bytes
	delete(c.entries, entry.key)
	c.lru.Remove(e)
}
