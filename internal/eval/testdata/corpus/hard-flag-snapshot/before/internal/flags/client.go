package flags

import (
	"context"
	"hash/fnv"
	"sync"
)

// Flag is a feature flag as the flag service defines it.
type Flag struct {
	Key     string `json:"key"`
	Enabled bool   `json:"enabled"`
	Rollout int    `json:"rollout"`
}

// Source fetches the flag definitions.
type Source interface {
	Fetch(ctx context.Context) ([]Flag, error)
}

// Client answers flag questions from definitions loaded once at start.
type Client struct {
	src Source

	mu    sync.RWMutex
	flags map[string]Flag
}

// NewClient returns a Client reading from src.
func NewClient(src Source) *Client {
	return &Client{src: src}
}

// Load fetches the flag definitions.
func (c *Client) Load(ctx context.Context) error {
	defs, err := c.src.Fetch(ctx)
	if err != nil {
		return err
	}
	flags := make(map[string]Flag, len(defs))
	for _, f := range defs {
		flags[f.Key] = f
	}
	c.mu.Lock()
	c.flags = flags
	c.mu.Unlock()
	return nil
}

// Enabled reports whether the flag is on for the user.
func (c *Client) Enabled(key, userID string) bool {
	c.mu.RLock()
	f, ok := c.flags[key]
	c.mu.RUnlock()
	if !ok || !f.Enabled {
		return false
	}
	h := fnv.New32a()
	h.Write([]byte(key + "/" + userID))
	return int(h.Sum32()%100) < f.Rollout
}
