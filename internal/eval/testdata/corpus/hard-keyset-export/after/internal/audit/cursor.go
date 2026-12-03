package audit

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"time"
)

// ErrBadCursor is returned for a cursor this server did not issue.
var ErrBadCursor = errors.New("audit: invalid cursor")

const cursorVersion = 1

// Cursor is a position in a tenant's log.
type Cursor struct {
	CreatedAt time.Time
}

type cursorJSON struct {
	V int    `json:"v"`
	T string `json:"t"`
}

// Encode returns the cursor as an opaque, URL-safe token.
func (c Cursor) Encode() string {
	b, err := json.Marshal(cursorJSON{V: cursorVersion, T: c.CreatedAt.UTC().Format(time.RFC3339Nano)})
	if err != nil {
		// A struct of an int and a string always marshals.
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// DecodeCursor parses a token from Encode.
func DecodeCursor(token string) (*Cursor, error) {
	if len(token) > 256 {
		return nil, ErrBadCursor
	}
	b, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return nil, ErrBadCursor
	}
	var cj cursorJSON
	if err := json.Unmarshal(b, &cj); err != nil || cj.V != cursorVersion {
		return nil, ErrBadCursor
	}
	t, err := time.Parse(time.RFC3339Nano, cj.T)
	if err != nil {
		return nil, ErrBadCursor
	}
	return &Cursor{CreatedAt: t}, nil
}
