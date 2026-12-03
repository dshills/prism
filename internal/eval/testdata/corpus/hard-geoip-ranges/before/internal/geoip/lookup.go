package geoip

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"strings"
)

type entry struct {
	net    *net.IPNet
	region string
}

// Table maps networks to the region they are in.
type Table struct {
	entries []entry
}

// Load reads lines of "cidr,region".
func Load(r io.Reader) (*Table, error) {
	t := &Table{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		cidr, region, ok := strings.Cut(line, ",")
		if !ok {
			return nil, fmt.Errorf("bad line %q", line)
		}
		_, n, err := net.ParseCIDR(cidr)
		if err != nil {
			return nil, err
		}
		t.entries = append(t.entries, entry{net: n, region: region})
	}
	return t, sc.Err()
}

// Lookup returns the region of ip.
func (t *Table) Lookup(ip net.IP) (string, bool) {
	for _, e := range t.entries {
		if e.net.Contains(ip) {
			return e.region, true
		}
	}
	return "", false
}
