package httpx

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"strings"

	"github.com/patihash/owletly/core/internal/platform/audit"
)

// The headers a trusted proxy may carry the client address in (OWLETLY_CLIENT_IP_HEADER; hosting-topology.md EDGE-1), in
// http.CanonicalHeaderKey form.
const (
	HeaderXForwardedFor  = "X-Forwarded-For"  // the default: a list, walked from the right
	HeaderXRealIP        = "X-Real-Ip"        // one address, set by the proxy (nginx, Caddy's {client_ip})
	HeaderCFConnectingIP = "Cf-Connecting-Ip" // one address, set by Cloudflare (http.CanonicalHeaderKey form)
	HeaderTrueClientIP   = "True-Client-Ip"   // one address, set by Akamai and Cloudflare Enterprise
)

// ClientIPHeaders are the values OWLETLY_CLIENT_IP_HEADER accepts, in http.CanonicalHeaderKey form.
var ClientIPHeaders = []string{HeaderXForwardedFor, HeaderXRealIP, HeaderCFConnectingIP, HeaderTrueClientIP}

// DefaultTrustedProxies are the peers trusted as reverse proxies when OWLETLY_TRUSTED_PROXIES is unset: loopback and
// the private ranges (RFC 1918, RFC 4193), where the bundled Caddy reaches core over the Docker network. These are the
// addresses core trusted before the setting existed (netip's IsLoopback and IsPrivate).
var DefaultTrustedProxies = []netip.Prefix{
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("fc00::/7"),
}

// ClientIPConfig says which TCP peers are trusted reverse proxies and which header carries the client address
// (OWLETLY_TRUSTED_PROXIES, OWLETLY_CLIENT_IP_HEADER; hosting-topology.md EDGE-1, DEP-14).
type ClientIPConfig struct {
	// TrustedProxies are the networks of the proxies in front of owletly-core. nil = DefaultTrustedProxies; an empty
	// non-nil list trusts no proxy, so the TCP peer is always the client (core directly on the internet).
	TrustedProxies []netip.Prefix
	// Header is where a trusted proxy puts the client address. "" or X-Forwarded-For: the list is walked from the
	// right, skipping trusted proxies, and the first other address is the client, so an address the client wrote at
	// the left is never believed. Any other header (X-Real-IP, CF-Connecting-IP, True-Client-IP) holds the one address
	// the proxy resolved; it is read only from a trusted peer, and only when it is the configured header.
	Header string
}

func (c ClientIPConfig) trusted(a netip.Addr) bool {
	nets := c.TrustedProxies
	if nets == nil {
		nets = DefaultTrustedProxies
	}
	for _, p := range nets {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// RealIP resolves the client IP with the default settings (DefaultTrustedProxies, X-Forwarded-For): see RealIPWith.
func RealIP(next http.Handler) http.Handler { return RealIPWith(ClientIPConfig{})(next) }

// RealIPWith resolves the client IP that rate limits, audit rows, the access log and the ops network allow-list
// (RequireNetwork) see. A forwarding header counts only when the TCP peer is a trusted proxy; otherwise the peer
// address is used, so an internet client cannot pick its own IP to dodge per-IP limits.
func RealIPWith(c ClientIPConfig) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ip := c.clientIP(r)
			ctx := context.WithValue(r.Context(), ipKey, ip)
			ctx = audit.WithRequestMeta(ctx, ip, RequestID(ctx))
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// clientIP resolves r's client address under c.
func (c ClientIPConfig) clientIP(r *http.Request) string {
	host := r.RemoteAddr
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	peer, ok := parseHop(host)
	if !ok {
		return host
	}
	if !c.trusted(peer) {
		return peer.String()
	}
	header := http.CanonicalHeaderKey(strings.TrimSpace(c.Header))
	if header == "" || header == HeaderXForwardedFor {
		return c.walkForwardedFor(r.Header.Values(HeaderXForwardedFor), peer).String()
	}
	if a, ok := parseHop(r.Header.Get(header)); ok {
		return a.String()
	}
	return peer.String()
}

// walkForwardedFor reads X-Forwarded-For (every header line, in order) from the right: each trusted proxy appended
// the address it received the request from, so the first address that is not a trusted proxy is the client. When
// every hop is a trusted proxy (a caller on the private network) the left-most one is the client. An entry that does
// not parse ends the walk at the last hop known to be good: what lies to its left was written by an unknown party.
func (c ClientIPConfig) walkForwardedFor(lines []string, peer netip.Addr) netip.Addr {
	var hops []string
	for _, l := range lines {
		hops = append(hops, strings.Split(l, ",")...)
	}
	last := peer
	for i := len(hops) - 1; i >= 0; i-- {
		a, ok := parseHop(hops[i])
		if !ok {
			return last
		}
		if !c.trusted(a) {
			return a
		}
		last = a
	}
	return last
}

// parseHop parses one address of a forwarding header: an IP, or an IP with a port ("203.0.113.9:443",
// "[2001:db8::1]:443", as some load balancers write it). IPv4-mapped IPv6 addresses are unmapped and zones dropped,
// so they match the IPv4 networks of a trusted-proxy list.
func parseHop(s string) (netip.Addr, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return netip.Addr{}, false
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		ap, perr := netip.ParseAddrPort(s)
		if perr != nil {
			return netip.Addr{}, false
		}
		a = ap.Addr()
	}
	return a.Unmap().WithZone(""), true
}
