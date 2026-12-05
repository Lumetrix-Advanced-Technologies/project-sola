package httpx

import (
	"net/http"
	"net/http/httptest"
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
