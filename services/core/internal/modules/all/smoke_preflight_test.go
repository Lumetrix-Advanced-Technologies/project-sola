package all

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/patihash/owletly/core/internal/platform/app"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// smokePreflight is the browser preflight the deploy smoke tests send to the API (deploy/prod/smoke.sh, and
// deploy/web/stack/web.sh on a web server of its own; ADR-0034): `curl -X OPTIONS -H "Origin: …" -H
// 'Access-Control-Request-Method: M' -H 'Access-Control-Request-Headers: H' "$api…/path"`.
var smokePreflight = regexp.MustCompile(`-X OPTIONS -H "Origin: \$\d" -H 'Access-Control-Request-Method: ([A-Z]+)' -H 'Access-Control-Request-Headers: ([a-z-]+)' "\$[a-z_]+(/[^"]+)"`)

// The smoke tests pass a web app's origin only when core's real router answers that exact preflight with a 2xx and
// the origin in Access-Control-Allow-Origin. Until now only fake curls answered it (review of batch T5): this sends
// the scripts' own request, read from them, through app.NewHandler with the CORS list compose derives by default, so a
// renamed route, a changed method or header, or CORS moved behind routing fails here rather than on the day of a split.
func TestSmokePreflightMatchesCoreCORS(t *testing.T) {
	type req struct{ method, headers, path string }
	var want *req
	for _, script := range []string{"deploy/prod/smoke.sh", "deploy/web/stack/web.sh"} {
		src, err := os.ReadFile(filepath.Join(repoRoot, script))
		must.NoErr(t, err)
		ms := smokePreflight.FindAllStringSubmatch(string(src), -1)
		if len(ms) != 1 {
			t.Fatalf("%s: want one preflight request of the form %s, found %d", script, smokePreflight, len(ms))
		}
		got := req{ms[0][1], ms[0][2], ms[0][3]}
		if want == nil {
			want = &got
		} else if got != *want {
			t.Fatalf("%s sends %+v, deploy/prod/smoke.sh %+v: the two smoke tests must ask the API the same", script, got, *want)
		}
	}

	reg, err := module.NewRegistry(Modules()...)
	must.NoErr(t, err)
	pool, err := pgxpool.New(context.Background(), "postgres://nobody@127.0.0.1:1/none?sslmode=disable&connect_timeout=1")
	must.NoErr(t, err)
	t.Cleanup(pool.Close)
	cfg := config.Default()
	cfg.Env, cfg.DatabaseURL = config.EnvTest, "postgres://smoke"
	// compose's defaults (deploy/prod/compose.yml): the console, the checkout and ops; credentials for the console only
	cfg.CORSOrigins = []string{"https://app.owletly.com", "https://pay.owletly.com", "https://ops.owletly.com"}
	cfg.CORSCredentialOrigins = []string{"https://app.owletly.com"}
	log := slog.New(slog.DiscardHandler)
	d, err := app.BuildDeps(app.DepsOptions{Config: cfg, DB: db.Wrap(pool, "owletly_app", log), Registry: reg, Log: log})
	must.NoErr(t, err)
	must.NoErr(t, app.InitModules(context.Background(), d))
	h := app.NewHandler(d, nil)

	// the path is a real route for the method asked about, not only something CORS answers before routing
	routed := false
	must.NoErr(t, chi.Walk(h.(chi.Routes), func(method, path string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		routed = routed || (method == want.method && path == want.path)
		return nil
	}))
	if !routed {
		t.Fatalf("the smoke tests' preflight asks about %s %s, which core does not route", want.method, want.path)
	}

	ask := func(origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodOptions, want.path, nil)
		r.Header.Set("Origin", origin)
		r.Header.Set("Access-Control-Request-Method", want.method)
		r.Header.Set("Access-Control-Request-Headers", want.headers)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	for _, origin := range cfg.CORSOrigins {
		rec := ask(origin)
		if rec.Code < 200 || rec.Code > 299 || rec.Header().Get("Access-Control-Allow-Origin") != origin {
			t.Errorf("preflight from %s: %d, Access-Control-Allow-Origin %q; the smoke tests would fail a correct deployment",
				origin, rec.Code, rec.Header().Get("Access-Control-Allow-Origin"))
		}
	}
	// an origin not in the list is what the smoke tests must catch
	if rec := ask("https://evil.example"); rec.Header().Get("Access-Control-Allow-Origin") == "https://evil.example" {
		t.Errorf("an unlisted origin was allowed (%d): the smoke tests' check would pass a misconfigured API", rec.Code)
	}
}
