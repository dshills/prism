package cache

import "sync"

// Cache holds values up to a total size.
type Cache struct {
	mu      sync.Mutex
	entries map[string][]byte
	order   []string // oldest first
	size    int
	limit   int
}

func New(limit int) *Cache {
	return &Cache{entries: map[string][]byte{}, limit: limit}
}

// Get returns the value under key.
func (c *Cache) Get(key string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.entries[key]
	return v, ok
}
