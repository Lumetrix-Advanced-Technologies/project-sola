package httpx

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Credentialed CORS (2026-12-05) is answered only to the console's exact origins: they receive their own origin and
// Access-Control-Allow-Credentials on the preflight and on the response; every other allowed origin keeps plain CORS
// (bearer tokens, no cookies), and "*" never comes with credentials.
func TestCORSCredentialsOnlyForConsoleOrigins(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusCreated) })
	do := func(h http.Handler, method, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/v1/connect/connections", nil)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if method == http.MethodOptions {
			r.Header.Set("Access-Control-Request-Method", "POST")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	h := CORS([]string{"https://ops.owletly.test"}, "https://app.owletly.test/")(ok)
	for _, m := range []string{http.MethodOptions, http.MethodPost} {
		rec := do(h, m, "https://app.owletly.test")
		if rec.Header().Get("Access-Control-Allow-Origin") != "https://app.owletly.test" || rec.Header().Get("Access-Control-Allow-Credentials") != "true" {
			t.Fatalf("%s from the console: %v", m, rec.Header())
		}
		rec = do(h, m, "https://ops.owletly.test")
		if rec.Header().Get("Access-Control-Allow-Origin") != "https://ops.owletly.test" || rec.Header().Get("Access-Control-Allow-Credentials") != "" {
			t.Fatalf("%s from ops (no cookies): %v", m, rec.Header())
		}
		rec = do(h, m, "https://evil.test")
		if rec.Header().Get("Access-Control-Allow-Origin") != "" || rec.Header().Get("Access-Control-Allow-Credentials") != "" {
			t.Fatalf("%s from another origin: %v", m, rec.Header())
		}
	}
	if rec := do(h, http.MethodOptions, "https://app.owletly.test"); rec.Code != http.StatusNoContent {
		t.Fatalf("preflight %d", rec.Code)
	}
	// "*" stays anonymous; a credential origin still gets its own origin echoed with credentials
	star := CORS([]string{"*"}, "https://app.owletly.test", "*")(ok)
	if rec := do(star, http.MethodPost, "https://any.test"); rec.Header().Get("Access-Control-Allow-Origin") != "*" ||
		rec.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Fatalf("wildcard: %v", rec.Header())
	}
	if rec := do(star, http.MethodPost, "https://app.owletly.test"); rec.Header().Get("Access-Control-Allow-Origin") != "https://app.owletly.test" ||
		rec.Header().Get("Access-Control-Allow-Credentials") != "true" {
		t.Fatalf("console under wildcard: %v", rec.Header())
	}
	// no credential origins: the middleware behaves as before
	plain := CORS([]string{"https://app.owletly.test"})(ok)
	if rec := do(plain, http.MethodPost, "https://app.owletly.test"); rec.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Fatalf("credentials without configuration: %v", rec.Header())
	}
}

// The live-session stream resumes with Last-Event-ID (packages/sdk/src/modules/live.ts), and browser MCP clients send
// MCP-Protocol-Version: a preflight from an allowed origin must allow both, or every reconnect of the live console on
// another origin fails (hosting-topology WEB-1, EDGE-2). The answer is cached for two hours (EDGE-9).
func TestCORSPreflightAllowsTheStreamCursorAndCachesForTwoHours(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	h := CORS([]string{"https://app.owletly.test"})(ok)
	r := httptest.NewRequest(http.MethodOptions, "/v1/live/sessions/s1/stream", nil)
	r.Header.Set("Origin", "https://app.owletly.test")
	r.Header.Set("Access-Control-Request-Method", "GET")
	r.Header.Set("Access-Control-Request-Headers", "authorization, last-event-id")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusNoContent || rec.Header().Get("Access-Control-Allow-Origin") != "https://app.owletly.test" {
		t.Fatalf("preflight %d %v", rec.Code, rec.Header())
	}
	allowed := map[string]bool{}
	for _, f := range strings.Split(rec.Header().Get("Access-Control-Allow-Headers"), ",") {
		allowed[strings.ToLower(strings.TrimSpace(f))] = true
	}
	// every header the browser asked for is allowed (header names are case-insensitive)
	for _, f := range strings.Split(r.Header.Get("Access-Control-Request-Headers"), ",") {
		if !allowed[strings.TrimSpace(f)] {
			t.Fatalf("%q is not allowed: %q", f, rec.Header().Get("Access-Control-Allow-Headers"))
		}
	}
	for _, want := range []string{"authorization", "content-type", "idempotency-key", "x-request-id", "last-event-id", "mcp-protocol-version"} {
		if !allowed[want] {
			t.Fatalf("%s missing from %q", want, rec.Header().Get("Access-Control-Allow-Headers"))
		}
	}
	if got := rec.Header().Get("Access-Control-Max-Age"); got != "7200" {
		t.Fatalf("Max-Age %q", got)
	}
	vary := strings.Join(rec.Header().Values("Vary"), ",")
	for _, want := range []string{"Origin", "Access-Control-Request-Method", "Access-Control-Request-Headers"} {
		if !strings.Contains(vary, want) {
			t.Fatalf("Vary %q lacks %s", vary, want)
		}
	}
}

// Once CORS is configured, every response varies by Origin — an allowed origin, another origin and no Origin at all —
// so a shared cache never hands one origin's copy (or a copy without CORS headers) to another (EDGE-9). Without any
// configured origin the middleware adds nothing, as before.
func TestCORSAlwaysVariesByOriginWhenConfigured(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	get := func(h http.Handler, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/v1/catalog/products", nil)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	for _, h := range []http.Handler{
		CORS([]string{"https://app.owletly.test"})(ok),
		CORS(nil, "https://app.owletly.test")(ok),
		CORS([]string{"*"})(ok),
	} {
		for _, origin := range []string{"https://app.owletly.test", "https://evil.test", ""} {
			rec := get(h, origin)
			if got := rec.Header().Values("Vary"); len(got) != 1 || got[0] != "Origin" {
				t.Fatalf("origin %q: Vary %v", origin, got)
			}
		}
	}
	if rec := get(CORS(nil)(ok), "https://app.owletly.test"); len(rec.Header().Values("Vary")) != 0 || rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("CORS not configured: %v", rec.Header())
	}
}

// AnyOrigin (billing's public, cacheable catalogue and quote) answers "*" without credentials to every origin, the
// console's credential origin included, and drops Origin from Vary while keeping any other Vary field: the cached copy
// is the same whoever asked (EDGE-9).
func TestAnyOriginServesOneCopyToEveryOrigin(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=300")
		w.WriteHeader(http.StatusOK)
	})
	pre := func(next http.Handler) http.Handler { // something else that varies the answer
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Add("Vary", "Accept-Encoding")
			next.ServeHTTP(w, r)
		})
	}
	h := CORS([]string{"https://ops.owletly.test"}, "https://app.owletly.test")(pre(AnyOrigin(ok)))
	for _, origin := range []string{"https://app.owletly.test", "https://ops.owletly.test", "https://shop.example", ""} {
		r := httptest.NewRequest(http.MethodGet, "/public/v1/billing/catalog", nil)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		hd := rec.Header()
		if hd.Get("Access-Control-Allow-Origin") != "*" || hd.Get("Access-Control-Allow-Credentials") != "" ||
			!strings.Contains(hd.Get("Access-Control-Expose-Headers"), "Retry-After") {
			t.Fatalf("origin %q: %v", origin, hd)
		}
		if got := hd.Values("Vary"); len(got) != 1 || got[0] != "Accept-Encoding" {
			t.Fatalf("origin %q: Vary %v", origin, got)
		}
	}
}

// AnyOrigin does not depend on OWLETLY_CORS_ORIGINS: with no origin configured (CORS(nil), which adds nothing) the
// public cacheable routes still answer "*" without credentials and without Vary: Origin. Before 2026-12-28 they sent no
// CORS header at all in that case (hosting-topology §8 records the change).
func TestAnyOriginAnswersStarWithoutCORSConfigured(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	h := CORS(nil)(AnyOrigin(ok))
	for _, origin := range []string{"https://shop.example", ""} {
		r := httptest.NewRequest(http.MethodGet, "/public/v1/billing/catalog", nil)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if hd := rec.Header(); hd.Get("Access-Control-Allow-Origin") != "*" || hd.Get("Access-Control-Allow-Credentials") != "" || len(hd.Values("Vary")) != 0 {
			t.Fatalf("origin %q: %v", origin, hd)
		}
	}
}

// Origins match without case: an operator's OWLETLY_CONSOLE_URL=https://Console.example.net, listed the same way in
// OWLETLY_CORS_CREDENTIAL_ORIGINS, passes owletly-core's start-up check (which compares without case), so the
// browser's lower-case Origin must match it too, and it is the browser's Origin that is echoed.
func TestCORSOriginsMatchWithoutCase(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	h := CORS([]string{"https://Pay.Example.net"}, "https://Console.Example.net/")(ok)
	for origin, creds := range map[string]string{"https://console.example.net": "true", "https://pay.example.net": ""} {
		r := httptest.NewRequest(http.MethodGet, "/v1/me", nil)
		r.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Header().Get("Access-Control-Allow-Origin") != origin || rec.Header().Get("Access-Control-Allow-Credentials") != creds {
			t.Fatalf("%s: %v", origin, rec.Header())
		}
	}
	r := httptest.NewRequest(http.MethodGet, "/v1/me", nil)
	r.Header.Set("Origin", "https://console.example.net.evil.test")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("another origin: %v", rec.Header())
	}
}
