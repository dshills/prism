package relay

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Mapping reshapes the data of one event type into what the fulfilment API
// expects. Paths are dotted: "customer.id" is the id field of the customer
// object.
type Mapping struct {
	Rename   map[string]string `json:"rename"`
	Drop     []string          `json:"drop"`
	Defaults map[string]any    `json:"defaults"`
}

// Apply returns data reshaped by m: renames first, then drops, then
// defaults for fields still missing. Fields m does not mention are kept.
func (m Mapping) Apply(data json.RawMessage) (json.RawMessage, error) {
	var obj map[string]any
	if err := json.Unmarshal(data, &obj); err != nil {
		return nil, fmt.Errorf("event data: %w", err)
	}
	if obj == nil {
		return nil, errors.New("event data: not an object")
	}

	for _, from := range slices.Sorted(maps.Keys(m.Rename)) {
		to := splitPath(m.Rename[from])
		v, ok := take(obj, splitPath(from))
		if !ok {
			continue
		}
		if _, exists := lookup(obj, to); exists {
			return nil, fmt.Errorf("rename %s: %s is already set", from, m.Rename[from])
		}
		if err := put(obj, to, v); err != nil {
			return nil, fmt.Errorf("rename %s: %w", from, err)
		}
	}
	for _, p := range m.Drop {
		take(obj, splitPath(p))
	}
	for _, p := range slices.Sorted(maps.Keys(m.Defaults)) {
		path := splitPath(p)
		if _, ok := lookup(obj, path); ok {
			continue
		}
		if err := put(obj, path, m.Defaults[p]); err != nil {
			return nil, fmt.Errorf("default %s: %w", p, err)
		}
	}
	return json.Marshal(obj)
}

func splitPath(p string) []string { return strings.Split(p, ".") }

// lookup returns the value at path.
func lookup(obj map[string]any, path []string) (any, bool) {
	cur := obj
	for _, k := range path[:len(path)-1] {
		next, ok := cur[k].(map[string]any)
		if !ok {
			return nil, false
		}
		cur = next
	}
	v, ok := cur[path[len(path)-1]]
	return v, ok
}

// take removes the value at path and returns it.
func take(obj map[string]any, path []string) (any, bool) {
	parent := obj
	if len(path) > 1 {
		p, ok := lookup(obj, path[:len(path)-1])
		if !ok {
			return nil, false
		}
		if parent, ok = p.(map[string]any); !ok {
			return nil, false
		}
	}
	last := path[len(path)-1]
	v, ok := parent[last]
	if ok {
		delete(parent, last)
	}
	return v, ok
}

// put sets the value at path, making the objects on the way that are
// missing.
func put(obj map[string]any, path []string, v any) error {
	cur := obj
	for i, k := range path[:len(path)-1] {
		switch next := cur[k].(type) {
		case map[string]any:
			cur = next
		case nil:
			m := map[string]any{}
			cur[k] = m
			cur = m
		default:
			return fmt.Errorf("%s is not an object", strings.Join(path[:i+1], "."))
		}
	}
	cur[path[len(path)-1]] = v
	return nil
}
