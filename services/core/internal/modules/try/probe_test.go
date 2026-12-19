package try

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestIsPublicIP(t *testing.T) {
	tests := []struct {
		ip   string
		want bool
	}{
		{"8.8.8.8", true},
		{"1.1.1.1", true},
		{"151.101.1.69", true},
		{"2606:4700:4700::1111", true},
		{"2a00:1450:4001:81b::200e", true},

		{"127.0.0.1", false},
		{"127.255.255.254", false},
		{"10.0.0.1", false},
		{"172.16.0.1", false},
		{"172.31.255.255", false},
		{"192.168.1.1", false},
		{"169.254.169.254", false}, // cloud metadata
		{"100.64.0.1", false},      // carrier-grade NAT
		{"0.0.0.0", false},
		{"224.0.0.1", false},
		{"240.0.0.1", false},
		{"255.255.255.255", false},
		{"198.18.0.1", false},
		{"192.0.2.1", false},
		{"::1", false},
		{"::", false},
		{"fe80::1", false},
		{"fc00::1", false},
		{"fd12:3456::1", false},
		{"ff02::1", false},
		{"::ffff:127.0.0.1", false}, // IPv4-mapped loopback
		{"::ffff:10.0.0.1", false},
		{"::ffff:8.8.8.8", true}, // mapped public address is public
		{"64:ff9b::7f00:1", false},
		{"2002:7f00:1::1", false}, // 6to4 embedding 127.0.0.1
		{"2001:db8::1", false},
	}
	for _, tc := range tests {
		ip := net.ParseIP(tc.ip)
		if ip == nil {
			t.Fatalf("bad test ip %q", tc.ip)
		}
		if got := isPublicIP(ip); got != tc.want {
			t.Errorf("isPublicIP(%s) = %v, want %v", tc.ip, got, tc.want)
		}
	}
	if isPublicIP(nil) || isPublicIP(net.IP{1, 2}) {
		t.Error("malformed addresses must not be public")
	}
}

// testServer starts a TLS server and returns a prober whose client dials it for ANY host name (so the URL can
// be https://example.com/..., which the httptest certificate covers) while keeping the production redirect
// policy.
func testServer(t *testing.T, h http.HandlerFunc) (*httpProber, *httptest.Server) {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	tr := srv.Client().Transport.(*http.Transport).Clone()
	tr.DisableKeepAlives = true
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}
	return &httpProber{client: &http.Client{Transport: tr, CheckRedirect: newHTTPProber().client.CheckRedirect}}, srv
}

func probeReq(path string) ProbeRequest {
	return ProbeRequest{URL: "https://example.com" + path, Kind: KindGLB, Timeout: 2 * time.Second}
}

func TestProbeHeadOK(t *testing.T) {
	var methods []string
	p, _ := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method)
		w.Header().Set("Content-Type", "model/gltf-binary")
		w.Header().Set("Content-Length", "123456")
		w.WriteHeader(200)
	})
	res := p.Probe(context.Background(), probeReq("/a.glb"))
	if !res.OK || res.Status != 200 || res.SizeBytes == nil || *res.SizeBytes != 123456 || res.ContentType != "model/gltf-binary" {
		t.Fatalf("result = %+v", res)
	}
	if len(methods) != 1 || methods[0] != http.MethodHead {
		t.Fatalf("methods = %v, want one HEAD (no body should be fetched)", methods)
	}
}

func TestProbeFallsBackToRangedGet(t *testing.T) {
	for _, headStatus := range []int{http.StatusMethodNotAllowed, http.StatusForbidden, http.StatusNotImplemented, http.StatusBadRequest} {
		t.Run(strconv.Itoa(headStatus), func(t *testing.T) {
			var ranges []string
			p, _ := testServer(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodHead {
					w.WriteHeader(headStatus)
					return
				}
				ranges = append(ranges, r.Header.Get("Range"))
				w.Header().Set("Content-Type", "application/octet-stream")
				w.Header().Set("Content-Range", "bytes 0-0/9876")
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write([]byte{0})
			})
			res := p.Probe(context.Background(), probeReq("/signed?sig=abc"))
			if !res.OK || res.SizeBytes == nil || *res.SizeBytes != 9876 {
				t.Fatalf("result = %+v", res)
			}
			if len(ranges) != 1 || ranges[0] != "bytes=0-0" {
				t.Fatalf("GET ranges = %v: the fallback must ask for a single byte", ranges)
			}
		})
	}
}

func TestProbeGetIgnoringRange(t *testing.T) {
	// a server that answers 200 with the whole file to a Range request still tells us the size; we never read it
	p, _ := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "model/vnd.usdz+zip")
		w.Header().Set("Content-Length", "5000")
		w.WriteHeader(200)
		_, _ = w.Write(make([]byte, 5000))
	})
	req := probeReq("/a.usdz")
	req.Kind = KindUSDZ
	res := p.Probe(context.Background(), req)
	if !res.OK || res.SizeBytes == nil || *res.SizeBytes != 5000 {
		t.Fatalf("result = %+v", res)
	}
}

func TestProbeStatusClassification(t *testing.T) {
	tests := []struct {
		status    int
		reason    string
		transient bool
	}{
		{404, "http_404", false},
		{410, "http_410", false},
		{401, "http_401", false},
		{500, "http_500", true},
		{502, "http_502", true},
		{503, "http_503", true},
		{429, "http_429", true},
	}
	for _, tc := range tests {
		t.Run(strconv.Itoa(tc.status), func(t *testing.T) {
			p, _ := testServer(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(tc.status) })
			res := p.Probe(context.Background(), probeReq("/a.glb"))
			if res.OK || res.Reason != tc.reason || res.Transient != tc.transient || res.Status != tc.status {
				t.Fatalf("result = %+v, want reason %s transient %v", res, tc.reason, tc.transient)
			}
			if res.Detail == "" || strings.Contains(res.Detail, "<") {
				t.Fatalf("detail should be a short plain sentence: %q", res.Detail)
			}
		})
	}
}

func TestProbeTooLargeAndWrongType(t *testing.T) {
	p, _ := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/big.glb":
			w.Header().Set("Content-Type", "model/gltf-binary")
			w.Header().Set("Content-Length", strconv.Itoa(30*1024*1024))
		case "/page.glb":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Content-Length", "512")
		}
		w.WriteHeader(200)
	})
	req := probeReq("/big.glb")
	req.MaxBytes = 20 * 1024 * 1024
	res := p.Probe(context.Background(), req)
	if res.OK || res.Reason != ReasonTooLarge || res.Transient || res.SizeBytes == nil {
		t.Fatalf("big: %+v", res)
	}
	req.MaxBytes = 0 // unlimited
	if res := p.Probe(context.Background(), req); !res.OK {
		t.Fatalf("big with no limit: %+v", res)
	}
	res = p.Probe(context.Background(), probeReq("/page.glb"))
	if res.OK || res.Reason != ReasonContentType || res.Transient {
		t.Fatalf("html page served as a model: %+v", res)
	}
}

func TestProbeRedirects(t *testing.T) {
	var loops atomic.Int32
	p, _ := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/start":
			http.Redirect(w, r, "https://example.com/final.glb", http.StatusFound)
		case "/to-http":
			http.Redirect(w, r, "http://example.com/x.glb", http.StatusFound)
		case "/to-port":
			http.Redirect(w, r, "https://example.com:8443/x.glb", http.StatusFound)
		case "/to-ip":
			http.Redirect(w, r, "https://127.0.0.1/x.glb", http.StatusFound)
		case "/to-meta":
			http.Redirect(w, r, "https://169.254.169.254/latest/meta-data", http.StatusFound)
		case "/to-local":
			http.Redirect(w, r, "https://intranet/x.glb", http.StatusFound)
		case "/loop":
			loops.Add(1)
			http.Redirect(w, r, "https://example.com/loop", http.StatusFound)
		default:
			w.Header().Set("Content-Type", "model/gltf-binary")
			w.Header().Set("Content-Length", "77")
			w.WriteHeader(200)
		}
	})
	res := p.Probe(context.Background(), probeReq("/start"))
	if !res.OK || res.SizeBytes == nil || *res.SizeBytes != 77 {
		t.Fatalf("a redirect to a public https host must be followed: %+v", res)
	}
	for _, path := range []string{"/to-http", "/to-port", "/to-ip", "/to-meta", "/to-local"} {
		res := p.Probe(context.Background(), probeReq(path))
		if res.OK || res.Reason != ReasonRedirectBlocked || res.Transient {
			t.Errorf("%s: %+v, want redirect_blocked", path, res)
		}
	}
	res = p.Probe(context.Background(), probeReq("/loop"))
	if res.OK || res.Reason != ReasonTooManyRedirects {
		t.Fatalf("loop: %+v", res)
	}
	if n := loops.Load(); n > maxRedirects+2 {
		t.Fatalf("followed %d hops of a redirect loop", n)
	}
}

func TestProbeTimeout(t *testing.T) {
	p, _ := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(2 * time.Second):
		case <-r.Context().Done():
		}
	})
	req := probeReq("/slow.glb")
	req.Timeout = 80 * time.Millisecond
	start := time.Now()
	res := p.Probe(context.Background(), req)
	if res.OK || res.Reason != ReasonTimeout || !res.Transient {
		t.Fatalf("result = %+v", res)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("the check ignored its timeout: %v", time.Since(start))
	}
}

func TestProbeUntrustedCertificate(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	defer srv.Close()
	// a client that trusts nothing: the self-signed test certificate must be rejected, not skipped
	tr := &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}, DisableKeepAlives: true,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		}}
	p := &httpProber{client: &http.Client{Transport: tr}}
	res := p.Probe(context.Background(), probeReq("/a.glb"))
	if res.OK || res.Reason != ReasonTLS || res.Transient {
		t.Fatalf("result = %+v, want tls_error", res)
	}
}

func TestProbeRefusesPrivateAddresses(t *testing.T) {
	// the production prober resolves, then checks the socket's address before connecting: a server on loopback
	// is unreachable even when the URL looks fine
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("the request reached a loopback server: SSRF guard failed")
		w.WriteHeader(200)
	}))
	defer srv.Close()
	p := newHTTPProber()
	res, _ := p.do(context.Background(), http.MethodHead, ProbeRequest{URL: srv.URL + "/a.glb", Kind: KindGLB})
	if res.OK || res.Reason != ReasonBlockedAddress || res.Transient {
		t.Fatalf("result = %+v, want blocked_address", res)
	}
	// localhost resolves to loopback too
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	res, _ = p.do(context.Background(), http.MethodHead, ProbeRequest{URL: "https://localhost:" + port + "/a.glb", Kind: KindGLB})
	if res.OK || res.Reason != ReasonBlockedAddress {
		t.Fatalf("localhost: %+v", res)
	}
}

func TestProbeRejectsBadURLsWithoutNetwork(t *testing.T) {
	p := newHTTPProber()
	for _, u := range []string{"http://cdn.shop.example/a.glb", "https://127.0.0.1/a.glb", "https://169.254.169.254/x", "https://localhost/a.glb",
		"https://user:pw@cdn.shop.example/a.glb", "https://cdn.shop.example:8443/a.glb", "not a url", ""} {
		res := p.Probe(context.Background(), ProbeRequest{URL: u, Kind: KindGLB, Timeout: time.Second})
		if res.OK || res.Reason != ReasonInvalidURL || res.Transient || res.Status != 0 {
			t.Errorf("%q: %+v, want invalid_url", u, res)
		}
	}
	// the allowlist applies to the probe too
	res := p.Probe(context.Background(), ProbeRequest{URL: "https://evil.example/a.glb", Kind: KindGLB, Allow: []string{"cdn.shop.example"}})
	if res.OK || res.Reason != ReasonInvalidURL {
		t.Errorf("allowlist: %+v", res)
	}
}

func TestClassifyDialError(t *testing.T) {
	tests := []struct {
		name      string
		err       error
		reason    string
		transient bool
	}{
		{"deadline", context.DeadlineExceeded, ReasonTimeout, true},
		{"canceled", context.Canceled, ReasonTimeout, true},
		{"blocked", errBlockedAddress, ReasonBlockedAddress, false},
		{"redirects", errRedirectLimit, ReasonTooManyRedirects, false},
		{"redirect target", errRedirectTarget, ReasonRedirectBlocked, false},
		{"dns not found", &net.DNSError{Err: "no such host", IsNotFound: true}, ReasonDNS, false},
		{"dns timeout", &net.DNSError{Err: "timeout", IsTimeout: true}, ReasonDNS, true},
		{"connection refused", &net.OpError{Op: "dial", Err: net.UnknownNetworkError("refused")}, ReasonConnect, true},
	}
	for _, tc := range tests {
		res := classifyDialError(tc.err)
		if res.Reason != tc.reason || res.Transient != tc.transient || res.OK {
			t.Errorf("%s: %+v, want %s transient=%v", tc.name, res, tc.reason, tc.transient)
		}
	}
}

func TestTotalFromContentRange(t *testing.T) {
	tests := map[string]int64{"bytes 0-0/12345": 12345, "bytes 0-0/*": -1, "": -1, "bytes 0-0": -1, "bytes 0-0/abc": -1, "bytes 0-0/-5": -1, "bytes 0-0/ 77 ": 77}
	for in, want := range tests {
		if got := totalFromContentRange(in); got != want {
			t.Errorf("totalFromContentRange(%q) = %d, want %d", in, got, want)
		}
	}
	if clip("abcdef", 3) != "abc" || clip("ab", 3) != "ab" {
		t.Error("clip")
	}
}

// TestProbeRealNetwork runs the production prober against the public sample models the seeder uses. It needs
// internet access, so it is opt-in: OWLETLY_TRY_NETWORK_TESTS=1 go test ./internal/modules/try -run RealNetwork -v
func TestProbeRealNetwork(t *testing.T) {
	if os.Getenv("OWLETLY_TRY_NETWORK_TESTS") != "1" {
		t.Skip("set OWLETLY_TRY_NETWORK_TESTS=1 to probe the public sample models")
	}
	p := newHTTPProber()
	for _, e := range seedEntries {
		for _, a := range e.assets {
			if a.status == StatusFailed {
				continue // the deliberately broken demo asset
			}
			for _, u := range []string{a.url, a.poster} {
				if u == "" {
					continue
				}
				kind := a.kind
				if u == a.poster {
					kind = KindImage360 // a poster is an image
				}
				res := p.Probe(context.Background(), ProbeRequest{URL: u, Kind: kind, MaxBytes: 20 * 1024 * 1024, Timeout: 15 * time.Second})
				if !res.OK {
					t.Errorf("%s (%s): %+v", u, kind, res)
					continue
				}
				if u == a.url && a.size > 0 && res.SizeBytes != nil && *res.SizeBytes != a.size {
					t.Logf("%s: size is now %d, the seed says %d", u, *res.SizeBytes, a.size)
				}
			}
		}
	}
	// the deliberately broken one is a plain DNS failure, not a crash
	res := p.Probe(context.Background(), ProbeRequest{URL: "https://cdn.dhakathreads.example/360/hoodie-black-36.jpg", Kind: KindImage360, Timeout: 10 * time.Second})
	if res.OK || res.Reason == "" {
		t.Errorf("the broken demo URL probed OK: %+v", res)
	}
	t.Logf("broken demo url -> %s (%s)", res.Reason, res.Detail)
}
