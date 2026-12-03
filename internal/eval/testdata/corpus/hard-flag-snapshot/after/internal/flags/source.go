package flags

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

// HTTPSource fetches the definitions from the flag service.
type HTTPSource struct {
	Client *http.Client
	URL    string
	Token  string
}

type definitions struct {
	Flags []Flag `json:"flags"`
}

// Fetch gets the definitions, or ErrNotModified if they still have etag.
func (h HTTPSource) Fetch(ctx context.Context, etag string) ([]Flag, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.URL, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Authorization", "Bearer "+h.Token)
	req.Header.Set("Accept", "application/json")
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	client := h.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotModified:
		return nil, "", ErrNotModified
	default:
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, "", fmt.Errorf("flag service: %s", resp.Status)
	}
	var defs definitions
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&defs); err != nil {
		return nil, "", fmt.Errorf("flag service: %w", err)
	}
	return defs.Flags, resp.Header.Get("ETag"), nil
}
