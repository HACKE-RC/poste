package ui

import "sync"

// byteLRU is a thread-safe, bounded LRU cache capped by both entry count and
// total estimated bytes.
type byteLRU[K comparable, V any] struct {
	mu         sync.Mutex
	maxEntries int
	maxBytes   int
	bytes      int
	order      []K
	entries    map[K]byteLRUEntry[V]
}

type byteLRUEntry[V any] struct {
	value V
	size  int
}

func newByteLRU[K comparable, V any](maxEntries, maxBytes int) *byteLRU[K, V] {
	return &byteLRU[K, V]{
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
	}
}

func (c *byteLRU[K, V]) get(key K) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		var zero V
		return zero, false
	}
	for i, k := range c.order {
		if k == key {
			c.order = append(append(c.order[:i], c.order[i+1:]...), key)
			break
		}
	}
	return entry.value, true
}

func (c *byteLRU[K, V]) put(key K, value V, size int) {
	if size < 0 {
		size = 0
	}
	if c.maxBytes > 0 && size > c.maxBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[K]byteLRUEntry[V], c.maxEntries)
	}
	if _, exists := c.entries[key]; exists {
		return
	}
	for len(c.order) > 0 && (len(c.order) >= c.maxEntries || (c.maxBytes > 0 && c.bytes+size > c.maxBytes)) {
		old := c.order[0]
		c.order = c.order[1:]
		if prev, ok := c.entries[old]; ok {
			c.bytes -= prev.size
			delete(c.entries, old)
		}
	}
	c.entries[key] = byteLRUEntry[V]{value: value, size: size}
	c.order = append(c.order, key)
	c.bytes += size
}

func (c *byteLRU[K, V]) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = nil
	c.order = nil
	c.bytes = 0
}
