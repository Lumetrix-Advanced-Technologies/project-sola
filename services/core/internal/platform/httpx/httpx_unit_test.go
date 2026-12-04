package httpx

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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
	if clientIP(r) != "203.0.113.9" {
		t.Fatal("public peer must not be able to spoof X-Forwarded-For")
	}
	r.RemoteAddr = "10.0.0.2:5555"
	if clientIP(r) != "1.2.3.4" {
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
	} {
		if got := RedactPath(in); got != want {
			t.Errorf("RedactPath(%q) = %q, want %q", in, got, want)
		}
	}
}
