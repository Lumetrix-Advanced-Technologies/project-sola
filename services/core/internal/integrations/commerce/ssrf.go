package commerce

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// SSRF guard for merchant-supplied URLs (a WooCommerce shop URL, a self-hosted store): owletly-core must never be
// turned into a proxy into its own network. Two layers:
//
//  1. ValidateMerchantURL when the owner enters the URL: https only, no credentials, a host name or public IP,
//     and every address the name resolves to must be public (not private, loopback, link-local, CGNAT, multicast,
//     unspecified or the cloud metadata address).
//  2. SafeHTTPClient for every request to such a URL: the dialer re-checks the address it actually connects to
//     (DNS rebinding) and redirects are re-validated.
//
// The development exception (AllowInsecure) accepts http and private addresses; connect passes it only with the
// simulator AND OWLETLY_ENV dev / test (config.DevExceptions; BUG-0699, 2026-12-05) — never in live mode and never in
// a simulator-mode staging deployment (OWLETLY_ENV=prod).

// ErrUnsafeURL is returned for a merchant URL the guard refuses.
var ErrUnsafeURL = apperr.Unprocessable("unsafe_url", "the URL must be a public https address")

// URLPolicy configures ValidateMerchantURL.
type URLPolicy struct {
	AllowInsecure bool // simulator / development only: http and private addresses allowed
	Resolver      interface {
		LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
	}
}

var extraBlocked = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"),  // CGNAT
	netip.MustParsePrefix("192.0.0.0/24"),   // IETF protocol assignments
	netip.MustParsePrefix("198.18.0.0/15"),  // benchmarking
	netip.MustParsePrefix("0.0.0.0/8"),      // "this network"
	netip.MustParsePrefix("240.0.0.0/4"),    // reserved
	netip.MustParsePrefix("64:ff9b:1::/48"), // local-use NAT64
	netip.MustParsePrefix("2001:db8::/32"),  // documentation
	netip.MustParsePrefix("fec0::/10"),      // site-local (deprecated)
	netip.MustParsePrefix("169.254.0.0/16"), // link-local incl. 169.254.169.254 metadata
	netip.MustParsePrefix("fd00:ec2::/32"),  // AWS IPv6 metadata
	netip.MustParsePrefix("192.88.99.0/24"), // 6to4 relay
	netip.MustParsePrefix("255.255.255.255/32"),
}

// IPv6 forms that carry an IPv4 address (2026-12-05 review: a NAT64 gateway in front of owletly-core turns
// 64:ff9b::a9fe:a9fe into a request to 169.254.169.254). The embedded IPv4 address must itself be public; Teredo is
// refused outright (its client address is obfuscated and it tunnels to arbitrary IPv4 hosts).
var (
	nat64WellKnown = netip.MustParsePrefix("64:ff9b::/96") // RFC 6052 well-known NAT64 prefix
	sixToFour      = netip.MustParsePrefix("2002::/16")    // RFC 3056 6to4: 2002:AABB:CCDD::/48 embeds AA.BB.CC.DD
	ipv4Compatible = netip.MustParsePrefix("::/96")        // deprecated IPv4-compatible (::a.b.c.d)
	teredo         = netip.MustParsePrefix("2001::/32")    // RFC 4380 Teredo
)

// embeddedIPv4 returns the IPv4 address an IPv6 address carries (NAT64, 6to4, IPv4-compatible), if any.
func embeddedIPv4(a netip.Addr) (netip.Addr, bool) {
	if !a.Is6() {
		return netip.Addr{}, false
	}
	b := a.As16()
	switch {
	case nat64WellKnown.Contains(a), ipv4Compatible.Contains(a):
		return netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]}), true
	case sixToFour.Contains(a):
		return netip.AddrFrom4([4]byte{b[2], b[3], b[4], b[5]}), true
	}
	return netip.Addr{}, false
}

// IsPublicAddr reports whether a is a globally routable unicast address. An IPv6 address that embeds an IPv4 address
// (NAT64 64:ff9b::/96, 6to4 2002::/16, IPv4-compatible ::/96) is public only when that IPv4 address is; Teredo
// (2001::/32) never is.
func IsPublicAddr(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsValid() || a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() ||
		a.IsInterfaceLocalMulticast() || a.IsMulticast() || a.IsUnspecified() || !a.IsGlobalUnicast() {
		return false
	}
	for _, p := range extraBlocked {
		if p.Contains(a) {
			return false
		}
	}
	if teredo.Contains(a) {
		return false
	}
	if v4, ok := embeddedIPv4(a); ok {
		return IsPublicAddr(v4)
	}
	return true
}

// ValidateMerchantURL checks raw (see the package comment) and returns the normalised URL (no query, fragment or
// trailing slash on the path).
func ValidateMerchantURL(ctx context.Context, raw string, pol URLPolicy) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 500 {
		return nil, ErrUnsafeURL.WithMessage("enter the shop's address, e.g. https://shop.example.com")
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Opaque != "" {
		return nil, ErrUnsafeURL.WithMessage("not a valid URL")
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !pol.AllowInsecure {
			return nil, ErrUnsafeURL.WithMessage("the shop must be served over https")
		}
	default:
		return nil, ErrUnsafeURL.WithMessage("only https URLs are accepted")
	}
	if u.User != nil {
		return nil, ErrUnsafeURL.WithMessage("URLs with credentials are not accepted")
	}
	host := u.Hostname()
	if host == "" {
		return nil, ErrUnsafeURL.WithMessage("the URL has no host")
	}
	if p := u.Port(); p != "" && p != "443" && !pol.AllowInsecure {
		return nil, ErrUnsafeURL.WithMessage("non-standard ports are not accepted")
	}
	lh := strings.ToLower(strings.TrimSuffix(host, "."))
	if !pol.AllowInsecure && (lh == "localhost" || strings.HasSuffix(lh, ".localhost") || strings.HasSuffix(lh, ".local") ||
		strings.HasSuffix(lh, ".internal") || !strings.Contains(lh, ".") && net.ParseIP(lh) == nil) {
		return nil, ErrUnsafeURL.WithMessage("internal host names are not accepted")
	}
	if !pol.AllowInsecure {
		var addrs []netip.Addr
		if a, err := netip.ParseAddr(lh); err == nil {
			addrs = []netip.Addr{a}
		} else {
			res := pol.Resolver
			if res == nil {
				res = net.DefaultResolver
			}
			rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			addrs, err = res.LookupNetIP(rctx, "ip", lh)
			if err != nil || len(addrs) == 0 {
				return nil, ErrUnsafeURL.WithMessage("the shop's host name does not resolve")
			}
		}
		for _, a := range addrs {
			if !IsPublicAddr(a) {
				return nil, ErrUnsafeURL.WithMessage("the shop's address is not public")
			}
		}
	}
	u.RawQuery, u.Fragment, u.RawFragment = "", "", ""
	u.Path = strings.TrimRight(u.Path, "/")
	u.Host = strings.ToLower(u.Host)
	return u, nil
}

// errBlockedDial is the dial-time refusal (DNS rebinding).
var errBlockedDial = errors.New("commerce: refusing to connect to a non-public address")

// SafeDialer returns a dialer whose Control hook refuses non-public addresses (allowPrivate: development only).
func SafeDialer(allowPrivate bool) *net.Dialer {
	d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	if allowPrivate {
		return d
	}
	d.Control = func(network, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return errBlockedDial
		}
		a, err := netip.ParseAddr(host)
		if err != nil || !IsPublicAddr(a) {
			return errBlockedDial
		}
		return nil
	}
	return d
}

// SafeHTTPClient is the client for merchant-supplied URLs: public addresses only (checked at connect time), https
// redirects only (at most 5), no proxy from the environment.
func SafeHTTPClient(timeout time.Duration, allowPrivate bool) *http.Client {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	tr := &http.Transport{
		DialContext:           SafeDialer(allowPrivate).DialContext,
		Proxy:                 nil,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          50,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: timeout,
	}
	return &http.Client{Timeout: timeout, Transport: tr, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return fmt.Errorf("commerce: too many redirects")
		}
		if req.URL.Scheme != "https" && !allowPrivate {
			return fmt.Errorf("commerce: refusing a redirect to %s", req.URL.Scheme)
		}
		return nil
	}}
}
