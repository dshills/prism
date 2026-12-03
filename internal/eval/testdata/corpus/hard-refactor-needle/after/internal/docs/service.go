package docs

import (
	"errors"
	"fmt"
	"time"
)

var (
	// ErrForbidden is returned when the acting user may see a document but
	// not do what they asked with it.
	ErrForbidden = errors.New("docs: forbidden")
	// ErrQuota is returned when a change would take the owner over quota.
	ErrQuota = errors.New("docs: storage quota exceeded")
	// ErrConflict is returned when an update names a version that is not
	// the document's current one.
	ErrConflict = errors.New("docs: version conflict")
)

// InvalidError reports a request field that is missing or malformed.
type InvalidError struct {
	Field  string
	Reason string
}

func (e *InvalidError) Error() string {
	return fmt.Sprintf("docs: %s: %s", e.Field, e.Reason)
}

// MaxPageSize is the most documents List returns at once.
const MaxPageSize = 100

// Service implements the document operations. Each method takes the acting
// user's ID and enforces what that user may do:
//
//   - a user a document is shared with may read it;
//   - its owner and its editors may change its title and body;
//   - only its owner may share it or delete it, though anyone may remove
//     themselves from a document shared with them.
//
// To a user who may not read a document, every method reports ErrNotFound,
// so that IDs do not reveal which documents exist.
type Service struct {
	store *MemStore
	quota int64 // bytes of document body per owner
	now   func() time.Time
	newID func() string
}

// NewService returns a service over store with a per-owner quota in bytes.
func NewService(store *MemStore, quota int64, newID func() string) *Service {
	return &Service{store: store, quota: quota, now: time.Now, newID: newID}
}

// load fetches a document for actor, who needs at least role need on it.
func (s *Service) load(id, actor string, need Role) (*Document, error) {
	d, err := s.store.Get(id)
	if err != nil {
		return nil, err
	}
	role := d.RoleOf(actor)
	if role == RoleNone {
		return nil, ErrNotFound
	}
	if role < need {
		return nil, ErrForbidden
	}
	return d, nil
}

// save stores d as its next version.
func (s *Service) save(d *Document) error {
	d.Version++
	d.UpdatedAt = s.now()
	if err := s.store.Put(d); err != nil {
		if errors.Is(err, ErrStale) {
			return ErrConflict
		}
		return err
	}
	return nil
}

// CreateInput is a new document.
type CreateInput struct {
	Title string
	Body  string
}

// Create stores a new document owned by actor.
func (s *Service) Create(actor string, in CreateInput) (*Document, error) {
	if in.Title == "" {
		return nil, &InvalidError{Field: "title", Reason: "is required"}
	}
	if s.store.Usage(actor)+int64(len(in.Body)) > s.quota {
		return nil, ErrQuota
	}
	d := &Document{
		ID:        s.newID(),
		OwnerID:   actor,
		Title:     in.Title,
		Body:      in.Body,
		Version:   1,
		UpdatedAt: s.now(),
	}
	if err := s.store.Put(d); err != nil {
		return nil, err
	}
	return d, nil
}

// Get returns the document with the given ID.
func (s *Service) Get(actor, id string) (*Document, error) {
	return s.load(id, actor, RoleViewer)
}

// UpdateInput changes a document's title, body or both. Version is the
// version the change was made against.
type UpdateInput struct {
	Title   *string
	Body    *string
	Version int
}

// Update changes a document's title or body.
func (s *Service) Update(actor, id string, in UpdateInput) (*Document, error) {
	d, err := s.load(id, actor, RoleEditor)
	if err != nil {
		return nil, err
	}
	if in.Version != d.Version {
		return nil, ErrConflict
	}
	if in.Body != nil {
		grow := int64(len(*in.Body) - len(d.Body))
		if grow > 0 && s.store.Usage(d.OwnerID)+grow > s.quota {
			return nil, ErrQuota
		}
		d.Body = *in.Body
	}
	if in.Title != nil {
		if *in.Title == "" {
			return nil, &InvalidError{Field: "title", Reason: "cannot be empty"}
		}
		d.Title = *in.Title
	}
	if err := s.save(d); err != nil {
		return nil, err
	}
	return d, nil
}

// Share gives user a role on the document.
func (s *Service) Share(actor, id, user string, role Role) (*Document, error) {
	d, err := s.load(id, actor, RoleOwner)
	if err != nil {
		return nil, err
	}
	if role != RoleViewer && role != RoleEditor {
		return nil, &InvalidError{Field: "role", Reason: "must be viewer or editor"}
	}
	if user == "" || user == d.OwnerID {
		return nil, &InvalidError{Field: "userId", Reason: "must be another user"}
	}
	if d.Shares == nil {
		d.Shares = make(map[string]Role)
	}
	d.Shares[user] = role
	if err := s.save(d); err != nil {
		return nil, err
	}
	return d, nil
}

// Unshare takes the document away from user.
func (s *Service) Unshare(actor, id, user string) (*Document, error) {
	need := RoleOwner
	if user == actor {
		need = RoleViewer
	}
	d, err := s.load(id, actor, need)
	if err != nil {
		return nil, err
	}
	if _, ok := d.Shares[user]; !ok {
		return d, nil
	}
	delete(d.Shares, user)
	if err := s.save(d); err != nil {
		return nil, err
	}
	return d, nil
}

// Delete removes the document.
func (s *Service) Delete(actor, id string) error {
	if _, err := s.load(id, actor, RoleEditor); err != nil {
		return err
	}
	s.store.Remove(id)
	return nil
}

// Page is one page of a listing. Next, if set, is the After of the next page.
type Page struct {
	Documents []*Document `json:"documents"`
	Next      string      `json:"next,omitempty"`
}

// List returns the documents actor may read, by ID, starting after the ID
// after. A limit outside 1..MaxPageSize means MaxPageSize.
func (s *Service) List(actor, after string, limit int) Page {
	if limit <= 0 || limit > MaxPageSize {
		limit = MaxPageSize
	}
	all := s.store.VisibleTo(actor)
	page := Page{Documents: make([]*Document, 0, limit)}
	for _, d := range all {
		if d.ID <= after {
			continue
		}
		if len(page.Documents) == limit {
			page.Next = page.Documents[limit-1].ID
			break
		}
		page.Documents = append(page.Documents, d)
	}
	return page
}
