package docs

import "fmt"

// Role is what a user may do with a document. Roles are ordered: each
// allows everything the roles below it allow.
type Role int

const (
	// RoleNone may do nothing; the document is invisible to them.
	RoleNone Role = iota
	// RoleViewer may read the document.
	RoleViewer
	// RoleEditor may also change its title and body.
	RoleEditor
	// RoleOwner may also share and delete it.
	RoleOwner
)

var roleNames = [...]string{
	RoleNone:   "none",
	RoleViewer: "viewer",
	RoleEditor: "editor",
	RoleOwner:  "owner",
}

func (r Role) String() string {
	if r < 0 || int(r) >= len(roleNames) {
		return fmt.Sprintf("Role(%d)", int(r))
	}
	return roleNames[r]
}

// ParseRole parses a role's name.
func ParseRole(s string) (Role, error) {
	for r, name := range roleNames {
		if name == s {
			return Role(r), nil
		}
	}
	return RoleNone, fmt.Errorf("docs: unknown role %q", s)
}

// MarshalText encodes the role as its name, so shares stay readable in JSON.
func (r Role) MarshalText() ([]byte, error) {
	return []byte(r.String()), nil
}

// UnmarshalText decodes a role's name.
func (r *Role) UnmarshalText(b []byte) error {
	parsed, err := ParseRole(string(b))
	if err != nil {
		return err
	}
	*r = parsed
	return nil
}

// RoleOf is the role user has on d.
func (d *Document) RoleOf(user string) Role {
	switch {
	case user == "":
		return RoleNone
	case d.OwnerID == user:
		return RoleOwner
	default:
		return d.Shares[user]
	}
}
