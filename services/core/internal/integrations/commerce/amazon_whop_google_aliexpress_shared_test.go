package commerce

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Test kit shared by the Amazon, Whop, Google and AliExpress contract tests: an httptest server that replays
// response shapes from testdata/<platform>/ (taken from the platforms' official documentation and models) and
// records every request so tests assert headers, query parameters, bodies and signatures. No test calls a real
// endpoint.

type lvFakeCall struct {
	Method string
	Path   string
	Query  url.Values
	Header http.Header
	Body   []byte
}

type lvFake struct {
	t      *testing.T
	srv    *httptest.Server
	mu     sync.Mutex
	calls  []lvFakeCall
	routes map[string]func(w http.ResponseWriter, r *http.Request, body []byte)
}

func newLVFake(t *testing.T) *lvFake {
	t.Helper()
	f := &lvFake{t: t, routes: map[string]func(http.ResponseWriter, *http.Request, []byte){}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.calls = append(f.calls, lvFakeCall{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query(), Header: r.Header.Clone(), Body: body})
		h := f.routes[r.Method+" "+r.URL.Path]
		f.mu.Unlock()
		if h == nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"errors":[{"code":"NotFound","message":"no route"}]}`))
			return
		}
		h(w, r, body)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *lvFake) on(method, path string, h func(w http.ResponseWriter, r *http.Request, body []byte)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.routes[method+" "+path] = h
}

// file serves a testdata fixture with a status.
func (f *lvFake) file(status int, platform, name string) func(http.ResponseWriter, *http.Request, []byte) {
	b := lvFixture(f.t, platform, name)
	return func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(b)
	}
}

func (f *lvFake) raw(status int, body string, hdr ...string) func(http.ResponseWriter, *http.Request, []byte) {
	return func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		for i := 0; i+1 < len(hdr); i += 2 {
			w.Header().Set(hdr[i], hdr[i+1])
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func (f *lvFake) all(method, path string) []lvFakeCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []lvFakeCall
	for _, c := range f.calls {
		if c.Method == method && c.Path == path {
			out = append(out, c)
		}
	}
	return out
}

func (f *lvFake) last(method, path string) lvFakeCall {
	f.t.Helper()
	cs := f.all(method, path)
	if len(cs) == 0 {
		f.t.Fatalf("no %s %s call (calls: %v)", method, path, f.paths())
	}
	return cs[len(cs)-1]
}

func (f *lvFake) paths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.calls))
	for _, c := range f.calls {
		out = append(out, c.Method+" "+c.Path)
	}
	return out
}

func lvFixture(t *testing.T, platform, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", platform, name))
	if err != nil {
		t.Fatalf("fixture %s/%s: %v", platform, name, err)
	}
	return b
}

func lvMustNoErr(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func lvSortedKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// --- shared helper tests -------------------------------------------------------------------------------------------

func TestLVMinorUnits(t *testing.T) {
	cases := []struct {
		in, cur string
		want    int64
	}{
		{"12.34", "USD", 1234}, {"-0.5", "GBP", -50}, {"17", "BDT", 1700}, {"0.0042", "GBP", 0}, {"0.005", "USD", 0},
		{"0.015", "USD", 2}, {"-0.015", "USD", -2}, {"1200", "JPY", 1200}, {"1e2", "EUR", 10000}, {"", "USD", 0},
		{"1.2345", "KWD", 1234}, {"1.2355", "KWD", 1236},
	}
	for _, c := range cases {
		got, err := lvMinor(c.in, c.cur)
		if err != nil || got != c.want {
			t.Errorf("lvMinor(%q, %s) = %d, %v; want %d", c.in, c.cur, got, err, c.want)
		}
	}
	for _, bad := range []string{"12,34", "1/3", "abc", "NaN", "--1"} {
		if _, err := lvMinor(bad, "USD"); err == nil {
			t.Errorf("lvMinor(%q) accepted", bad)
		}
	}
	if _, err := lvMinor("99999999999999999999999", "USD"); !errors.Is(err, money.ErrOverflow) {
		t.Errorf("overflow: %v", err)
	}
	for _, c := range []struct {
		minor int64
		cur   string
		want  string
	}{{1234, "USD", "12.34"}, {5, "USD", "0.05"}, {-5, "USD", "-0.05"}, {1200, "JPY", "1200"}, {0, "BDT", "0.00"}, {1, "KWD", "0.001"}} {
		if got := lvDecimal(c.minor, c.cur); got != c.want {
			t.Errorf("lvDecimal(%d, %s) = %s, want %s", c.minor, c.cur, got, c.want)
		}
	}
	for _, c := range []struct {
		in   string
		want int64
		ok   bool
	}{{"100", 100, true}, {"100.0", 100, true}, {"2.5", 2, true}, {"", 0, false}, {"x", 0, false}} {
		if got, ok := lvWhole(c.in); got != c.want || ok != c.ok {
			t.Errorf("lvWhole(%q) = %d %v", c.in, got, ok)
		}
	}
	for _, c := range []struct{ total, qty, unit, disc int64 }{{1000, 3, 334, 2}, {3498, 2, 1749, 0}, {0, 2, 0, 0}, {7, 0, 7, 0}} {
		u, d := lvSplitLine(c.total, c.qty)
		if u != c.unit || d != c.disc {
			t.Errorf("lvSplitLine(%d,%d) = %d,%d", c.total, c.qty, u, d)
		}
		if c.qty > 0 && c.total > 0 && u*c.qty-d != c.total {
			t.Errorf("split does not add up")
		}
	}
}

func TestLVCursorAndHelpers(t *testing.T) {
	type st struct {
		A string `json:"a"`
		N int    `json:"n"`
	}
	c := lvEncodeCursor(st{A: "x", N: 3})
	var back st
	lvMustNoErr(t, lvDecodeCursor(c, &back))
	if back.A != "x" || back.N != 3 {
		t.Fatalf("cursor round trip %+v", back)
	}
	var empty st
	lvMustNoErr(t, lvDecodeCursor("", &empty))
	if err := lvDecodeCursor("not-base64!!", &empty); !apperr.HasCode(err, "invalid_cursor") {
		t.Fatalf("bad cursor: %v", err)
	}
	if got := lvStripHTML("<p>Soft&nbsp;<b>cotton</b></p>\n<script>x</script>", 100); got != "Soft cotton x" {
		t.Fatalf("strip: %q", got)
	}
	if got := lvClean("a\x00b\tc", 10); got != "a b c" {
		t.Fatalf("clean: %q", got)
	}
	if lvTime("2026-12-01T10:30:00Z").IsZero() || lvTime("2026-12-01 10:30:00").IsZero() || !lvTime("junk").IsZero() {
		t.Fatal("lvTime")
	}
	old := Grant{AccessToken: "a", AccountID: "acct", Extra: map[string]string{"region": "eu", "x": "1"}}
	ng := lvKeepGrant(old, Grant{AccessToken: "b", Extra: map[string]string{"x": "2"}})
	if ng.AccountID != "acct" || ng.Extra["region"] != "eu" || ng.Extra["x"] != "2" || ng.AccessToken != "b" {
		t.Fatalf("keep grant %+v", ng)
	}
	if lvRateWait(0.0056) != 179*time.Second || lvRateWait(5) != time.Second || lvRateWait(0) != 0 {
		t.Fatalf("rate wait %v %v", lvRateWait(0.0056), lvRateWait(5))
	}
}

func TestLVStatusErrors(t *testing.T) {
	now := time.Date(2026, 12, 4, 6, 0, 0, 0, time.UTC)
	r := func(code int, hdr ...string) lvResponse {
		h := http.Header{}
		for i := 0; i+1 < len(hdr); i += 2 {
			h.Set(hdr[i], hdr[i+1])
		}
		return lvResponse{Status: code, Header: h}
	}
	if err := lvStatusError("x", r(200), now, 0, ""); err != nil {
		t.Fatal(err)
	}
	if d, ok := RetryAfterOf(lvStatusError("x", r(429, "Retry-After", "7"), now, 0, "")); !ok || d != 7*time.Second {
		t.Fatalf("429: %v %v", d, ok)
	}
	if d, ok := RetryAfterOf(lvStatusError("x", r(429), now, 42*time.Second, "")); !ok || d != 42*time.Second {
		t.Fatalf("429 fallback: %v", d)
	}
	if !errors.Is(lvStatusError("x", r(401), now, 0, ""), ErrUnauthorized) {
		t.Fatal("401")
	}
	if err := lvStatusError("x", r(403), now, 0, "role"); !apperr.HasCode(err, "channel_forbidden") {
		t.Fatalf("403: %v", err)
	}
	if !apperr.IsNotFound(lvStatusError("x", r(404), now, 0, "")) {
		t.Fatal("404")
	}
	if err := lvStatusError("x", r(502), now, 0, ""); !IsRetryable(err) || !errors.Is(err, ikit.ErrUnavailable) {
		t.Fatalf("502: %v", err)
	}
	err := lvStatusError("x", r(400), now, 0, "bad\x00 thing "+strings.Repeat("y", 500))
	if !apperr.HasCode(err, "channel_rejected") || len(apperr.From(err).Message) > 300 || strings.Contains(apperr.From(err).Message, "\x00") {
		t.Fatalf("400: %v", err)
	}
}

// TestLVAdaptersRegistered: the four live adapters register themselves, declare exactly their profile's
// capabilities and refuse to run without credentials.
func TestLVAdaptersRegistered(t *testing.T) {
	for _, pl := range []string{PlatformAmazon, PlatformWhop, PlatformGoogleMerchant, PlatformAliExpress} {
		a, ok := Lookup(pl)
		if !ok || a.Provider == nil || a.Authorizer == nil {
			t.Fatalf("%s not registered", pl)
		}
		if _, err := a.Provider(Config{}); !apperr.HasCode(err, "integration_not_configured") {
			t.Errorf("%s provider without credentials: %v", pl, err)
		}
		if _, err := a.Authorizer(Config{}); !apperr.HasCode(err, "integration_not_configured") {
			t.Errorf("%s authorizer without app credentials: %v", pl, err)
		}
	}
	if a, _ := Lookup(PlatformAmazon); a.Verifier != nil {
		t.Error("amazon delivers notifications by SQS/EventBridge: no HTTPS verifier")
	}
	if a, _ := Lookup(PlatformWhop); a.Verifier == nil {
		t.Error("whop has signed webhooks")
	}
}

// Per-connection platform settings (Config.Settings) win over what the grant recorded at connect time: Amazon
// region and marketplaces, AliExpress ship-to and currency (Google: TestGoogleSettingsAndCategory).
func TestLVPlatformSettingsWin(t *testing.T) {
	amz, err := newAmazon(Config{Grant: Grant{AccessToken: "Atza|x", AccountID: "A3SELLERTEST",
		Extra: map[string]string{"region": "eu", "marketplace_ids": "A1F83G8C2ARO7P"}},
		Settings: map[string]string{"region": "na", "marketplace_ids": "ATVPDKIKX0DER, A2EUQ1WTGCTBG2"}})
	lvMustNoErr(t, err)
	if p := amz.(*amzProvider); len(p.marketplaces) != 2 || p.marketplaces[0] != "ATVPDKIKX0DER" || p.primary.ID != "ATVPDKIKX0DER" ||
		!strings.Contains(p.endpoint, "sellingpartnerapi-na") {
		t.Fatalf("amazon %+v %s", p.marketplaces, p.endpoint)
	}
	if _, err := newAmazon(Config{Grant: Grant{AccessToken: "Atza|x", AccountID: "A3SELLERTEST", Extra: map[string]string{"marketplace_ids": "A1F83G8C2ARO7P"}},
		Settings: map[string]string{"region": "moon"}}); err == nil {
		t.Fatal("unknown region accepted")
	}
	c := newAliClient(Config{Grant: Grant{Extra: map[string]string{"ship_to": "PK", "currency": "EUR"}}, Region: "LK",
		Settings: map[string]string{"ship_to": "bd", "currency": "usd"}})
	if c.shipTo != "BD" || c.curr != "USD" {
		t.Fatalf("aliexpress %s %s", c.shipTo, c.curr)
	}
	c = newAliClient(Config{Region: "lk"})
	if c.shipTo != "LK" || c.curr != aliCurrency {
		t.Fatalf("aliexpress region fallback %s %s", c.shipTo, c.curr)
	}
}

// TestLVNotConfiguredNamesEnvVariables: an adapter built without Owletly's app tells the operator which
// OWLETLY_<PLATFORM>_* variables of the server environment are missing (D-1676), never the removed sealing action.
func TestLVNotConfiguredNamesEnvVariables(t *testing.T) {
	cases := map[string]struct {
		build func(Config) (Authorizer, error)
		want  []string
	}{
		PlatformAmazon:         {newAmazonAuth, []string{"OWLETLY_AMAZON_CLIENT_ID", "OWLETLY_AMAZON_CLIENT_SECRET"}},
		PlatformWhop:           {newWhopAuth, []string{"OWLETLY_WHOP_CLIENT_ID"}},
		PlatformGoogleMerchant: {newGoogleAuth, []string{"OWLETLY_GOOGLE_CLIENT_ID", "OWLETLY_GOOGLE_CLIENT_SECRET"}},
		PlatformAliExpress:     {newAliExpressAuth, []string{"OWLETLY_ALIEXPRESS_APP_KEY", "OWLETLY_ALIEXPRESS_APP_SECRET"}},
		PlatformMetaCatalog:    {newMetaCatalogAuth, []string{"OWLETLY_META_APP_ID", "OWLETLY_META_APP_SECRET"}},
	}
	for platform, tc := range cases {
		_, err := tc.build(Config{})
		if !apperr.HasCode(err, "integration_not_configured") {
			t.Errorf("%s: err = %v, want not_configured", platform, err)
			continue
		}
		for _, v := range tc.want {
			if !strings.Contains(err.Error(), v) {
				t.Errorf("%s: %v does not name %s", platform, err, v)
			}
		}
		if strings.Contains(err.Error(), "set_app_credentials") {
			t.Errorf("%s: %v names the removed ops action", platform, err)
		}
	}
}
