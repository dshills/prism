package flags

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"sync/atomic"
	"time"
)

// Flag is a feature flag as the flag service defines it.
type Flag struct {
	Key      string    `json:"key"`
	Enabled  bool      `json:"enabled"`
	Rollout  int       `json:"rollout"`
	Allow    []string  `json:"allow,omitempty"`
	Deny     []string  `json:"deny,omitempty"`
	Variants []Variant `json:"variants,omitempty"`
}

// Variant is one arm of an experiment, chosen in proportion to its weight.
type Variant struct {
	Name   string `json:"name"`
	Weight int    `json:"weight"`
}

// ErrNotModified is returned by a Source when the definitions have not
// changed since the given ETag.
var ErrNotModified = errors.New("flags: not modified")

// Source fetches the flag definitions and their ETag.
type Source interface {
	Fetch(ctx context.Context, etag string) ([]Flag, string, error)
}

// Client answers flag questions from the latest definitions. Questions are
// answered from the current snapshot without taking a lock; a refresh
// replaces it.
type Client struct {
	src   Source
	every time.Duration
	log   *slog.Logger
	now   func() time.Time

	cur atomic.Pointer[snapshot]
}

// NewClient returns a Client that fetches from src about every interval.
func NewClient(src Source, every time.Duration, log *slog.Logger) *Client {
	if every <= 0 {
		every = 30 * time.Second
	}
	return &Client{src: src, every: every, log: log, now: time.Now}
}

// Run loads the definitions and then refreshes them until ctx ends. It
// fails only if the first load does.
func (c *Client) Run(ctx context.Context) error {
	if err := c.refresh(ctx); err != nil {
		return fmt.Errorf("load flags: %w", err)
	}
	t := time.NewTimer(c.jittered())
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
			if err := c.refresh(ctx); err != nil && ctx.Err() == nil {
				// Keep answering from the snapshot we have.
				c.log.Warn("refresh flags", "err", err, "age", c.now().Sub(c.cur.Load().fetchedAt))
			}
			t.Reset(c.jittered())
		}
	}
}

// jittered spreads the hosts' refreshes over ±20% of the interval.
func (c *Client) jittered() time.Duration {
	j := time.Duration(rand.Int64N(int64(c.every)/5*2+1)) - c.every/5
	return c.every + j
}

func (c *Client) refresh(ctx context.Context) error {
	etag := ""
	if cur := c.cur.Load(); cur != nil {
		etag = cur.etag
	}
	defs, newTag, err := c.src.Fetch(ctx, etag)
	if errors.Is(err, ErrNotModified) {
		return nil
	}
	if err != nil {
		return err
	}
	next, err := newSnapshot(defs, newTag, c.now())
	if err != nil {
		return err
	}
	prev := c.cur.Swap(next)
	if prev != nil {
		next.carryOverrides(prev)
	}
	c.log.Info("flags refreshed", "flags", len(defs), "etag", newTag)
	return nil
}

// Enabled reports whether the flag is on for the user. Every flag is off
// until the first load.
func (c *Client) Enabled(key, userID string) bool {
	s := c.cur.Load()
	if s == nil {
		return false
	}
	return s.enabled(key, userID)
}

// Variant is the experiment arm the user is in, or "" if the flag is off
// for them.
func (c *Client) Variant(key, userID string) string {
	s := c.cur.Load()
	if s == nil || !s.enabled(key, userID) {
		return ""
	}
	return s.variant(key, userID)
}

// SetOverride turns a flag on or off on this host, whatever the flag
// service says, until ClearOverride. It survives refreshes.
func (c *Client) SetOverride(key string, on bool) {
	c.update(func(s *snapshot) *snapshot { return s.withOverride(key, &on) })
	c.log.Warn("flag overridden", "flag", key, "on", on)
}

// ClearOverride hands the flag back to the flag service.
func (c *Client) ClearOverride(key string) {
	c.update(func(s *snapshot) *snapshot { return s.withOverride(key, nil) })
	c.log.Info("flag override cleared", "flag", key)
}

// update replaces the snapshot with change(snapshot), retrying if a refresh
// replaced it meanwhile.
func (c *Client) update(change func(*snapshot) *snapshot) {
	for {
		old := c.cur.Load()
		base := old
		if base == nil {
			base = emptySnapshot()
		}
		if c.cur.CompareAndSwap(old, change(base)) {
			return
		}
	}
}
