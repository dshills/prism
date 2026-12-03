package quote

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// Quote is the latest price of a symbol.
type Quote struct {
	Symbol string  `json:"symbol"`
	Price  float64 `json:"price"`
	AsOf   int64   `json:"asOf"`
}

// Client fetches quotes from the pricing service.
type Client struct {
	base string
	http *http.Client
}

// New returns a client for the pricing service at base.
func New(base string, hc *http.Client) *Client {
	return &Client{base: base, http: hc}
}

// Get returns the latest quote for symbol.
func (c *Client) Get(ctx context.Context, symbol string) (Quote, error) {
	return c.fetch(ctx, symbol)
}

type result struct {
	q   Quote
	err error
}

// GetWithin returns the latest quote for symbol, or an error if the pricing
// service has not answered within d. The page renderer uses it so one slow
// symbol cannot hold up a whole watchlist.
func (c *Client) GetWithin(ctx context.Context, symbol string, d time.Duration) (Quote, error) {
	ch := make(chan result)
	go func() {
		q, err := c.fetch(ctx, symbol)
		ch <- result{q: q, err: err}
	}()
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case r := <-ch:
		return r.q, r.err
	case <-timer.C:
		return Quote{}, fmt.Errorf("quote %s: no answer within %s", symbol, d)
	case <-ctx.Done():
		return Quote{}, ctx.Err()
	}
}

func (c *Client) fetch(ctx context.Context, symbol string) (Quote, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/quotes/"+url.PathEscape(symbol), nil)
	if err != nil {
		return Quote{}, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return Quote{}, fmt.Errorf("quote %s: %w", symbol, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Quote{}, fmt.Errorf("quote %s: %s", symbol, resp.Status)
	}
	var q Quote
	if err := json.NewDecoder(resp.Body).Decode(&q); err != nil {
		return Quote{}, fmt.Errorf("quote %s: decode: %w", symbol, err)
	}
	return q, nil
}
