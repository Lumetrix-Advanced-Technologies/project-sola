package commerce

import (
	"bytes"
	"flag"
	"fmt"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
)

// The commerce adapters' wire golden files (compaction R2, kb/architecture/compaction.md §14): every request the
// contract tests' fake platforms receive is written, as received (method, path and query, headers, body), to
// testdata/wire/<test>.txt, and must equal it byte for byte. The contract tests assert what each adapter does with
// the answers; these files pin every byte it sends, so a refactor of an adapter's transport that changes one header
// or one body byte fails here. Regenerate only on purpose:
//
//	cd services/core && go test ./internal/integrations/commerce -update-wire

var updateWire = flag.Bool("update-wire", false, "rewrite testdata/wire/*.txt from the requests the tests send")

// wireRecorders are the transcripts by test (a test's servers share one).
var wireRecorders sync.Map

type wireRec struct {
	mu      sync.Mutex
	entries []string
	servers []string // the servers' URLs (masked as <server N>)
	masks   []*regexp.Regexp
}

// wireServer is httptest.NewServer recording every request into t's wire transcript.
func wireServer(t *testing.T, h http.Handler) *httptest.Server {
	t.Helper()
	v, loaded := wireRecorders.LoadOrStore(t.Name(), &wireRec{})
	rec := v.(*wireRec)
	if !loaded {
		t.Cleanup(func() { wireRecorders.Delete(t.Name()); rec.golden(t) })
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		var b strings.Builder
		fmt.Fprintf(&b, "> %s %s\n", r.Method, r.URL.RequestURI())
		keys := make([]string, 0, len(r.Header))
		for k := range r.Header {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, ">   %s: %s\n", k, strings.Join(r.Header[k], " | "))
		}
		if len(body) > 0 {
			fmt.Fprintf(&b, ">   [%d bytes] %s\n", len(body), body)
		}
		rec.mu.Lock()
		rec.entries = append(rec.entries, b.String())
		rec.mu.Unlock()
		h.ServeHTTP(w, r)
	}))
	rec.mu.Lock()
	rec.servers = append(rec.servers, srv.URL)
	rec.mu.Unlock()
	return srv
}

// wireVolatile are the parts of a request that differ from run to run (masked): random idempotency keys, PKCE
// verifiers and webhook secrets.
var wireVolatile = []*regexp.Regexp{regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}`),
	regexp.MustCompile(`code_verifier=[A-Za-z0-9_-]+`), regexp.MustCompile(`"secret":"[^"]*"`)}

// wireMask masks re in t's transcript too (a test on the real clock: its timestamps and the signatures over them).
func wireMask(t *testing.T, re string) {
	v, _ := wireRecorders.LoadOrStore(t.Name(), &wireRec{})
	rec := v.(*wireRec)
	rec.mu.Lock()
	rec.masks = append(rec.masks, regexp.MustCompile(re))
	rec.mu.Unlock()
}

func (rec *wireRec) golden(t *testing.T) {
	if t.Failed() || t.Skipped() {
		return
	}
	rec.mu.Lock()
	entries := append([]string(nil), rec.entries...)
	servers := rec.servers
	masks := rec.masks
	rec.mu.Unlock()
	sort.Strings(entries) // requests sent concurrently arrive in any order
	got := strings.Join(entries, "")
	for i, u := range servers {
		got = strings.ReplaceAll(got, u, fmt.Sprintf("<server %d>", i+1))
		got = strings.ReplaceAll(got, strings.TrimPrefix(u, "http://"), fmt.Sprintf("<server %d host>", i+1))
		got = strings.ReplaceAll(got, strings.ReplaceAll(strings.TrimPrefix(u, "http://"), ":", "%3A"), fmt.Sprintf("<server %d host>", i+1))
	}
	for _, re := range append(append([]*regexp.Regexp(nil), wireVolatile...), masks...) {
		got = re.ReplaceAllString(got, "<masked>")
	}
	got = "# " + t.Name() + ": every request the test's fake platforms received, sorted (wire_record_test.go; regenerate with\n" +
		"# go test ./internal/integrations/commerce -update-wire)\n" + got
	path := filepath.Join("testdata", "wire", strings.ReplaceAll(t.Name(), "/", "__")+".txt")
	if *updateWire {
		must.NoErr(t, os.MkdirAll(filepath.Dir(path), 0o755))
		must.NoErr(t, os.WriteFile(path, []byte(got), 0o644))
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Errorf("%s: %v (run with -update-wire to create it)", path, err)
		return
	}
	if !bytes.Equal(want, []byte(got)) {
		wl, gl := strings.Split(string(want), "\n"), strings.Split(got, "\n")
		var b strings.Builder
		for i, shown := 0, 0; i < max(len(wl), len(gl)) && shown < 10; i++ {
			var a, c string
			if i < len(wl) {
				a = wl[i]
			}
			if i < len(gl) {
				c = gl[i]
			}
			if a != c {
				fmt.Fprintf(&b, "line %d\n  - %s\n  + %s\n", i+1, a, c)
				shown++
			}
		}
		t.Errorf("%s: the requests the adapter sends changed:\n%s", path, b.String())
	}
}
