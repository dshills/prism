package relay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
)

// LoadMappings reads the mappings file: an object from event type to
// mapping, such as
//
//	{"order.created": {"rename": {"order_id": "orderId"}, "drop": ["card"]}}
func LoadMappings(path string) (map[string]Mapping, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("mappings: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var ms map[string]Mapping
	if err := dec.Decode(&ms); err != nil {
		return nil, fmt.Errorf("mappings %s: %w", path, err)
	}
	for _, typ := range slices.Sorted(maps.Keys(ms)) {
		if err := ms[typ].validate(); err != nil {
			return nil, fmt.Errorf("mappings %s: %s: %w", path, typ, err)
		}
	}
	return ms, nil
}

// validate checks every path, and that no two fields are renamed to the
// same one.
func (m Mapping) validate() error {
	targets := map[string]string{}
	for _, from := range slices.Sorted(maps.Keys(m.Rename)) {
		to := m.Rename[from]
		if err := checkPath(from); err != nil {
			return err
		}
		if err := checkPath(to); err != nil {
			return err
		}
		if from == to {
			return fmt.Errorf("rename %s to itself", from)
		}
		if other, ok := targets[to]; ok {
			return fmt.Errorf("%s and %s are both renamed to %s", other, from, to)
		}
		targets[to] = from
	}
	for _, p := range m.Drop {
		if err := checkPath(p); err != nil {
			return err
		}
	}
	for p := range m.Defaults {
		if err := checkPath(p); err != nil {
			return err
		}
	}
	return nil
}

func checkPath(p string) error {
	if p == "" || slices.Contains(strings.Split(p, "."), "") {
		return fmt.Errorf("bad path %q", p)
	}
	return nil
}
