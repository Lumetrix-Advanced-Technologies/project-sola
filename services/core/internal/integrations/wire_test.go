package integrations

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/integrations/courier"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// The wire golden tests (compaction R2, kb/architecture/compaction.md §14): every live adapter is driven through its
// operations against a recording transport that answers with scripted responses, and the transcript — each request
// as the adapter built it (method, URL, headers, body) and what the operation returned (its value as JSON, or its
// error with the problem a caller would answer) — must equal testdata/wire/<name>.txt byte for byte. A refactor of an
// adapter's transport that changes one header, one body byte or one error fails here. Regenerate only on purpose:
//
//	cd services/core && go test ./internal/integrations -run TestWire -update-wire

var updateWire = flag.Bool("update-wire", false, "rewrite testdata/wire/*.txt from the current adapters")

// wireEpoch is the fixed clock of every wire scenario.
var wireEpoch = time.Date(2026, 12, 20, 9, 30, 0, 0, time.UTC)

type wireRoute struct {
	method, path string // path: a part of the request's URL path, or of its query when it holds "="; "" = any; method "" = any
	status       int
	body         string
	header       map[string]string
	err          error
	left         int  // answers left (0 = unlimited)
	cut          bool // the read fails after body (the connection dropped part way through the answer)
}

// wire records requests and answers them from its routes (the last matching route added wins).
type wire struct {
	t      *testing.T
	log    strings.Builder
	routes []*wireRoute
	masks  []*regexp.Regexp
	clk    *clock.Fixed // every adapter's clock (fixed at wireEpoch; scenarios advance it)
}

func newWire(t *testing.T) *wire {
	return &wire{t: t, clk: clock.NewFixed(wireEpoch), masks: []*regexp.Regexp{regexp.MustCompile(`wirerun[0-9]+`)}}
}

var wireRuns int

// run is a name unique to this run (masked in the transcript): process-wide token caches (bKash, Pathao) keyed by the
// base URL never answer a later run of the same scenario from an earlier one's token.
func (w *wire) run() string {
	wireRuns++
	return fmt.Sprintf("wirerun%d", wireRuns)
}

// on answers method requests whose path contains path with status and body, from now on.
func (w *wire) on(method, path string, status int, body string, hdr ...string) *wire {
	r := &wireRoute{method: method, path: path, status: status, body: body, header: map[string]string{}}
	for i := 0; i+1 < len(hdr); i += 2 {
		r.header[hdr[i]] = hdr[i+1]
	}
	w.routes = append(w.routes, r)
	return w
}

// once is on for the next matching request only. The last matching route wins, so a later on for the same path hides
// it: add the default answer first and the one-shot answers after it (golden fails on a one-shot answer left unused).
func (w *wire) once(method, path string, status int, body string, hdr ...string) *wire {
	w.on(method, path, status, body, hdr...)
	w.routes[len(w.routes)-1].left = 1
	return w
}

// broken makes the transport fail for method path (once).
func (w *wire) broken(method, path string) *wire {
	w.routes = append(w.routes, &wireRoute{method: method, path: path, err: errors.New("connection reset by peer"), left: 1})
	return w
}

// cutOff answers the next method path request with status and body, then fails the read of the rest.
func (w *wire) cutOff(method, path string, status int, body string) *wire {
	w.once(method, path, status, body)
	w.routes[len(w.routes)-1].cut = true
	return w
}

// mask replaces every match of re in the transcript (random ids, nonces, signatures over them).
func (w *wire) mask(re string) *wire {
	w.masks = append(w.masks, regexp.MustCompile(re))
	return w
}

func (w *wire) client() *http.Client { return &http.Client{Transport: w, Timeout: 5 * time.Second} }

// RoundTrip implements http.RoundTripper: the request goes to the transcript, the answer comes from the routes.
func (w *wire) RoundTrip(r *http.Request) (*http.Response, error) {
	fmt.Fprintf(&w.log, "> %s %s\n", r.Method, r.URL.String())
	keys := make([]string, 0, len(r.Header))
	for k := range r.Header {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(&w.log, ">   %s: %s\n", k, strings.Join(r.Header[k], " | "))
	}
	if r.Host != "" && r.Host != r.URL.Host {
		fmt.Fprintf(&w.log, ">   (host %s)\n", r.Host)
	}
	if r.Body != nil && r.Body != http.NoBody {
		b, _ := io.ReadAll(r.Body)
		_ = r.Body.Close()
		fmt.Fprintf(&w.log, ">   [%d bytes, length %d] %s\n", len(b), r.ContentLength, b)
	} else if r.ContentLength != 0 || r.Body == http.NoBody {
		fmt.Fprintf(&w.log, ">   [no body, length %d]\n", r.ContentLength)
	}
	for i := len(w.routes) - 1; i >= 0; i-- {
		rt := w.routes[i]
		if (rt.method != "" && rt.method != r.Method) || !(strings.Contains(r.URL.Path, rt.path) ||
			strings.Contains(rt.path, "=") && strings.Contains(r.URL.RawQuery, rt.path)) {
			continue
		}
		if rt.left > 0 {
			if rt.left--; rt.left == 0 {
				w.routes = append(w.routes[:i], w.routes[i+1:]...)
			}
		}
		if rt.err != nil {
			fmt.Fprintf(&w.log, "<   transport error: %v\n", rt.err)
			return nil, rt.err
		}
		shown, body := rt.body, io.Reader(strings.NewReader(rt.body))
		if len(shown) > 1024 { // a body past a read limit
			shown = fmt.Sprintf("[%d bytes] %s…", len(shown), shown[:64])
		}
		if rt.cut {
			shown, body = shown+" …(the connection drops)", io.MultiReader(body, iotest.ErrReader(io.ErrUnexpectedEOF))
		}
		fmt.Fprintf(&w.log, "< %d %s\n", rt.status, shown)
		h := http.Header{"Content-Type": {"application/json"}}
		for k, v := range rt.header {
			h.Set(k, v)
		}
		return &http.Response{StatusCode: rt.status, Header: h, Body: io.NopCloser(body), ContentLength: int64(len(rt.body)), Request: r}, nil
	}
	fmt.Fprintf(&w.log, "< 404 (no route)\n")
	return &http.Response{StatusCode: http.StatusNotFound, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
}

// step names the next operation in the transcript.
func (w *wire) step(name string) { fmt.Fprintf(&w.log, "\n## %s\n", name) }

// result writes what an operation returned.
func (w *wire) result(v any, err error) {
	if err != nil {
		w.error(err)
		return
	}
	b, jerr := json.Marshal(v)
	if jerr != nil {
		fmt.Fprintf(&w.log, "= (unencodable %T: %v)\n", v, jerr)
		return
	}
	fmt.Fprintf(&w.log, "= %s\n", b)
}

// error writes an error as a caller sees it: its text, the problem it answers with, and the retry classes.
func (w *wire) error(err error) {
	fmt.Fprintf(&w.log, "! %v\n", err)
	if ae, ok := apperr.As(err); ok {
		p := apperr.ToProblem(err, "")
		extra, _ := json.Marshal(p.Extra)
		fmt.Fprintf(&w.log, "!   problem %d %s %q meta %s\n", ae.Status(), p.Code, p.Detail, extra)
	}
	if errors.Is(err, ikit.ErrUnavailable) {
		fmt.Fprintf(&w.log, "!   unavailable (retryable)\n")
	}
	if courier.BookingUnknown(err) { // a booking it ends may have been made (BUG-1565)
		fmt.Fprintf(&w.log, "!   reached the courier: a booking's outcome is unknown\n")
	}
	if d, ok := commerce.RetryAfterOf(err); ok {
		fmt.Fprintf(&w.log, "!   rate limited, retry after %s\n", d)
	}
}

// do runs one named operation and writes its result.
func (w *wire) do(name string, f func() (any, error)) {
	w.step(name)
	v, err := f()
	w.result(v, err)
}

// golden compares the transcript with testdata/wire/<name>.txt (or rewrites it with -update-wire).
func (w *wire) golden(name string) {
	w.t.Helper()
	for _, u := range w.unused() { // a one-shot answer nobody asked for means a scenario tested something else
		w.t.Errorf("%s: %s", name, u)
	}
	got := w.log.String()
	for _, re := range w.masks {
		got = re.ReplaceAllString(got, "<masked>")
	}
	got = "# " + name + ": the requests the live adapter sends and what it returns (wire_test.go; regenerate with\n" +
		"# go test ./internal/integrations -run TestWire -update-wire)\n" + got
	path := filepath.Join("testdata", "wire", name+".txt")
	if *updateWire {
		must.NoErr(w.t, os.MkdirAll(filepath.Dir(path), 0o755))
		must.NoErr(w.t, os.WriteFile(path, []byte(got), 0o644))
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		w.t.Fatalf("%s: %v (run with -update-wire to create it)", path, err)
	}
	if !bytes.Equal(want, []byte(got)) {
		w.t.Errorf("%s: the adapter's wire behaviour changed:\n%s", path, wireDiff(string(want), got))
	}
}

// unused lists the one-shot answers (once, broken, cutOff) no request has taken.
func (w *wire) unused() []string {
	var out []string
	for _, rt := range w.routes {
		if rt.left > 0 {
			out = append(out, fmt.Sprintf("the one-shot answer for %s %s (status %d, transport error %v) was never used", rt.method, rt.path, rt.status, rt.err))
		}
	}
	return out
}

// wireDiff prints the first lines that differ, with the step they belong to.
func wireDiff(want, got string) string {
	wl, gl := strings.Split(want, "\n"), strings.Split(got, "\n")
	var b strings.Builder
	step, shown := "", 0
	for i := 0; i < max(len(wl), len(gl)) && shown < 12; i++ {
		var a, c string
		if i < len(wl) {
			a = wl[i]
		}
		if i < len(gl) {
			c = gl[i]
		}
		if strings.HasPrefix(c, "## ") {
			step = c
		}
		if a != c {
			fmt.Fprintf(&b, "%s (line %d)\n  - %s\n  + %s\n", step, i+1, a, c)
			shown++
		}
	}
	return b.String()
}

// cfg is an adapter Config on the recording transport and the fixed clock.
func (w *wire) cfg(name string, creds map[string]string) ikit.Config {
	return ikit.Config{Name: name, Credentials: creds, HTTP: w.client(), Clock: w.clk}
}

// TestWireOneShotOrder pins the harness rule golden enforces: a later on for the same path hides an earlier once
// (the last matching route wins), and the unused one-shot answer is reported instead of passing silently.
func TestWireOneShotOrder(t *testing.T) {
	get := func(w *wire) int {
		resp, err := w.client().Get("https://graph.test/v1/campaigns")
		must.NoErr(t, err)
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	hidden := newWire(t).once("GET", "/campaigns", 201, ``).on("GET", "/campaigns", 200, ``)
	if st := get(hidden); st != 200 || len(hidden.unused()) != 1 || !strings.Contains(hidden.unused()[0], "GET /campaigns (status 201") {
		t.Fatalf("once before on: status %d, unused %q", st, hidden.unused())
	}
	ordered := newWire(t).on("GET", "/campaigns", 200, ``).once("GET", "/campaigns", 201, ``).broken("GET", "/other")
	if st := get(ordered); st != 201 || len(ordered.unused()) != 1 || !strings.Contains(ordered.unused()[0], "connection reset by peer") {
		t.Fatalf("on before once: status %d, unused %q", st, ordered.unused())
	}
	if st := get(ordered); st != 200 {
		t.Fatalf("after the one-shot answer: status %d", st)
	}
}
