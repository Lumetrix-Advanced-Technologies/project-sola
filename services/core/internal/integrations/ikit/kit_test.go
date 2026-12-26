package ikit

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// The adapter kit (http.go) and the simulator kit (sim.go, statefile.go); every adapter's use of them is pinned by
// the wire golden tests (integrations/wire_test.go, commerce/wire_record_test.go).

func TestNewRequest(t *testing.T) {
	ctx := context.Background()
	req, err := NewRequest(ctx, Request{Method: "POST", URL: "https://example.test/x", JSON: map[string]int{"a": 1}, Accept: JSONType,
		Header: map[string]string{"x-api-key": "k"}})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(req.Body)
	if string(b) != `{"a":1}` || req.ContentLength != 7 || req.Header.Get("Content-Type") != JSONType || req.Header.Get("Accept") != JSONType ||
		req.Header["X-Api-Key"][0] != "k" {
		t.Fatalf("json: %s %v", b, req.Header)
	}
	req, err = NewRequest(ctx, Request{Method: "GET", URL: "https://example.test/x"})
	if err != nil || req.Body != nil || len(req.Header) != 0 {
		t.Fatalf("no body: %v %v %v", err, req.Body, req.Header)
	}
	// an empty form is still a form body (Stripe's POSTs), and a header overrides what the body set
	req, _ = NewRequest(ctx, Request{Method: "POST", URL: "https://example.test/x", Form: url.Values{},
		Header: map[string]string{"Content-Type": FormType + ";charset=utf-8"}})
	if req.Header.Get("Content-Type") != FormType+";charset=utf-8" || req.ContentLength != 0 {
		t.Fatalf("form: %v %d", req.Header, req.ContentLength)
	}
	req, _ = NewRequest(ctx, Request{Method: "POST", URL: "https://example.test/x", Form: url.Values{"b": {"2"}, "a": {"1 x"}}})
	if b, _ := io.ReadAll(req.Body); string(b) != "a=1+x&b=2" || req.Header.Get("Content-Type") != FormType {
		t.Fatalf("form: %s", b)
	}
	req, _ = NewRequest(ctx, Request{Method: "PUT", URL: "https://example.test/x", Body: []byte("<x/>"), ContentType: "text/xml"})
	if b, _ := io.ReadAll(req.Body); string(b) != "<x/>" || req.Header.Get("Content-Type") != "text/xml" {
		t.Fatalf("raw: %s", b)
	}
	if _, err := NewRequest(ctx, Request{Method: "POST", URL: "https://example.test/x", JSON: func() {}}); err == nil {
		t.Fatal("a value JSON cannot encode was sent")
	}
	if _, err := NewRequest(ctx, Request{Method: "GET", URL: "http://bad host/"}); err == nil {
		t.Fatal("a malformed URL was built")
	}
}

func TestDo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Echo", r.Header.Get("Accept"))
		w.WriteHeader(http.StatusTeapot)
		_, _ = w.Write([]byte("0123456789"))
	}))
	defer srv.Close()
	req, _ := NewRequest(context.Background(), Request{Method: "GET", URL: srv.URL, Accept: JSONType})
	r, err := Do(srv.Client(), req, 4)
	if err != nil || r.Status != http.StatusTeapot || string(r.Body) != "0123" || r.Header.Get("X-Echo") != JSONType || r.ReadErr != nil {
		t.Fatalf("do: %v %+v", err, r)
	}
	req, _ = NewRequest(context.Background(), Request{Method: "GET", URL: "http://127.0.0.1:1/secret?token=t0k"})
	_, err = Do(nil, req, 1)
	if err == nil || !strings.Contains(err.Error(), "t0k") {
		t.Fatalf("the transport error is the client's own: %v", err)
	}
	if red := RedactURL(err); strings.Contains(red.Error(), "t0k") || !strings.HasPrefix(red.Error(), "Get request failed: ") {
		t.Fatalf("redacted: %v", red)
	}
	if other := errors.New("x"); RedactURL(other) != other {
		t.Fatal("not a url.Error: unchanged")
	}
}

func TestOutage(t *testing.T) {
	for st, want := range map[int]string{500: "unavailable", 503: "unavailable", 429: "unavailable", 401: "integration_not_configured",
		403: "integration_not_configured", 404: "", 400: "", 200: ""} {
		err := Outage("pathao", "courier.pathao", st)
		switch {
		case want == "" && err != nil, want == "unavailable" && !errors.Is(err, ErrUnavailable),
			want == "integration_not_configured" && !apperr.HasCode(err, want):
			t.Errorf("%d: %v", st, err)
		}
	}
	if err := Outage("p", "kind.p", 401); !strings.Contains(err.Error(), "kind.p is not configured: credentials rejected (HTTP 401)") {
		t.Fatalf("names the integration: %v", err)
	}
}

func TestBasicAuth(t *testing.T) {
	req, _ := http.NewRequest("GET", "https://example.test/", nil)
	req.SetBasicAuth("AC123", "tok:en")
	if got := BasicAuth("AC123", "tok:en"); got != req.Header.Get("Authorization") {
		t.Fatalf("BasicAuth %q, SetBasicAuth %q", got, req.Header.Get("Authorization"))
	}
}

func TestBaseOr(t *testing.T) {
	for _, tc := range []struct {
		cred, override, want string
	}{
		{"", "", "https://default.test"},
		{"", "http://127.0.0.1:9/sandbox/", "http://127.0.0.1:9/sandbox"},                   // the Config's override, no trailing slash
		{" https://operator.test/api/ ", "http://127.0.0.1:9", "https://operator.test/api"}, // the credential wins, trimmed
		{"   ", "http://127.0.0.1:9", "http://127.0.0.1:9"},                                 // a blank credential is unset
	} {
		c := Config{Credentials: map[string]string{"base_url": tc.cred}, BaseURL: tc.override}
		if got := c.BaseOr("https://default.test"); got != tc.want {
			t.Errorf("BaseOr(cred %q, override %q) = %q, want %q", tc.cred, tc.override, got, tc.want)
		}
	}
}

func TestTakaMinor(t *testing.T) {
	for _, tc := range []struct {
		in   any
		want int64
	}{
		{120.0, 12000}, {1380.5, 138050}, {0.29, 29}, // a JSON number (0.29*100 is 28.999…: rounded, not truncated)
		{"120.00", 12000}, {" 75.5 ", 7550}, {"1e2", 10000}, // a decimal string, trimmed
		{json.Number("99.99"), 9999}, {json.Number("x"), 0},
		{"", 0}, {"৳120", 0}, {"abc", 0}, {nil, 0}, {int64(120), 0}, {true, 0}, // neither: 0
	} {
		if got := TakaMinor(tc.in); got != tc.want {
			t.Errorf("TakaMinor(%#v) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestAsSimulatorAndParseSigned(t *testing.T) {
	type sim struct{ n int }
	s := &sim{n: 1}
	if got, err := AsSimulator[*sim]("courier", s); err != nil || got != s {
		t.Fatal(err)
	}
	if got, err := AsSimulator[*sim]("courier", 42); err == nil || got != nil || err.Error() != "courier: provider is not a simulator" {
		t.Fatalf("%v %v", got, err)
	}
	body, h := SignedJSON("s3cret", map[string]string{"id": "c1"})
	var v struct{ ID string }
	if signed, err := ParseSigned("s3cret", body, h, &v); err != nil || !signed || v.ID != "c1" {
		t.Fatalf("%v %v %+v", signed, err, v)
	}
	if _, err := ParseSigned("other", body, h, &v); apperr.From(err).Status() != http.StatusUnauthorized {
		t.Fatalf("forged: %v", err)
	}
	if signed, err := ParseSigned("", []byte("{"), nil, &v); signed || !apperr.HasCode(err, "invalid_payload") {
		t.Fatalf("unsigned, unreadable: %v %v", signed, err)
	}
}

func TestStateLockFollowsAPurge(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sim", "x.lock")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	var warned []string
	l, err := OpenStateLock(path, func(what string, err error) { warned = append(warned, what) })
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if l.Acquire() || !l.Is(path) {
		t.Fatal("first hold: not replaced")
	}
	if l.Acquire() {
		t.Fatal("held already: nothing to do")
	}
	l.Release()
	l.Release() // not held: nothing
	if err := os.RemoveAll(filepath.Dir(path)); err != nil {
		t.Fatal(err)
	}
	if !l.Acquire() || !l.Is(path) {
		t.Fatal("after a purge the lock at the path is held")
	}
	l.Release()
	var none *StateLock
	if none.Acquire() {
		t.Fatal("nil lock")
	}
	none.Release()
	none.Close()
	if len(warned) != 0 {
		t.Fatalf("warned: %v", warned)
	}
}
