package geoip

import (
	"bufio"
	"cmp"
	"encoding/binary"
	"fmt"
	"io"
	"net/netip"
	"slices"
	"strings"
)

// block is a range of IPv4 addresses, as numbers, in one region.
type block struct {
	first, last uint32
	region      string
	line        int
}

// Table maps IPv4 addresses to the region they are in. The feed has
// about two million networks, so it is kept as sorted ranges.
type Table struct {
	blocks  []block
	skipped int
}

// Load reads the feed: lines of "cidr,region", with blank lines and
// #-comments ignored. IPv6 networks are skipped. Networks may not overlap.
func Load(r io.Reader) (*Table, error) {
	var (
		bs      []block
		skipped int
		n       int
	)
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		n++
		text := strings.TrimSpace(sc.Text())
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		cidr, region, ok := strings.Cut(text, ",")
		region = strings.ToLower(strings.TrimSpace(region))
		if !ok || region == "" {
			return nil, fmt.Errorf("geoip feed line %d: want cidr,region", n)
		}
		p, err := netip.ParsePrefix(strings.TrimSpace(cidr))
		if err != nil {
			return nil, fmt.Errorf("geoip feed line %d: %w", n, err)
		}
		if !p.Addr().Is4() {
			skipped++
			continue
		}
		p = p.Masked()
		first := v4(p.Addr())
		hostBits := ^uint32(0) >> p.Bits()
		bs = append(bs, block{first: first, last: first | hostBits, region: region, line: n})
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("geoip feed: %w", err)
	}

	slices.SortFunc(bs, func(a, b block) int { return cmp.Compare(a.first, b.first) })
	merged := make([]block, 0, len(bs))
	for _, b := range bs {
		if len(merged) > 0 {
			prev := &merged[len(merged)-1]
			if b.first <= prev.last {
				return nil, fmt.Errorf("geoip feed: line %d overlaps line %d", b.line, prev.line)
			}
			// Neighbouring networks in one region become one range.
			if b.region == prev.region && b.first == prev.last+1 {
				prev.last = b.last
				continue
			}
		}
		merged = append(merged, b)
	}
	return &Table{blocks: slices.Clip(merged), skipped: skipped}, nil
}

// Len is how many ranges the table has after merging.
func (t *Table) Len() int { return len(t.blocks) }

// Skipped is how many networks Load skipped because they were not IPv4.
func (t *Table) Skipped() int { return t.skipped }

func v4(a netip.Addr) uint32 {
	b := a.As4()
	return binary.BigEndian.Uint32(b[:])
}
