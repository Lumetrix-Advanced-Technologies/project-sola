package config

import (
	"net/netip"
	"strings"
	"testing"
	"time"
)

// EDGE-1, DEP-14 (hosting-topology.md): OWLETLY_TRUSTED_PROXIES and OWLETLY_CLIENT_IP_HEADER. Unset, nothing changes
// (nil = httpx's loopback and private default, the header X-Forwarded-For); "none" trusts no proxy.
func TestTrustedProxiesAndClientIPHeader(t *testing.T) {
	c := FromLookupMust(t, prodEnv())
	if c.TrustedProxies != nil || c.ClientIPHeader != "" {
		t.Fatalf("defaults: %v %q", c.TrustedProxies, c.ClientIPHeader)
	}
	c = FromLookupMust(t, with(prodEnv(), "OWLETLY_TRUSTED_PROXIES", "  "))
	if c.TrustedProxies != nil {
		t.Fatalf("empty = default: %v", c.TrustedProxies)
	}
	c = FromLookupMust(t, with(prodEnv(), "OWLETLY_TRUSTED_PROXIES", "10.0.0.0/8, 173.245.48.0/20,2001:db8::/32 , 192.0.2.7"))
	want := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("173.245.48.0/20"),
		netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("192.0.2.7/32")}
	if len(c.TrustedProxies) != len(want) {
		t.Fatalf("list: %v", c.TrustedProxies)
	}
	for i := range want {
		if c.TrustedProxies[i] != want[i] {
			t.Fatalf("list: %v, want %v", c.TrustedProxies, want)
		}
	}
	c = FromLookupMust(t, with(prodEnv(), "OWLETLY_TRUSTED_PROXIES", "None"))
	if c.TrustedProxies == nil || len(c.TrustedProxies) != 0 {
		t.Fatalf("none: %#v", c.TrustedProxies)
	}
	for _, bad := range []string{"office", "10.0.0.0/8,none", "10.0.0.0/33"} {
		if _, err := FromLookup(lookup(with(prodEnv(), "OWLETLY_TRUSTED_PROXIES", bad))); err == nil || !strings.Contains(err.Error(), "OWLETLY_TRUSTED_PROXIES") {
			t.Errorf("OWLETLY_TRUSTED_PROXIES=%q: %v", bad, err)
		}
	}
	for in, want := range map[string]string{"x-real-ip": "X-Real-Ip", "X-Forwarded-For": "X-Forwarded-For",
		"CF-Connecting-IP": "Cf-Connecting-Ip", " true-client-ip ": "True-Client-Ip", "": ""} {
		c := FromLookupMust(t, with(prodEnv(), "OWLETLY_CLIENT_IP_HEADER", in))
		if c.ClientIPHeader != want {
			t.Errorf("OWLETLY_CLIENT_IP_HEADER=%q: %q, want %q", in, c.ClientIPHeader, want)
		}
	}
	if _, err := FromLookup(lookup(with(prodEnv(), "OWLETLY_CLIENT_IP_HEADER", "X-Client-IP"))); err == nil || !strings.Contains(err.Error(), "OWLETLY_CLIENT_IP_HEADER") {
		t.Fatalf("an unknown header was accepted: %v", err)
	}
}

// EDGE-5: OWLETLY_ADMIN_ADDR is optional (unset = the probes stay on OWLETLY_HTTP_ADDR) and never the same port.
func TestAdminAddr(t *testing.T) {
	if c := FromLookupMust(t, nil); c.AdminAddr != "" {
		t.Fatalf("default %q", c.AdminAddr)
	}
	if c := FromLookupMust(t, with(prodEnv(), "OWLETLY_ADMIN_ADDR", " :9090 ")); c.AdminAddr != ":9090" {
		t.Fatalf("set: %q", c.AdminAddr)
	}
	FromLookupMust(t, map[string]string{"OWLETLY_ADMIN_ADDR": "127.0.0.1:9090"})
	FromLookupMust(t, map[string]string{"OWLETLY_HTTP_ADDR": "127.0.0.1:0", "OWLETLY_ADMIN_ADDR": "127.0.0.1:0"}) // tests
	for _, bad := range []map[string]string{{"OWLETLY_ADMIN_ADDR": "9090"}, {"OWLETLY_ADMIN_ADDR": "admin"},
		{"OWLETLY_ADMIN_ADDR": ":8080"}, {"OWLETLY_HTTP_ADDR": "0.0.0.0:7000", "OWLETLY_ADMIN_ADDR": "127.0.0.1:7000"}} {
		if _, err := FromLookup(lookup(bad)); err == nil || !strings.Contains(err.Error(), "OWLETLY_ADMIN_ADDR") {
			t.Errorf("%v: %v", bad, err)
		}
	}
}

// EDGE-11: OWLETLY_DRAIN_DELAY defaults to 0 (shut down at once, as before), takes a Go duration, 0..5m.
func TestDrainDelay(t *testing.T) {
	if c := FromLookupMust(t, nil); c.DrainDelay != 0 {
		t.Fatalf("default %s", c.DrainDelay)
	}
	if c := FromLookupMust(t, with(prodEnv(), "OWLETLY_DRAIN_DELAY", "10s")); c.DrainDelay != 10*time.Second {
		t.Fatalf("10s: %s", c.DrainDelay)
	}
	for _, bad := range []string{"10", "soon", "-1s", "6m"} {
		if _, err := FromLookup(lookup(map[string]string{"OWLETLY_DRAIN_DELAY": bad})); err == nil || !strings.Contains(err.Error(), "OWLETLY_DRAIN_DELAY") {
			t.Errorf("OWLETLY_DRAIN_DELAY=%q: %v", bad, err)
		}
	}
}
