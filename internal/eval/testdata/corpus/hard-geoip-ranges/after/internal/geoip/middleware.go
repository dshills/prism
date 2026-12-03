package geoip

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
)

// Unknown is the region of a client whose address is in no range.
const Unknown = "unknown"

type regionKey struct{}

// Region is the client's region, as the middleware found it.
func Region(ctx context.Context) string {
	if r, ok := ctx.Value(regionKey{}).(string); ok {
		return r
	}
	return Unknown
}

// Middleware tags each request with its client's region and refuses
// clients in a blocked region.
type Middleware struct {
	table   atomic.Pointer[Table]
	proxies []netip.Prefix
	blocked map[string]bool
	log     *slog.Logger
}

// NewMiddleware returns a Middleware using table. proxies are the load
// balancers in front of the service, whose X-Forwarded-For is trusted.
func NewMiddleware(table *Table, proxies []netip.Prefix, blocked []string, log *slog.Logger) *Middleware {
	m := &Middleware{proxies: proxies, blocked: make(map[string]bool), log: log}
	for _, r := range blocked {
		m.blocked[strings.ToLower(r)] = true
	}
	m.table.Store(table)
	return m
}

// Reload replaces the table with a newly published feed. A feed that does
// not load leaves the table as it is.
func (m *Middleware) Reload(r io.Reader) error {
	t, err := Load(r)
	if err != nil {
		return err
	}
	m.table.Store(t)
	m.log.Info("geoip feed loaded", "ranges", t.Len(), "skipped", t.Skipped())
	return nil
}

// Wrap returns next behind the middleware.
func (m *Middleware) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		region := Unknown
		if ip, ok := m.clientIP(r); ok {
			if reg, found := m.table.Load().Lookup(ip); found {
				region = reg
			}
		}
		if m.blocked[region] {
			http.Error(w, "unavailable in your region", http.StatusUnavailableForLegalReasons)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), regionKey{}, region)))
	})
}

// clientIP is the client's address: the connection's peer, or, when the
// peer is one of our proxies, the rightmost X-Forwarded-For address that is
// not one of our proxies. Addresses to its left were written by the client
// and prove nothing.
func (m *Middleware) clientIP(r *http.Request) (netip.Addr, bool) {
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}, false
	}
	peer := ap.Addr().Unmap()
	if !m.isProxy(peer) {
		return peer, true
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			return netip.Addr{}, false
		}
		if a = a.Unmap(); !m.isProxy(a) {
			return a, true
		}
	}
	return peer, true
}

func (m *Middleware) isProxy(a netip.Addr) bool {
	return slices.ContainsFunc(m.proxies, func(p netip.Prefix) bool { return p.Contains(a) })
}
