package flags

import (
	"fmt"
	"hash/fnv"
	"maps"
	"slices"
	"time"
)

// snapshot is one version of the flag definitions with this host's
// overrides.
type snapshot struct {
	flags     map[string]Flag
	overrides map[string]bool
	etag      string
	fetchedAt time.Time
}

func emptySnapshot() *snapshot {
	return &snapshot{flags: map[string]Flag{}, overrides: map[string]bool{}}
}

// newSnapshot checks and indexes the definitions.
func newSnapshot(defs []Flag, etag string, at time.Time) (*snapshot, error) {
	s := &snapshot{
		flags:     make(map[string]Flag, len(defs)),
		overrides: map[string]bool{},
		etag:      etag,
		fetchedAt: at,
	}
	for _, f := range defs {
		if f.Key == "" {
			return nil, fmt.Errorf("flag with no key")
		}
		if _, dup := s.flags[f.Key]; dup {
			return nil, fmt.Errorf("flag %s defined twice", f.Key)
		}
		if f.Rollout < 0 || f.Rollout > 100 {
			return nil, fmt.Errorf("flag %s: rollout %d is not a percentage", f.Key, f.Rollout)
		}
		for _, v := range f.Variants {
			if v.Weight < 0 {
				return nil, fmt.Errorf("flag %s: variant %s has a negative weight", f.Key, v.Name)
			}
		}
		s.flags[f.Key] = f
	}
	return s, nil
}

// withOverride returns a copy of s with the flag's override set, or
// removed if on is nil. The definitions are shared with s.
func (s *snapshot) withOverride(key string, on *bool) *snapshot {
	next := *s
	next.overrides = maps.Clone(s.overrides)
	if next.overrides == nil {
		next.overrides = map[string]bool{}
	}
	if on == nil {
		delete(next.overrides, key)
	} else {
		next.overrides[key] = *on
	}
	return &next
}

// carryOverrides keeps the overrides set on prev.
func (s *snapshot) carryOverrides(prev *snapshot) {
	for key, on := range prev.overrides {
		s.overrides[key] = on
	}
}

func (s *snapshot) enabled(key, userID string) bool {
	if on, ok := s.overrides[key]; ok {
		return on
	}
	f, ok := s.flags[key]
	if !ok || !f.Enabled {
		return false
	}
	if slices.Contains(f.Deny, userID) {
		return false
	}
	if slices.Contains(f.Allow, userID) {
		return true
	}
	return int(bucket(key, userID)%100) < f.Rollout
}

// variant picks an arm in proportion to the weights. A user stays in the
// same arm while the weights stay the same.
func (s *snapshot) variant(key, userID string) string {
	f := s.flags[key]
	total := 0
	for _, v := range f.Variants {
		total += v.Weight
	}
	if total == 0 {
		return ""
	}
	n := int(bucket(key+"/variant", userID) % uint32(total))
	for _, v := range f.Variants {
		if n < v.Weight {
			return v.Name
		}
		n -= v.Weight
	}
	return ""
}

// bucket is a stable hash of the user for a flag: the same on every host
// and every call.
func bucket(key, userID string) uint32 {
	h := fnv.New32a()
	h.Write([]byte(key))
	h.Write([]byte{0})
	h.Write([]byte(userID))
	return h.Sum32()
}
