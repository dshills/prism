package geoip

import (
	"net/netip"
	"sort"
)

// Lookup returns the region of addr. IPv4-mapped IPv6 addresses are looked
// up as IPv4; other IPv6 addresses are in no region.
func (t *Table) Lookup(addr netip.Addr) (string, bool) {
	addr = addr.Unmap()
	if !addr.Is4() || len(t.blocks) == 0 {
		return "", false
	}
	n := v4(addr)
	i := sort.Search(len(t.blocks), func(i int) bool { return t.blocks[i].last > n })
	if i == len(t.blocks) || n < t.blocks[i].first {
		return "", false
	}
	return t.blocks[i].region, true
}

// Regions lists the regions in the table, each once, in address order of
// their first range.
func (t *Table) Regions() []string {
	seen := make(map[string]bool)
	var out []string
	for _, b := range t.blocks {
		if !seen[b.region] {
			seen[b.region] = true
			out = append(out, b.region)
		}
	}
	return out
}
