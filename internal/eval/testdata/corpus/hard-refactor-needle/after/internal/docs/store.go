// Package docs stores documents and enforces who may read and change them.
package docs

import (
	"errors"
	"sort"
	"sync"
	"time"
)

var (
	// ErrNotFound is returned for a document that does not exist.
	ErrNotFound = errors.New("docs: document not found")
	// ErrStale is returned by Put when the document changed since it was read.
	ErrStale = errors.New("docs: stale version")
)

// Document is a stored document.
type Document struct {
	ID        string            `json:"id"`
	OwnerID   string            `json:"ownerId"`
	Title     string            `json:"title"`
	Body      string            `json:"body"`
	Shares    map[string]Role   `json:"shares,omitempty"` // user ID -> RoleViewer or RoleEditor
	Version   int               `json:"version"`
	UpdatedAt time.Time         `json:"updatedAt"`
}

func (d *Document) clone() *Document {
	c := *d
	if d.Shares != nil {
		c.Shares = make(map[string]Role, len(d.Shares))
		for k, v := range d.Shares {
			c.Shares[k] = v
		}
	}
	return &c
}

// MemStore keeps documents in memory. It is safe for concurrent use.
type MemStore struct {
	mu   sync.Mutex
	docs map[string]*Document
}

// NewMemStore returns an empty store.
func NewMemStore() *MemStore {
	return &MemStore{docs: make(map[string]*Document)}
}

// Get returns a copy of the document with the given ID.
func (m *MemStore) Get(id string) (*Document, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.docs[id]
	if !ok {
		return nil, ErrNotFound
	}
	return d.clone(), nil
}

// Put stores d if the stored version is d.Version-1 (or d is new at
// version 1), and returns ErrStale otherwise.
func (m *MemStore) Put(d *Document) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.docs[d.ID]
	if (ok && cur.Version != d.Version-1) || (!ok && d.Version != 1) {
		return ErrStale
	}
	m.docs[d.ID] = d.clone()
	return nil
}

// Remove deletes the document with the given ID, if any.
func (m *MemStore) Remove(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.docs, id)
}

// Usage is the total body size of the documents owner owns.
func (m *MemStore) Usage(owner string) int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for _, d := range m.docs {
		if d.OwnerID == owner {
			n += int64(len(d.Body))
		}
	}
	return n
}

// VisibleTo returns the documents user owns or has been shared, by ID.
func (m *MemStore) VisibleTo(user string) []*Document {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*Document
	for _, d := range m.docs {
		if _, shared := d.Shares[user]; d.OwnerID == user || shared {
			out = append(out, d.clone())
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
