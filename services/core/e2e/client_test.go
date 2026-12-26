package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------------------------------------
// HTTP client and recorded exchanges
// ---------------------------------------------------------------------------------------------------------

var httpClient = &http.Client{
	Timeout: 60 * time.Second,
	// Never follow redirects: wallet callbacks answer 302 and the suite asserts on Location.
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Transport: &http.Transport{
		DialContext:         (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		MaxIdleConnsPerHost: 64,
	},
}

// Client is one caller identity (a bearer token, or none for public routes).
type Client struct {
	env   *Env
	Name  string
	Token string
}

// As returns a client calling with another bearer token (API keys, other tenants).
func (e *Env) As(name, token string) *Client { return &Client{env: e, Name: name, Token: token} }

// Opt modifies a request.
type Opt func(*http.Request)

// Idem sets the Idempotency-Key header.
func Idem(key string) Opt { return func(r *http.Request) { r.Header.Set("Idempotency-Key", key) } }

// Header sets a request header.
func Header(k, v string) Opt { return func(r *http.Request) { r.Header.Set(k, v) } }

// Res is a recorded HTTP exchange.
type Res struct {
	Client    string
	Method    string
	URL       string
	ReqHeader http.Header
	ReqBody   []byte
	Status    int
	Header    http.Header
	Body      []byte
	Err       error
	Took      time.Duration
	J         J
}

func (c *Client) call(method, path string, body any, opts []Opt) *Res {
	var raw []byte
	switch b := body.(type) {
	case nil:
	case []byte:
		raw = b
	case string:
		raw = []byte(b)
	default:
		var err error
		if raw, err = json.Marshal(b); err != nil {
			return &Res{Client: c.Name, Method: method, URL: path, Err: err}
		}
	}
	u := path
	if !strings.HasPrefix(path, "http://") && !strings.HasPrefix(path, "https://") {
		u = c.env.Cfg.BaseURL + path
	}
	var rd io.Reader
	if raw != nil {
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, u, rd)
	if err != nil {
		return &Res{Client: c.Name, Method: method, URL: u, Err: err}
	}
	if raw != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "owletly-e2e/"+c.env.RunID)
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	for _, o := range opts {
		o(req)
	}
	res := &Res{Client: c.Name, Method: method, URL: u, ReqHeader: req.Header.Clone(), ReqBody: raw}
	start := time.Now()
	resp, err := httpClient.Do(req)
	res.Took = time.Since(start)
	if err != nil {
		res.Err = err
		return res
	}
	defer resp.Body.Close()
	res.Status, res.Header = resp.StatusCode, resp.Header
	res.Body, res.Err = io.ReadAll(resp.Body)
	res.J = parseJ(res.Body)
	return res
}

// Do performs a request and returns the exchange whatever the status (assert with Expect).
func (c *Client) Do(t *testing.T, method, path string, body any, opts ...Opt) *Res {
	t.Helper()
	r := c.call(method, path, body, opts)
	recordTrail(t, r)
	return r
}

// Get, Post, Put, Patch and Delete are Do shortcuts.
func (c *Client) Get(t *testing.T, path string, opts ...Opt) *Res {
	t.Helper()
	return c.Do(t, http.MethodGet, path, nil, opts...)
}
func (c *Client) Post(t *testing.T, path string, body any, opts ...Opt) *Res {
	t.Helper()
	return c.Do(t, http.MethodPost, path, body, opts...)
}
func (c *Client) Put(t *testing.T, path string, body any, opts ...Opt) *Res {
	t.Helper()
	return c.Do(t, http.MethodPut, path, body, opts...)
}
func (c *Client) Patch(t *testing.T, path string, body any, opts ...Opt) *Res {
	t.Helper()
	return c.Do(t, http.MethodPatch, path, body, opts...)
}
func (c *Client) Delete(t *testing.T, path string, opts ...Opt) *Res {
	t.Helper()
	return c.Do(t, http.MethodDelete, path, nil, opts...)
}

// Expect fails the test (printing the exchange) unless the status is one of want.
func (r *Res) Expect(t *testing.T, want ...int) *Res {
	t.Helper()
	for _, w := range want {
		if r.Status == w && r.Err == nil {
			return r
		}
	}
	t.Fatalf("%s %s: want HTTP %v, got %d\n%s", r.Method, r.path(), want, r.Status, r.Dump())
	return r
}

// OK expects a 2xx answer.
func (r *Res) OK(t *testing.T) *Res {
	t.Helper()
	if r.Err != nil || r.Status < 200 || r.Status > 299 {
		t.Fatalf("%s %s: want 2xx, got %d\n%s", r.Method, r.path(), r.Status, r.Dump())
	}
	return r
}

// Problem expects an RFC 9457 problem with this status and code.
func (r *Res) Problem(t *testing.T, status int, code string) *Res {
	t.Helper()
	r.Expect(t, status)
	if got := r.J.Get("code").Str(); got != code {
		t.Fatalf("%s %s: want problem code %q, got %q\n%s", r.Method, r.path(), code, got, r.Dump())
	}
	// every problem a user can see is typed in the Owletly namespace (D-664)
	if typ := r.J.Get("type").Str(); typ != "urn:owletly:problem:"+code {
		t.Errorf("%s %s: problem type %q, want urn:owletly:problem:%s\n%s", r.Method, r.path(), typ, code, r.Dump())
	}
	return r
}

func (r *Res) path() string {
	if u, err := url.Parse(r.URL); err == nil {
		return u.RequestURI()
	}
	return r.URL
}

const dumpLimit = 6000

func clip(b []byte) string {
	s := string(b)
	if len(s) > dumpLimit {
		s = s[:dumpLimit] + fmt.Sprintf("… (%d bytes total)", len(b))
	}
	return s
}

// Dump renders the exchange for a failure message.
func (r *Res) Dump() string {
	if r == nil {
		return "  (no exchange)"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "  ── request (%s) ──\n  %s %s\n", r.Client, r.Method, r.URL)
	for _, k := range []string{"Idempotency-Key", "X-Owletly-Signature"} {
		if v := r.ReqHeader.Get(k); v != "" {
			fmt.Fprintf(&b, "  %s: %s\n", k, v)
		}
	}
	if len(r.ReqBody) > 0 {
		fmt.Fprintf(&b, "  %s\n", clip(r.ReqBody))
	}
	if r.Err != nil {
		fmt.Fprintf(&b, "  ── transport error ──\n  %v\n", r.Err)
		return b.String()
	}
	fmt.Fprintf(&b, "  ── response %d (%s) ──\n", r.Status, r.Took.Round(time.Millisecond))
	var keys []string
	for k := range r.Header {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		switch k {
		case "Date", "Content-Length", "Vary":
			continue
		}
		fmt.Fprintf(&b, "  %s: %s\n", k, strings.Join(r.Header[k], ", "))
	}
	fmt.Fprintf(&b, "  %s\n", clip(r.Body))
	return b.String()
}

// Short renders the exchange on one line (method, path, status, clipped body).
func (r *Res) Short() string {
	if r.Err != nil {
		return fmt.Sprintf("%s %s → error %v", r.Method, r.path(), r.Err)
	}
	body := strings.Join(strings.Fields(string(r.Body)), " ")
	if len(body) > 300 {
		body = body[:300] + "…"
	}
	return fmt.Sprintf("[%s] %s %s → %d %s", r.Client, r.Method, r.path(), r.Status, body)
}

// trail keeps the last exchanges of every test; they are printed when the test fails, so a failure shows the
// requests that led to it, not only the last one.
var (
	trailMu sync.Mutex
	trails  = map[*testing.T][]*Res{}
)

const trailKeep = 12

func recordTrail(t *testing.T, r *Res) {
	trailMu.Lock()
	defer trailMu.Unlock()
	tr, ok := trails[t]
	if !ok {
		t.Cleanup(func() {
			trailMu.Lock()
			tr := trails[t]
			delete(trails, t)
			trailMu.Unlock()
			if t.Failed() && len(tr) > 1 {
				var b strings.Builder
				fmt.Fprintf(&b, "last %d exchanges of %s (oldest first):\n", len(tr), t.Name())
				for _, x := range tr {
					fmt.Fprintf(&b, "  %s\n", x.Short())
				}
				t.Log(b.String())
			}
		})
	}
	tr = append(tr, r)
	if len(tr) > trailKeep {
		tr = tr[len(tr)-trailKeep:]
	}
	trails[t] = tr
}

// ---------------------------------------------------------------------------------------------------------
// Assertions and polling
// ---------------------------------------------------------------------------------------------------------

// Check fails the test with the exchange when cond is false.
func Check(t *testing.T, r *Res, cond bool, format string, args ...any) {
	t.Helper()
	if !cond {
		t.Fatalf("%s\n%s", fmt.Sprintf(format, args...), r.Dump())
	}
}

// Eq fails with the exchange when got != want.
func Eq[T comparable](t *testing.T, r *Res, what string, got, want T) {
	t.Helper()
	if got != want {
		t.Fatalf("%s: got %v, want %v\n%s", what, got, want, r.Dump())
	}
}

// Soft records a failure (with the exchange) but lets the scenario continue — for checks later steps do not
// depend on, so one run reports every broken expectation of a flow instead of stopping at the first.
func Soft(t *testing.T, r *Res, cond bool, format string, args ...any) {
	t.Helper()
	if !cond {
		t.Errorf("%s\n%s", fmt.Sprintf(format, args...), r.Dump())
	}
}

// SoftEq is Eq that lets the scenario continue.
func SoftEq[T comparable](t *testing.T, r *Res, what string, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("%s: got %v, want %v\n%s", what, got, want, r.Dump())
	}
}

// Eventually polls fn (every 250 ms) until it reports done or the timeout passes; on timeout the last exchange
// is printed. Asynchronous effects (events, consumers, jobs) are always awaited this way, never with sleeps.
func (e *Env) Eventually(t *testing.T, what string, fn func() (*Res, bool)) *Res {
	t.Helper()
	return e.EventuallyWithin(t, e.Cfg.Timeout, what, fn)
}

// EventuallyWithin is Eventually with an explicit timeout.
func (e *Env) EventuallyWithin(t *testing.T, timeout time.Duration, what string, fn func() (*Res, bool)) *Res {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last *Res
	for {
		r, ok := fn()
		if r != nil {
			last = r
		}
		if ok {
			return last
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for: %s\nlast exchange:\n%s", timeout, what, last.Dump())
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// ---------------------------------------------------------------------------------------------------------
// JSON access
// ---------------------------------------------------------------------------------------------------------

// J is a read-only view of decoded JSON with dotted-path access ("data.0.id", "lines[1].qty").
type J struct{ v any }

func parseJ(b []byte) J {
	if len(bytes.TrimSpace(b)) == 0 {
		return J{}
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return J{}
	}
	return J{v}
}

// Get walks a dotted path; missing keys yield an empty J.
func (j J) Get(path string) J {
	cur := j.v
	path = strings.ReplaceAll(strings.ReplaceAll(path, "[", "."), "]", "")
	for _, p := range strings.Split(path, ".") {
		if p == "" {
			continue
		}
		switch x := cur.(type) {
		case map[string]any:
			cur = x[p]
		case []any:
			i, err := strconv.Atoi(p)
			if err != nil || i < 0 || i >= len(x) {
				return J{}
			}
			cur = x[i]
		default:
			return J{}
		}
	}
	return J{cur}
}

// Exists reports whether the value is present and not null.
func (j J) Exists() bool { return j.v != nil }

// Str returns the value as a string (numbers and booleans are formatted).
func (j J) Str() string {
	switch x := j.v.(type) {
	case string:
		return x
	case json.Number:
		return x.String()
	case bool:
		return strconv.FormatBool(x)
	case nil:
		return ""
	}
	b, _ := json.Marshal(j.v)
	return string(b)
}

// Int returns the value as an int64 (numbers and numeric strings); 0 otherwise.
func (j J) Int() int64 {
	switch x := j.v.(type) {
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return n
		}
		f, _ := x.Float64()
		return int64(f)
	case string:
		n, _ := strconv.ParseInt(x, 10, 64)
		if n == 0 {
			if f, err := strconv.ParseFloat(x, 64); err == nil {
				return int64(f)
			}
		}
		return n
	}
	return 0
}

// Float returns the value as a float64.
func (j J) Float() float64 {
	switch x := j.v.(type) {
	case json.Number:
		f, _ := x.Float64()
		return f
	case string:
		f, _ := strconv.ParseFloat(x, 64)
		return f
	}
	return 0
}

// Bool returns the value as a bool.
func (j J) Bool() bool { b, _ := j.v.(bool); return b }

// Arr returns the elements of an array (nil otherwise).
func (j J) Arr() []J {
	x, _ := j.v.([]any)
	out := make([]J, len(x))
	for i, v := range x {
		out[i] = J{v}
	}
	return out
}

// Keys returns an object's keys (sorted).
func (j J) Keys() []string {
	x, _ := j.v.(map[string]any)
	out := make([]string, 0, len(x))
	for k := range x {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Raw returns the underlying value.
func (j J) Raw() any { return j.v }

func (j J) String() string {
	b, _ := json.Marshal(j.v)
	return string(b)
}

// Find returns the first array element for which pred holds.
func (j J) Find(pred func(J) bool) (J, bool) {
	for _, x := range j.Arr() {
		if pred(x) {
			return x, true
		}
	}
	return J{}, false
}
