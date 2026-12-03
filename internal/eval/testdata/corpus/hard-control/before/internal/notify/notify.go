// Package notify delivers event notifications to subscribers' webhooks.
package notify

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
)

// Subscriber is an endpoint that receives notifications.
type Subscriber struct {
	ID     string
	URL    string
	Secret []byte
}

// Sender posts notifications.
type Sender struct {
	Client *http.Client
}

// Send posts payload to one subscriber.
func (s *Sender) Send(ctx context.Context, sub Subscriber, payload []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.URL, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("notify: %s: %s", sub.ID, resp.Status)
	}
	return nil
}
