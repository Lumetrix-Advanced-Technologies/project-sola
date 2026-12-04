package try

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Prober checks that an asset URL is reachable and plausible for its kind: the "HEAD check" of
// try.validate_assets. It exists as an interface so tests (and air-gapped deployments) can replace the
// network; the default implementation is SSRF-safe (see newHTTPProber).
type Prober interface {
	Probe(ctx context.Context, req ProbeRequest) ProbeResult
}

// ProbeRequest is one URL check.
type ProbeRequest struct {
	URL      string
	Kind     string
	MaxBytes int64         // largest acceptable file (0 = unlimited)
	Timeout  time.Duration // whole-check budget
	Allow    []string      // the tenant's asset host allowlist (applied to the first URL)
}

// ProbeResult is the verdict. Reason is a stable machine code when OK is false.
type ProbeResult struct {
	OK          bool
	Status      int    // HTTP status of the last response (0 when none was received)
	ContentType string // as reported
	SizeBytes   *int64 // from Content-Length / Content-Range when known
	Reason      string // blocked_address, dns_error, timeout, connect_error, tls_error, http_<status>, too_large, bad_content_type, too_many_redirects, redirect_blocked, invalid_url
	Detail      string // short human text (never the response body)
	Transient   bool   // the failure may heal by itself: retry later instead of failing the asset now
}

// Probe reason codes.
const (
	ReasonBlockedAddress   = "blocked_address"
	ReasonDNS              = "dns_error"
	ReasonTimeout          = "timeout"
	ReasonConnect          = "connect_error"
	ReasonTLS              = "tls_error"
	ReasonTooLarge         = "too_large"
	ReasonContentType      = "bad_content_type"
	ReasonTooManyRedirects = "too_many_redirects"
	ReasonRedirectBlocked  = "redirect_blocked"
	ReasonInvalidURL       = "invalid_url"
)

const (
	maxRedirects      = 3
	probeUserAgent    = "owletly-xr-asset-check/1.0 (+https://owletly.com/xr)"
	maxDetailLen      = 160
	probeDialTimeout  = 5 * time.Second
	probeTLSHandshake = 5 * time.Second
)

var (
	errBlockedAddress = errors.New("try: address is not a public internet address")
	errRedirectLimit  = errors.New("try: too many redirects")
	errRedirectTarget = errors.New("try: redirect target is not allowed")
)

// blockedPrefixes are the address ranges a server-side fetch must never reach: loopback, private, link-local
// (including the cloud metadata address 169.254.169.254), carrier-grade NAT, documentation, benchmarking,
// multicast and reserved space; for IPv6 also the transition ranges that can embed an IPv4 address.
var blockedPrefixes = mustPrefixes(
	"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.0.0.0/24",
	"192.0.2.0/24", "192.88.99.0/24", "192.168.0.0/16", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24",
	"224.0.0.0/4", "240.0.0.0/4",
	"::/128", "::1/128", "64:ff9b::/96", "64:ff9b:1::/48", "100::/64", "2001::/32", "2001:2::/48", "2001:10::/28",
	"2001:db8::/32", "2002::/16", "fc00::/7", "fe80::/10", "ff00::/8",
)

func mustPrefixes(cidrs ...string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(cidrs))
	for _, c := range cidrs {
		out = append(out, netip.MustParsePrefix(c))
	}
	return out
}

// isPublicIP reports whether ip is a globally routable unicast address.
func isPublicIP(ip net.IP) bool {
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	a = a.Unmap()
	if !a.IsValid() || !a.IsGlobalUnicast() {
		return false
	}
	for _, p := range blockedPrefixes {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// httpProber is the production Prober. SSRF defences, in order of importance:
//
//  1. the dialer's Control hook checks the address the socket is about to connect to, AFTER DNS resolution and
//     for every attempt, so DNS rebinding, redirects and multi-record answers cannot reach a private address;
//  2. every redirect hop must again be an https public DNS name on port 443 (at most 3 hops);
//  3. environment proxies are ignored (a proxy would resolve names itself);
//  4. only response headers are read (HEAD, or a 1-byte ranged GET): no body ever reaches the server's memory
//     or logs, and Detail never echoes server-provided text beyond the status line and content type.
type httpProber struct {
	client *http.Client
}

func newHTTPProber() *httpProber {
	dialer := &net.Dialer{
		Timeout:   probeDialTimeout,
		KeepAlive: -1,
		Control: func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return errBlockedAddress
			}
			if ip := net.ParseIP(host); ip == nil || !isPublicIP(ip) {
				return errBlockedAddress
			}
			return nil
		},
	}
	tr := &http.Transport{
		Proxy:                 nil,
		DialContext:           dialer.DialContext,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:   probeTLSHandshake,
		ResponseHeaderTimeout: 15 * time.Second,
		DisableKeepAlives:     true,
		ForceAttemptHTTP2:     true,
	}
	return &httpProber{client: &http.Client{
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return errRedirectLimit
			}
			if req.URL.Scheme != "https" || (req.URL.Port() != "" && req.URL.Port() != "443") ||
				publicHostnameProblem(strings.ToLower(req.URL.Hostname())) != "" {
				return errRedirectTarget
			}
			return nil
		},
	}}
}

// Probe implements Prober.
func (p *httpProber) Probe(ctx context.Context, req ProbeRequest) ProbeResult {
	if req.Timeout <= 0 {
		req.Timeout = 8 * time.Second
	}
	if _, fe := ValidateAssetURL("url", req.URL, req.Kind, roleAsset, req.Allow); fe != nil {
		return ProbeResult{Reason: ReasonInvalidURL, Detail: fe.Message}
	}
	ctx, cancel := context.WithTimeout(ctx, req.Timeout)
	defer cancel()

	res, retryWithGet := p.do(ctx, http.MethodHead, req)
	if retryWithGet {
		// Signed URLs are often valid for GET only (the signature covers the method) and some servers
		// reject HEAD: ask for one byte instead.
		res, _ = p.do(ctx, http.MethodGet, req)
	}
	return res
}

func (p *httpProber) do(ctx context.Context, method string, req ProbeRequest) (ProbeResult, bool) {
	hr, err := http.NewRequestWithContext(ctx, method, req.URL, nil)
	if err != nil {
		return ProbeResult{Reason: ReasonInvalidURL, Detail: "not a valid URL"}, false
	}
	hr.Header.Set("User-Agent", probeUserAgent)
	hr.Header.Set("Accept", "*/*")
	if method == http.MethodGet {
		hr.Header.Set("Range", "bytes=0-0")
	}
	resp, err := p.client.Do(hr)
	if err != nil {
		return classifyDialError(err), false
	}
	_ = resp.Body.Close() // never read the body: we only want the headers
	res := ProbeResult{Status: resp.StatusCode, ContentType: clip(resp.Header.Get("Content-Type"), 100)}
	switch {
	case resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusPartialContent:
	case method == http.MethodHead && (resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotImplemented ||
		resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusBadRequest):
		return res, true
	default:
		res.Reason = "http_" + strconv.Itoa(resp.StatusCode)
		res.Detail = fmt.Sprintf("the server answered %d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
		res.Transient = resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
		return res, false
	}
	size := resp.ContentLength
	if resp.StatusCode == http.StatusPartialContent {
		size = totalFromContentRange(resp.Header.Get("Content-Range"))
	} else if method == http.MethodGet {
		size = resp.ContentLength // a server that ignored Range still tells us the full length
	}
	if size >= 0 {
		res.SizeBytes = &size
	}
	if req.MaxBytes > 0 && size > req.MaxBytes {
		res.Reason, res.Detail = ReasonTooLarge, fmt.Sprintf("the file is %d bytes, over the %d byte limit", size, req.MaxBytes)
		return res, false
	}
	if !ContentTypeAcceptable(req.Kind, res.ContentType) {
		res.Reason, res.Detail = ReasonContentType, fmt.Sprintf("content type %q does not fit a %s asset", res.ContentType, req.Kind)
		return res, false
	}
	res.OK = true
	return res, false
}

// totalFromContentRange parses "bytes 0-0/12345" (-1 when unknown).
func totalFromContentRange(h string) int64 {
	_, total, ok := strings.Cut(h, "/")
	if !ok || total == "*" {
		return -1
	}
	n, err := strconv.ParseInt(strings.TrimSpace(total), 10, 64)
	if err != nil || n < 0 {
		return -1
	}
	return n
}

func classifyDialError(err error) ProbeResult {
	var dns *net.DNSError
	var cert x509.CertificateInvalidError
	var verify *tls.CertificateVerificationError
	switch {
	case errors.Is(err, errBlockedAddress):
		return ProbeResult{Reason: ReasonBlockedAddress, Detail: "the host resolves to a non-public address"}
	case errors.Is(err, errRedirectLimit):
		return ProbeResult{Reason: ReasonTooManyRedirects, Detail: "too many redirects"}
	case errors.Is(err, errRedirectTarget):
		return ProbeResult{Reason: ReasonRedirectBlocked, Detail: "the URL redirects to a host that is not allowed"}
	case errors.Is(err, context.DeadlineExceeded):
		return ProbeResult{Reason: ReasonTimeout, Detail: "the server did not answer in time", Transient: true}
	case errors.Is(err, context.Canceled):
		return ProbeResult{Reason: ReasonTimeout, Detail: "the check was cancelled", Transient: true}
	case errors.As(err, &dns):
		return ProbeResult{Reason: ReasonDNS, Detail: "the host name could not be resolved", Transient: dns.IsTemporary || dns.IsTimeout}
	case errors.As(err, &verify), errors.As(err, &cert):
		return ProbeResult{Reason: ReasonTLS, Detail: "the server's TLS certificate is not valid"}
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return ProbeResult{Reason: ReasonTimeout, Detail: "the server did not answer in time", Transient: true}
	}
	var ue *url.Error
	if errors.As(err, &ue) && strings.Contains(ue.Error(), "x509") {
		return ProbeResult{Reason: ReasonTLS, Detail: "the server's TLS certificate is not valid"}
	}
	return ProbeResult{Reason: ReasonConnect, Detail: "could not connect to the server", Transient: true}
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
