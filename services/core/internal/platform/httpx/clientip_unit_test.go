package httpx

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"github.com/go-chi/chi/v5"
)

// EDGE-1, DEP-14 (hosting-topology.md): the client address behind one or more proxies. A forwarding header counts only
// from a trusted peer, X-Forwarded-For is walked from the right so the address a client writes at the left is never
// believed, and X-Real-IP (or a CDN's header) counts only when it is the configured one.
func TestClientIPBehindProxies(t *testing.T) {
	lb := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	cdn := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("173.245.48.0/20")}
	for _, c := range []struct {
		name   string
		cfg    ClientIPConfig
		remote string
		hdr    map[string][]string
		want   string
	}{
		// the default (loopback and private peers, X-Forwarded-For): today's bundled Caddy
		{"default: Caddy's one-entry XFF", ClientIPConfig{}, "172.18.0.5:41000", map[string][]string{"X-Forwarded-For": {"198.51.100.7"}}, "198.51.100.7"},
		{"default: no header from a private peer", ClientIPConfig{}, "172.18.0.5:41000", nil, "172.18.0.5"},
		{"default: a public peer cannot spoof", ClientIPConfig{}, "203.0.113.9:5555", map[string][]string{"X-Forwarded-For": {"1.2.3.4"}, "X-Real-Ip": {"1.2.3.4"}}, "203.0.113.9"},
		// the spoofed left-most entry: a load balancer on the private network appends the address it saw
		{"spoofed left-most XFF behind an LB", ClientIPConfig{TrustedProxies: lb}, "10.0.1.2:80", map[string][]string{"X-Forwarded-For": {"6.6.6.6, 198.51.100.7"}}, "198.51.100.7"},
		{"spoofed left-most XFF, default ranges", ClientIPConfig{}, "10.0.1.2:80", map[string][]string{"X-Forwarded-For": {"6.6.6.6, 198.51.100.7"}}, "198.51.100.7"},
		{"spoofed private left-most entry", ClientIPConfig{}, "10.0.1.2:80", map[string][]string{"X-Forwarded-For": {"10.9.9.9, 198.51.100.7"}}, "198.51.100.7"},
		{"spoofed XFF over several header lines", ClientIPConfig{}, "10.0.1.2:80", map[string][]string{"X-Forwarded-For": {"6.6.6.6", "198.51.100.7, 10.0.0.3"}}, "198.51.100.7"},
		// X-Real-IP is not believed unless configured: a pass-through LB would hand the client's own value over
		{"X-Real-IP ignored by default", ClientIPConfig{}, "10.0.1.2:80", map[string][]string{"X-Real-Ip": {"6.6.6.6"}, "X-Forwarded-For": {"198.51.100.7"}}, "198.51.100.7"},
		{"X-Real-IP only: the peer", ClientIPConfig{}, "10.0.1.2:80", map[string][]string{"X-Real-Ip": {"6.6.6.6"}}, "10.0.1.2"},
		{"X-Real-IP configured", ClientIPConfig{Header: "x-real-ip"}, "10.0.1.2:80", map[string][]string{"X-Real-Ip": {"198.51.100.7"}, "X-Forwarded-For": {"6.6.6.6"}}, "198.51.100.7"},
		{"X-Real-IP configured, public peer", ClientIPConfig{Header: "X-Real-IP"}, "203.0.113.9:80", map[string][]string{"X-Real-Ip": {"6.6.6.6"}}, "203.0.113.9"},
		{"X-Real-IP configured, missing", ClientIPConfig{Header: "X-Real-IP"}, "10.0.1.2:80", nil, "10.0.1.2"},
		// a CDN in front of the proxy: its ranges are trusted, the walk passes it
		{"CDN then LB", ClientIPConfig{TrustedProxies: cdn}, "10.0.1.2:80", map[string][]string{"X-Forwarded-For": {"6.6.6.6, 198.51.100.7, 173.245.48.10"}}, "198.51.100.7"},
		{"CDN not trusted: the CDN's address", ClientIPConfig{TrustedProxies: lb}, "10.0.1.2:80", map[string][]string{"X-Forwarded-For": {"198.51.100.7, 173.245.48.10"}}, "173.245.48.10"},
		{"CF-Connecting-IP from a trusted CDN", ClientIPConfig{TrustedProxies: cdn, Header: "CF-Connecting-IP"}, "173.245.48.10:443", map[string][]string{"Cf-Connecting-Ip": {"198.51.100.7"}, "X-Forwarded-For": {"6.6.6.6"}}, "198.51.100.7"},
		{"CF-Connecting-IP from anyone else", ClientIPConfig{TrustedProxies: cdn, Header: "CF-Connecting-IP"}, "203.0.113.9:443", map[string][]string{"Cf-Connecting-Ip": {"6.6.6.6"}}, "203.0.113.9"},
		// no proxy trusted at all: core straight on the internet
		{"no trusted proxy", ClientIPConfig{TrustedProxies: []netip.Prefix{}}, "10.0.1.2:80", map[string][]string{"X-Forwarded-For": {"6.6.6.6"}}, "10.0.1.2"},
		// every hop trusted: a caller on the private network
		{"every hop trusted", ClientIPConfig{}, "127.0.0.1:80", map[string][]string{"X-Forwarded-For": {"10.0.0.7, 172.18.0.5"}}, "10.0.0.7"},
		// malformed entries end the walk at the last good hop
		{"garbage left of the client", ClientIPConfig{}, "10.0.1.2:80", map[string][]string{"X-Forwarded-For": {"nonsense, 198.51.100.7"}}, "198.51.100.7"},
		{"garbage at the right", ClientIPConfig{}, "10.0.1.2:80", map[string][]string{"X-Forwarded-For": {"198.51.100.7, unknown"}}, "10.0.1.2"},
		{"empty entry", ClientIPConfig{}, "10.0.1.2:80", map[string][]string{"X-Forwarded-For": {"198.51.100.7,,"}}, "10.0.1.2"},
		// address forms: ports, IPv6, IPv4-mapped
		{"hop with a port", ClientIPConfig{}, "10.0.1.2:80", map[string][]string{"X-Forwarded-For": {"198.51.100.7:51234"}}, "198.51.100.7"},
		{"IPv6 hop with a port", ClientIPConfig{}, "10.0.1.2:80", map[string][]string{"X-Forwarded-For": {"[2001:db8::7]:443"}}, "2001:db8::7"},
		{"IPv6 peer", ClientIPConfig{}, "[fd00::5]:80", map[string][]string{"X-Forwarded-For": {"2001:db8::7"}}, "2001:db8::7"},
		{"IPv4-mapped peer", ClientIPConfig{TrustedProxies: lb}, "[::ffff:10.0.1.2]:80", map[string][]string{"X-Forwarded-For": {"198.51.100.7"}}, "198.51.100.7"},
		{"IPv4-mapped public peer", ClientIPConfig{}, "[::ffff:203.0.113.9]:80", nil, "203.0.113.9"},
		{"unparsable peer kept", ClientIPConfig{}, "pipe", nil, "pipe"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/", nil)
			r.RemoteAddr = c.remote
			for k, vs := range c.hdr {
				for _, v := range vs {
					r.Header.Add(k, v)
				}
			}
			var got string
			RealIPWith(c.cfg)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = ClientIP(r.Context()) })).
				ServeHTTP(httptest.NewRecorder(), r)
			if got != c.want {
				t.Fatalf("client IP %q, want %q", got, c.want)
			}
		})
	}
}

// The router resolves the client address with RouterConfig.ClientIP: the ops network allow-list (and every per-IP
// limit) follows it, so a client behind a load balancer cannot reach /ops/v1 with a spoofed left-most entry.
func TestRouterUsesTheClientIPConfig(t *testing.T) {
	allowed := []netip.Prefix{netip.MustParsePrefix("203.0.113.0/24")}
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	do := func(cfg ClientIPConfig, xff string) int {
		r := httptest.NewRequest("GET", "/ops/v1/system", nil)
		r.RemoteAddr = "10.0.1.2:80"
		r.Header.Set("X-Forwarded-For", xff)
		rec := httptest.NewRecorder()
		RealIPWith(cfg)(RequireNetwork(allowed)(next)).ServeHTTP(rec, r)
		return rec.Code
	}
	if do(ClientIPConfig{}, "203.0.113.5, 198.51.100.7") != 403 {
		t.Fatal("a spoofed left-most allowed address reached /ops/v1")
	}
	if do(ClientIPConfig{}, "198.51.100.7, 203.0.113.5") != 204 {
		t.Fatal("the client the load balancer saw was refused")
	}
	if do(ClientIPConfig{TrustedProxies: []netip.Prefix{}}, "203.0.113.5") != 403 {
		t.Fatal("with no trusted proxy the peer decides")
	}
	rt := NewRouter(RouterConfig{ClientIP: ClientIPConfig{Header: HeaderXRealIP}, Root: func(r chi.Router) {
		r.Get("/ip", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(ClientIP(r.Context()))) })
	}})
	r := httptest.NewRequest("GET", "/ip", nil)
	r.RemoteAddr = "10.0.1.2:80"
	r.Header.Set("X-Real-IP", "198.51.100.7")
	r.Header.Set("X-Forwarded-For", "6.6.6.6")
	rec := httptest.NewRecorder()
	rt.ServeHTTP(rec, r)
	if rec.Body.String() != "198.51.100.7" {
		t.Fatalf("router client IP %q, want the configured X-Real-IP", rec.Body.String())
	}
}
