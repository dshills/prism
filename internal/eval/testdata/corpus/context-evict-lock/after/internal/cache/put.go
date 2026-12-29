package cache

// Put stores value under key, dropping the oldest entries when the cache
// would go over its limit. A value larger than the limit is not stored.
func (c *Cache) Put(key string, value []byte) {
	if len(value) > c.limit {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if old, ok := c.entries[key]; ok {
		c.size += len(value) - len(old)
		c.entries[key] = value
	} else {
		c.size += len(value)
		c.entries[key] = value
		c.order = append(c.order, key)
	}
	for c.size > c.limit {
		c.Remove(c.order[0])
	}
}
