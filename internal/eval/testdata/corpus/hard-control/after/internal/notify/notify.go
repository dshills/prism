// Package notify delivers event notifications to subscribers' webhooks.
package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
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
	// Headers are added to every request, after the ones Send sets.
	Headers []string // "Name: value"
	Now     func() time.Time
}

func (s *Sender) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Signature is the hex HMAC-SHA256 of "<ts>.<payload>" under secret, where
// ts is in Unix seconds.
func Signature(secret []byte, ts int64, payload []byte) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(strconv.FormatInt(ts, 10)))
	mac.Write([]byte{'.'})
	mac.Write(payload)
	return hex.EncodeToString(mac.Sum(nil))
}

// headersFor are the extra headers of a request to sub: the sender's own,
// then one naming the subscription.
func (s *Sender) headersFor(sub Subscriber) []string {
	base := s.Headers[:len(s.Headers):len(s.Headers)]
	return append(base, "Notify-Subscription: "+sub.ID)
}

// Send posts payload to one subscriber, signed with its secret.
func (s *Sender) Send(ctx context.Context, sub Subscriber, payload []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.URL, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	ts := s.now().Unix()
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Notify-Timestamp", strconv.FormatInt(ts, 10))
	req.Header.Set("Notify-Signature", Signature(sub.Secret, ts, payload))
	for _, h := range s.headersFor(sub) {
		if name, value, ok := cutHeader(h); ok {
			req.Header.Add(name, value)
		}
	}
	resp, err := s.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("notify: %s: %s", sub.ID, resp.Status)
	}
	return nil
}

// cutHeader splits "Name: value".
func cutHeader(h string) (name, value string, ok bool) {
	name, value, ok = strings.Cut(h, ":")
	if !ok || name == "" {
		return "", "", false
	}
	return name, strings.TrimSpace(value), true
}
