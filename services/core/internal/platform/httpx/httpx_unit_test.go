package httpx

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/rbac"
)

type cur struct {
	At time.Time `json:"a"`
	ID uuid.UUID `json:"i"`
}

func TestCursorRoundTrip(t *testing.T) {
	in := cur{At: time.Date(2026, 11, 18, 4, 0, 0, 0, time.UTC), ID: uuid.New()}
	s := EncodeCursor(in)
	if strings.ContainsAny(s, "+/=") {
		t.Fatalf("cursor not URL-safe: %q", s)
	}
	var out cur
	ok, err := DecodeCursor(s, &out)
	if err != nil || !ok || !out.At.Equal(in.At) || out.ID != in.ID {
		t.Fatalf("round trip: %v %v %+v", ok, err, out)
	}
	if ok, err := DecodeCursor("", &out); ok || err != nil {
		t.Fatal("empty cursor")
	}
	if _, err := DecodeCursor("!!!", &out); !apperr.HasCode(err, "invalid_cursor") {
		t.Fatalf("malformed cursor err = %v", err)
	}
}

func TestNewPageAndJSON(t *testing.T) {
	p := NewPage([]int{1, 2, 3}, 2, func(i int) any { return i })
	if len(p.Data) != 2 || p.NextCursor == "" {
		t.Fatalf("page %+v", p)
	}
	b, _ := json.Marshal(Page[int]{})
	if string(b) != `{"data":[],"next_cursor":null}` {
		t.Fatalf("empty page json %s", b)
	}
	if p := NewPage([]int{1}, 2, func(i int) any { return i }); p.NextCursor != "" {
		t.Fatal("last page has a cursor")
	}
}

func TestPageParams(t *testing.T) {
	r := httptest.NewRequest("GET", "/x", nil)
	if l, c, err := PageParams(r); l != DefaultLimit || c != "" || err != nil {
		t.Fatal("defaults")
	}
	for _, q := range []string{"limit=0", "limit=201", "limit=abc"} {
		if _, _, err := PageParams(httptest.NewRequest("GET", "/x?"+q, nil)); err == nil {
			t.Errorf("%s accepted", q)
		}
	}
	if l, c, _ := PageParams(httptest.NewRequest("GET", "/x?limit=200&cursor=abc", nil)); l != 200 || c != "abc" {
		t.Fatal("explicit")
	}
}

func TestDecode(t *testing.T) {
	type in struct {
		Name string `json:"name"`
	}
	var v in
	ok := httptest.NewRequest("POST", "/", strings.NewReader(`{"name":"x"}`))
	if err := Decode(ok, &v); err != nil || v.Name != "x" {
		t.Fatal(err)
	}
	for body, code := range map[string]string{
		`{"name":"x","extra":1}`:    "unknown_field",
		`{"name":`:                  "invalid_json",
		`{"name":"x"} {"name":"y"}`: "invalid_json",
		`{"name":"` + strings.Repeat("a", MaxBodyBytes) + `"}`: "body_too_large",
		``: "invalid_json",
	} {
		err := Decode(httptest.NewRequest("POST", "/", strings.NewReader(body)), &v)
		if ae, ok := apperr.As(err); !ok || ae.Status() != 400 {
			t.Errorf("body %.30q: err %v, want 400 %s", body, err, code)
		}
	}
}

func TestProblemWriterAndH(t *testing.T) {
	rec := httptest.NewRecorder()
	h := H(func(w http.ResponseWriter, r *http.Request) error {
		return apperr.RateLimited("slow down").WithMeta("retry_after", 7)
	})
	h(rec, httptest.NewRequest("GET", "/v1/x", nil))
	if rec.Code != 429 || rec.Header().Get("Retry-After") != "7" || rec.Header().Get("Content-Type") != ContentTypeProblem {
		t.Fatalf("%d %v", rec.Code, rec.Header())
	}
}

func TestRequireAndPrincipal(t *testing.T) {
	m := rbac.Build([]string{"books.journal.post", "books.report.read", "stock.item.write"})
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	do := func(p *Principal, perm string) int {
		r := httptest.NewRequest("POST", "/", nil)
		if p != nil {
			r = r.WithContext(WithPrincipal(r.Context(), *p))
		}
		rec := httptest.NewRecorder()
		Require(perm)(next).ServeHTTP(rec, r)
		return rec.Code
	}
	acc := Principal{UserID: uuid.New(), TenantID: uuid.New(), Roles: []string{"accountant"}, Permissions: m.ForRoles([]string{"accountant"})}
	owner := Principal{UserID: uuid.New(), TenantID: uuid.New(), Roles: []string{"owner"}}
	viewer := Principal{UserID: uuid.New(), TenantID: uuid.New(), Roles: []string{"viewer"}, Permissions: m.ForRoles([]string{"viewer"})}
	if do(&acc, "books.journal.post") != 204 || do(&acc, "stock.item.write") != 403 {
		t.Fatal("accountant grants")
	}
	if do(&owner, "anything.at.all") != 204 {
		t.Fatal("owner implies all")
	}
	if do(&viewer, "books.report.read") != 204 || do(&viewer, "books.journal.post") != 403 {
		t.Fatal("viewer grants")
	}
	if do(nil, "books.journal.post") != 401 {
		t.Fatal("anonymous")
	}
}

func TestClientIP(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "203.0.113.9:5555"
	r.Header.Set("X-Forwarded-For", "1.2.3.4")
	if (ClientIPConfig{}).clientIP(r) != "203.0.113.9" {
		t.Fatal("public peer must not be able to spoof X-Forwarded-For")
	}
	r.RemoteAddr = "10.0.0.2:5555"
	if (ClientIPConfig{}).clientIP(r) != "1.2.3.4" {
		t.Fatal("private proxy peer: X-Forwarded-For should be trusted")
	}
}

// Platform request (checkout.md §12, 2026-11-21): link tokens are bearer secrets and must not reach the
// access log, problem+json "instance" or platform.idempotency_keys.path.
func TestRedactPath(t *testing.T) {
	tok := "AQGiMK77W3FpqQOejiRqitnhB_EIO6bXOdcFFOVzXYZnaxJ3T7u_BgdRn7DjbhvuiJVXrVA"
	for in, want := range map[string]string{
		"/public/v1/checkout/links/" + tok + "/quote":                         "/public/v1/checkout/links/{token}/quote",
		"/public/v1/shield/advance/sa1.eyJ0aWQiOiIwMWEy.deadbeefcafebabe0123": "/public/v1/shield/advance/{token}",
		"/v1/sales/orders/f08f0c47-1d58-59c3-9562-9c8fa64b1cf7":               "/v1/sales/orders/f08f0c47-1d58-59c3-9562-9c8fa64b1cf7",
		"/v1/stock/products/by-sku/DT-HOOD-001-L-BLACK":                       "/v1/stock/products/by-sku/DT-HOOD-001-L-BLACK",
		"/healthz": "/healthz",
		// BUG-0443: card-like numbers (13–19 Luhn-valid digits, unbroken or grouped) in any module's path, short paths too
		"/v1/x/4111111111111111":                       "/v1/x/{card}",
		"/v1/x/4111-1111-1111-1111":                    "/v1/x/{card}",
		"/v1/x/4111 1111 1111 1111/notes":              "/v1/x/{card}/notes",
		"/v1/sales/orders/by-ref/ORD-5555555555554444": "/v1/sales/orders/by-ref/ORD-{card}",
		"/v1/x/4111111111111112":                       "/v1/x/4111111111111112",     // fails the Luhn check
		"/v1/x/41111111111111111111":                   "/v1/x/41111111111111111111", // 20 digits: an id, not a card
		"/v1/crm/contacts/by-phone/8801712345678":      "/v1/crm/contacts/by-phone/8801712345678",
		// a UUID whose digit groups would read as a Luhn-valid 4111 1111 1111 1111 stays an id
		"/v1/sales/orders/abcd4111-1111-1111-1111-abcdefabcdef": "/v1/sales/orders/abcd4111-1111-1111-1111-abcdefabcdef",
		// a token that contains a card-like run is masked whole, never partly
		"/public/v1/checkout/links/abcdefghij4111111111111111abcdefghijklmn": "/public/v1/checkout/links/{token}",
	} {
		if got := RedactPath(in); got != want {
			t.Errorf("RedactPath(%q) = %q, want %q", in, got, want)
		}
	}
}

// BUG-0443 (ADR-0021 Confirmation): a card number in the URL of any module, routed or not, never reaches the access
// log, a problem's "instance" or its detail.
func TestAccessLogNeverRecordsCardNumbers(t *testing.T) {
	var logs bytes.Buffer
	h := NewRouter(RouterConfig{Log: slog.New(slog.NewJSONHandler(&logs, nil)), Root: func(r chi.Router) {
		r.Get("/v1/probe/cards/{id}", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	}})
	for _, c := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/v1/probe/cards/4111111111111111", http.StatusNoContent},
		{"GET", "/v1/probe/cards/4111%201111%201111%201111", http.StatusNoContent},
		{"GET", "/v1/unknown/4111-1111-1111-1111", http.StatusNotFound},
		{"POST", "/v1/probe/cards/5555555555554444", http.StatusMethodNotAllowed},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(c.method, c.path, nil))
		if rec.Code != c.status {
			t.Fatalf("%s %s: %d %s", c.method, c.path, rec.Code, rec.Body)
		}
		if body := rec.Body.String(); leaksCard(body) || (c.status >= 400 && !strings.Contains(body, "{card}")) {
			t.Errorf("%s %s: problem %s", c.method, c.path, body)
		}
	}
	out := logs.String()
	if strings.Count(out, `"msg":"http request"`) != 4 || strings.Count(out, "{card}") < 4 {
		t.Fatalf("access log: %s", out)
	}
	if leaksCard(out) {
		t.Fatalf("a card number reached the access log: %s", out)
	}
}

func leaksCard(s string) bool {
	for _, pan := range []string{"4111111111111111", "4111-1111", "4111 1111", "5555555555554444"} {
		if strings.Contains(s, pan) {
			return true
		}
	}
	return false
}

// A-13 (founders, 2026-12-07): an operator without two-step login is told so (mfa_required), not "platform admins
// only"; an API key never reaches ops.
func TestRequirePlatformAdminAndMFA(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	do := func(p Principal) (int, string) {
		r := httptest.NewRequest("GET", "/ops/v1/modules", nil)
		r = r.WithContext(WithPrincipal(r.Context(), p))
		rec := httptest.NewRecorder()
		RequirePlatformAdmin(next).ServeHTTP(rec, r)
		var pr struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &pr)
		return rec.Code, pr.Code
	}
	key := uuid.New()
	for _, c := range []struct {
		p    Principal
		code int
		want string
	}{
		{Principal{UserID: uuid.New(), PlatformAdmin: true, MFA: true}, 204, ""},
		{Principal{UserID: uuid.New(), PlatformAdmin: true}, 204, ""}, // MFA optional: the authenticator decides
		{Principal{UserID: uuid.New(), AdminMFARequired: true}, 403, "mfa_required"},
		{Principal{UserID: uuid.New()}, 403, "platform_admin_required"},
		{Principal{APIKeyID: &key, PlatformAdmin: true}, 403, "platform_admin_required"},
		{Principal{APIKeyID: &key, AdminMFARequired: true}, 403, "platform_admin_required"},
	} {
		if code, got := do(c.p); code != c.code || got != c.want {
			t.Errorf("%+v: %d %q, want %d %q", c.p, code, got, c.code, c.want)
		}
	}
}

// OWLETLY_OPS_ALLOWED_CIDRS: only clients from the listed networks reach /ops/v1 (the address RealIP resolved).
func TestRequireNetwork(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	allowed := []netip.Prefix{netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("2001:db8::/32")}
	do := func(nets []netip.Prefix, remote, xff string) int {
		r := httptest.NewRequest("GET", "/ops/v1/system", nil)
		r.RemoteAddr = remote
		if xff != "" {
			r.Header.Set("X-Forwarded-For", xff)
		}
		rec := httptest.NewRecorder()
		RealIP(RequireNetwork(nets)(next)).ServeHTTP(rec, r)
		return rec.Code
	}
	if do(nil, "198.51.100.1:1", "") != 204 {
		t.Fatal("an empty allow-list must allow everyone")
	}
	if do(allowed, "203.0.113.50:1", "") != 204 || do(allowed, "[2001:db8::7]:1", "") != 204 {
		t.Fatal("an allowed client was refused")
	}
	if do(allowed, "198.51.100.1:1", "") != 403 {
		t.Fatal("a client outside the allow-list was let in")
	}
	// behind the reverse proxy (loopback peer) the forwarded address decides; a public peer cannot spoof it
	if do(allowed, "127.0.0.1:1", "203.0.113.9") != 204 || do(allowed, "127.0.0.1:1", "198.51.100.1") != 403 {
		t.Fatal("forwarded address behind the proxy")
	}
	if do(allowed, "198.51.100.1:1", "203.0.113.9") != 403 {
		t.Fatal("a public client spoofed X-Forwarded-For")
	}
}

// A session on a one-time password reaches only /me, change-password and logout (phase-1 review gap, 2026-12-07);
// API keys never carry the flag.
func TestRequireAuthOneTimePassword(t *testing.T) {
	h := RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	do := func(p Principal, method, path string) int {
		r := httptest.NewRequest(method, path, nil)
		r = r.WithContext(WithPrincipal(r.Context(), p))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	must := Principal{UserID: uuid.New(), PasswordChangeRequired: true}
	for _, c := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/v1/identity/me", 204}, {"POST", "/v1/identity/auth/change-password", 204}, {"POST", "/v1/identity/auth/logout/", 204},
		{"POST", "/v1/identity/me", 403}, {"GET", "/v1/sales/orders", 403}, {"GET", "/ops/v1/tenants", 403}, {"POST", "/v1/identity/mfa/totp/setup", 403},
	} {
		if got := do(must, c.method, c.path); got != c.want {
			t.Errorf("%s %s = %d, want %d", c.method, c.path, got, c.want)
		}
	}
	if got := do(Principal{UserID: uuid.New()}, "GET", "/v1/sales/orders"); got != 204 {
		t.Errorf("ordinary session %d", got)
	}
}

func TestReadBody(t *testing.T) {
	b, err := ReadBody(httptest.NewRequest("POST", "/x", strings.NewReader("12345")), 5)
	if err != nil || string(b) != "12345" {
		t.Fatalf("at the limit: %q %v", b, err)
	}
	if _, err := ReadBody(httptest.NewRequest("POST", "/x", strings.NewReader("123456")), 5); !apperr.HasCode(err, "body_too_large") {
		t.Fatalf("over the limit: %v", err)
	}
	if _, err := ReadBody(httptest.NewRequest("POST", "/x", iotest.ErrReader(errors.New("reset"))), 5); !apperr.HasCode(err, "invalid_body") {
		t.Fatalf("unreadable: %v", err)
	}
}

func TestMemWriter(t *testing.T) {
	w := NewMemWriter()
	_, _ = w.Write([]byte("a"))
	w.WriteHeader(http.StatusTeapot) // too late: the body came first
	w.Header().Set("X-K", "v")
	if w.Status != http.StatusOK || w.Body.String() != "a" || w.H.Get("X-K") != "v" {
		t.Fatalf("body first: %d %q %v", w.Status, w.Body.String(), w.H)
	}
	w = NewMemWriter()
	w.WriteHeader(http.StatusCreated)
	w.WriteHeader(http.StatusTeapot)
	if w.Status != http.StatusCreated {
		t.Fatalf("first status kept: %d", w.Status)
	}
}
