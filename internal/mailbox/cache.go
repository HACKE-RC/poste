package mailbox

import (
	"container/list"
	"context"
	"errors"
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

// pendingRead is one provider read shared by every caller asking for the same
// message while it runs.
type pendingRead struct {
	done    chan struct{}
	letter  Letter
	err     error
	isDraft bool

	// Guarded by Cached.mu.
	wanted    int                // callers still waiting for the answer
	stop      context.CancelFunc // ends the provider read
	abandoned bool               // its last caller left before it answered

	// unanswered is set before done closes: a batch gave the read up, so its
	// error is the batch's and a caller that joined asks again.
	unanswered bool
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

// Read returns the message, from memory when it is there. Callers asking for
// the same message share one provider read. That read runs while any of them
// still wants the answer and is abandoned when the last one's ctx ends, so a
// caller that leaves never takes the message from one that stays.
func (c *Cached) Read(ctx context.Context, folder string, msg Message) (Letter, error) {
	key := messageKey{folder, msg.Validity, msg.UID}
	for {
		c.mu.Lock()
		p := c.pending[key]
		if p == nil || p.isDraft == msg.IsDraft {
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
		}
		started := p == nil
		if started {
			p = c.startLocked(key, folder, msg)
		}
		// A read of the other kind, or one already abandoned, is waited out
		// and then asked again: its result is not this caller's answer.
		answers := p.isDraft == msg.IsDraft && !p.abandoned
		if answers {
			p.wanted++
		}
		c.mu.Unlock()
		select {
		case <-p.done:
		case <-ctx.Done():
			if answers {
				c.leave(p)
			}
			return Letter{}, ctx.Err()
		}
		if !answers || p.unanswered {
			continue
		}
		letter := p.letter
		if !started {
			letter.Message = msg
		}
		return letter, p.err
	}
}

// startLocked begins the provider read for key on its own context, which
// leave ends once nobody waits for the answer.
func (c *Cached) startLocked(key messageKey, folder string, msg Message) *pendingRead {
	ctx, stop := context.WithCancel(context.Background())
	p := &pendingRead{done: make(chan struct{}), isDraft: msg.IsDraft, stop: stop}
	c.pending[key] = p
	go func() {
		letter, err := c.Service.Read(ctx, folder, msg)
		stop()
		c.mu.Lock()
		defer c.mu.Unlock()
		p.letter, p.err = letter, err
		delete(c.pending, key)
		if err == nil && letter.HTMLKnown && !msg.IsDraft {
			c.rememberLocked(key, letter)
		}
		// Wake the callers last: everything they may look at is settled.
		close(p.done)
	}()
	return p
}

func (c *Cached) leave(p *pendingRead) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p.wanted--
	if p.wanted == 0 {
		p.abandoned = true
		p.stop()
	}
}

// ReadEach reads the messages that are neither in memory nor already being
// read with one batch, and joins the reads already running. A caller that
// asks for one of the batch's messages meanwhile gets it when the batch has
// it, without waiting for the batch's other messages.
func (c *Cached) ReadEach(ctx context.Context, folder string, msgs []Message, each func(n int, result ReadResult)) {
	var batch []Message
	var at []int
	var reads []*pendingRead
	var elsewhere []int
	type cachedHit struct {
		index  int
		letter Letter
	}
	var hits []cachedHit
	c.mu.Lock()
	for i, msg := range msgs {
		key := messageKey{folder, msg.Validity, msg.UID}
		if c.pending[key] != nil {
			elsewhere = append(elsewhere, i)
			continue
		}
		if e := c.entries[key]; e != nil {
			if !msg.IsDraft {
				c.lru.MoveToFront(e)
				letter := e.Value.(cachedLetter).letter
				letter.Message = msg
				hits = append(hits, cachedHit{i, letter})
				continue
			}
			c.evictLocked(e)
		}
		// The batch itself counts as one caller, so nobody leaving stops it.
		p := &pendingRead{done: make(chan struct{}), isDraft: msg.IsDraft, wanted: 1, stop: func() {}}
		c.pending[key] = p
		batch, at, reads = append(batch, msg), append(at, i), append(reads, p)
	}
	c.mu.Unlock()
	for _, h := range hits {
		each(h.index, ReadResult{Letter: h.letter})
	}
	answered := make([]bool, len(batch))
	answer := func(n int, read ReadResult) {
		p, msg := reads[n], batch[n]
		key := messageKey{folder, msg.Validity, msg.UID}
		c.mu.Lock()
		p.letter, p.err = read.Letter, read.Err
		p.unanswered = read.Err != nil && ctx.Err() != nil
		delete(c.pending, key)
		if read.Err == nil && read.Letter.HTMLKnown && !msg.IsDraft {
			c.rememberLocked(key, read.Letter)
		}
		close(p.done)
		c.mu.Unlock()
		answered[n] = true
		each(at[n], read)
	}
	ReadEach(ctx, c.Service, folder, batch, answer)
	for n := range batch {
		if !answered[n] {
			// Nobody may be left waiting for a message its provider forgot.
			answer(n, ReadResult{Err: errUnanswered})
		}
	}
	for _, i := range elsewhere {
		letter, err := c.Read(ctx, folder, msgs[i])
		each(i, ReadResult{letter, err})
	}
}

var errUnanswered = errors.New("the mail provider did not answer for this message")

func (c *Cached) rememberLocked(key messageKey, letter Letter) {
	size := len(letter.Body) + len(letter.HTML)
	for _, a := range letter.Attachments {
		size += len(a.Data)
	}
	if size > cacheBytes {
		return
	}
	if existing, ok := c.entries[key]; ok {
		c.evictLocked(existing)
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
