package httpx_test

import (
	"context"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/cache"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/testmod"
)

func TestAuthAndRBAC(t *testing.T) {
	env := testkit.New(t, testmod.New())
	if rec := env.Do(t, "GET", "/v1/testmod/items", "", nil); rec.Code != 401 || testkit.ProblemCode(rec) != "unauthorized" {
		t.Fatalf("no token: %d %s", rec.Code, rec.Body)
	}
	if rec := env.Do(t, "GET", "/v1/testmod/items", "garbage", nil); rec.Code != 401 {
		t.Fatalf("bad token: %d", rec.Code)
	}
	rec := env.Do(t, "GET", "/v1/testmod/items", env.Token(t, "viewer"), nil)
	testkit.Status(t, rec, 200)
	if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Fatalf("content-type %q", ct)
	}
	if rec.Header().Get(httpx.HeaderRequestID) == "" {
		t.Fatal("missing X-Request-ID")
	}
	rec = env.Do(t, "POST", "/v1/testmod/items", env.Token(t, "viewer"), map[string]any{"name": "x"})
	if rec.Code != 403 || testkit.ProblemCode(rec) != "permission_denied" {
		t.Fatalf("viewer write: %d %s", rec.Code, rec.Body)
	}
	if rec.Header().Get("Content-Type") != httpx.ContentTypeProblem {
		t.Fatalf("problem content-type %q", rec.Header().Get("Content-Type"))
	}
	testkit.Status(t, env.Do(t, "POST", "/v1/testmod/items", env.Token(t, "admin"), map[string]any{"name": "x"}), 201)
	// tenant-less token on a business module
	rec = env.Do(t, "GET", "/v1/testmod/items", env.TokenFor(t, [16]byte{}, ids.New(), "owner"), nil)
	if rec.Code != 403 || testkit.ProblemCode(rec) != "tenant_required" {
		t.Fatalf("no tenant: %d %s", rec.Code, rec.Body)
	}
	// strict JSON decoding
	rec = env.Do(t, "POST", "/v1/testmod/items", env.Token(t), `{"name":"x","bogus":1}`)
	if rec.Code != 400 {
		t.Fatalf("unknown field: %d %s", rec.Code, rec.Body)
	}
	// unknown route / method
	if rec := env.Do(t, "GET", "/v1/nope", env.Token(t), nil); rec.Code != 404 || testkit.ProblemCode(rec) != "route_not_found" {
		t.Fatalf("404: %d %s", rec.Code, rec.Body)
	}
	if rec := env.Do(t, "DELETE", "/v1/testmod/items", env.Token(t), nil); rec.Code != 405 {
		t.Fatalf("405: %d %s", rec.Code, rec.Body)
	}
}

func TestModuleGuard(t *testing.T) {
	ctx := context.Background()
	env := testkit.New(t, testmod.New())
	ten := env.Deps.Platform.Tenancy
	tok := env.Token(t)
	get := func() (int, string) {
		rec := env.Do(t, "GET", "/v1/testmod/items", tok, nil)
		return rec.Code, testkit.ProblemCode(rec)
	}
	if c, _ := get(); c != 200 {
		t.Fatalf("enabled: %d", c)
	}
	if err := ten.SetModuleEnabled(ctx, env.Tenant, testmod.ID, false, "test"); err != nil {
		t.Fatal(err)
	}
	if c, code := get(); c != 403 || code != "module_disabled" {
		t.Fatalf("disabled: %d %s", c, code)
	}
	if err := ten.SetModuleEnabled(ctx, env.Tenant, testmod.ID, true, "test"); err != nil {
		t.Fatal(err)
	}
	tid := env.Tenant
	if _, err := ten.Kill(ctx, testmod.ID, &tid, "incident", "test"); err != nil {
		t.Fatal(err)
	}
	if c, code := get(); c != 503 || code != "module_killed" {
		t.Fatalf("tenant kill: %d %s", c, code)
	}
	if _, err := ten.Revive(ctx, testmod.ID, &tid); err != nil {
		t.Fatal(err)
	}
	if _, err := ten.Kill(ctx, testmod.ID, nil, "global", "test"); err != nil {
		t.Fatal(err)
	}
	if c, code := get(); c != 503 || code != "module_killed" {
		t.Fatalf("global kill: %d %s", c, code)
	}
	// public routes are also stopped by a global kill switch
	if rec := env.Do(t, "GET", "/public/v1/testmod/ping", "", nil); rec.Code != 503 {
		t.Fatalf("public while killed: %d", rec.Code)
	}
	if _, err := ten.Revive(ctx, testmod.ID, nil); err != nil {
		t.Fatal(err)
	}
	if c, _ := get(); c != 200 {
		t.Fatalf("revived: %d", c)
	}
	testkit.Status(t, env.Do(t, "GET", "/public/v1/testmod/ping", "", nil), 200)
}

func TestIdempotencyKey(t *testing.T) {
	ctx := context.Background()
	mod := testmod.New()
	env := testkit.New(t, mod)
	uid := ids.New()
	tok := env.TokenFor(t, env.Tenant, uid)
	body := map[string]any{"name": "kurta", "price_minor": 1000}
	first := env.Do(t, "POST", "/v1/testmod/items", tok, body, "Idempotency-Key", "abc-1")
	testkit.Status(t, first, 201)
	second := env.Do(t, "POST", "/v1/testmod/items", tok, body, "Idempotency-Key", "abc-1")
	testkit.Status(t, second, 201)
	if second.Header().Get(httpx.HeaderReplayed) != "true" || second.Body.String() != first.Body.String() {
		t.Fatalf("not replayed: %v %s", second.Header(), second.Body)
	}
	items, _ := mod.ListItems(ctx, env.Tenant)
	if len(items) != 1 {
		t.Fatalf("items = %d, want 1 (no duplicate create)", len(items))
	}
	rec := env.Do(t, "POST", "/v1/testmod/items", tok, map[string]any{"name": "other"}, "Idempotency-Key", "abc-1")
	if rec.Code != 422 || testkit.ProblemCode(rec) != "idempotency_key_reused" {
		t.Fatalf("reused key: %d %s", rec.Code, rec.Body)
	}
	// keys are scoped per principal+tenant: another tenant may use the same key
	other := testkit.NewTenant(t, env.DB)
	testkit.Status(t, env.Do(t, "POST", "/v1/testmod/items", env.TokenFor(t, other, ids.New()), body, "Idempotency-Key", "abc-1"), 201)
	// validation failures (4xx) are stored and replayed too
	bad := env.Do(t, "POST", "/v1/testmod/items", tok, map[string]any{"name": ""}, "Idempotency-Key", "abc-2")
	again := env.Do(t, "POST", "/v1/testmod/items", tok, map[string]any{"name": ""}, "Idempotency-Key", "abc-2")
	if bad.Code != 400 || again.Code != 400 || again.Header().Get(httpx.HeaderReplayed) != "true" {
		t.Fatalf("4xx replay: %d %d %v", bad.Code, again.Code, again.Header())
	}
	// after 24h the key expires
	env.Clock.Advance(httpx.IdempotencyTTL + time.Second)
	tok = env.TokenFor(t, env.Tenant, uid) // same principal, fresh token
	testkit.Status(t, env.Do(t, "POST", "/v1/testmod/items", tok, body, "Idempotency-Key", "abc-1"), 201)
	items, _ = mod.ListItems(ctx, env.Tenant)
	if len(items) != 2 {
		t.Fatalf("items after expiry = %d, want 2", len(items))
	}
}

// Regression (E2E suite): a replayed response must keep the caching/privacy headers the handler set — public
// checkout submits answer with Cache-Control: no-store and carry an order status token.
func TestIdempotencyReplayKeepsHandlerHeaders(t *testing.T) {
	d := testkit.NewDB(t)
	runs := 0
	h := httpx.Idempotency(d, nil)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		runs++
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Pragma", "no-cache")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set(httpx.HeaderRequestID, "per-request")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"order_number":"SO-1"}`))
	}))
	do := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/public/v1/checkout/links/tok/submit", strings.NewReader(`{"a":1}`))
		req.Header.Set(httpx.HeaderIdempotencyKey, "replay-headers-1")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	first, second := do(), do()
	if runs != 1 || second.Code != http.StatusCreated || second.Header().Get(httpx.HeaderReplayed) != "true" ||
		second.Body.String() != first.Body.String() {
		t.Fatalf("not replayed: runs=%d %d %v %s", runs, second.Code, second.Header(), second.Body)
	}
	for _, k := range []string{"Cache-Control", "Pragma", "Referrer-Policy", "X-Content-Type-Options", "Content-Type"} {
		if got, want := second.Header().Get(k), first.Header().Get(k); got != want {
			t.Errorf("replayed %s = %q, want %q", k, got, want)
		}
	}
	if second.Header().Get(httpx.HeaderRequestID) != "" {
		t.Errorf("per-request header X-Request-ID must not be replayed: %v", second.Header())
	}
}

// Regression (2026-12-05 review): a response carrying a one-time secret (httpx.NoReplay) is never stored by the
// idempotency layer — its body sat in plaintext in platform.idempotency_keys for 24 h and was replayed — while a
// repeat with the same key still does not run twice.
func TestIdempotencyNeverStoresSecrets(t *testing.T) {
	d := testkit.NewDB(t)
	runs := 0
	h := httpx.Idempotency(d, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		runs++
		httpx.NoReplay(w, r)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"api_key":{"id":"k1"},"secret":"owletly_sk_supersecretvalue"}`))
	}))
	do := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/identity/api-keys", strings.NewReader(`{"name":"zap"}`))
		req.Header.Set(httpx.HeaderIdempotencyKey, "secret-1")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	first := do()
	if first.Code != http.StatusCreated || !strings.Contains(first.Body.String(), "owletly_sk_") || first.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("first answer %d %v %s", first.Code, first.Header(), first.Body)
	}
	var stored int
	if err := d.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM platform.idempotency_keys
			WHERE response_body IS NOT NULL AND position(convert_to('owletly_sk_', 'UTF8') IN response_body) > 0`).Scan(&stored)
	}); err != nil {
		t.Fatal(err)
	}
	if stored != 0 {
		t.Fatalf("the secret was stored in platform.idempotency_keys (%d rows)", stored)
	}
	second := do()
	if runs != 1 || second.Code != http.StatusConflict || strings.Contains(second.Body.String(), "owletly_sk_") ||
		!strings.Contains(second.Body.String(), "idempotent_secret_not_replayable") {
		t.Fatalf("replay of a secret: runs=%d %d %s", runs, second.Code, second.Body)
	}
}

func TestPublicRateLimitAndCORS(t *testing.T) {
	env := testkit.New(t, testmod.New())
	h := httpx.NewRouter(httpx.RouterConfig{
		Registry: env.Deps.Platform.Registry, Guard: env.Deps.Platform.Tenancy, Cache: cache.NewMemory(env.Clock),
		Clock: env.Clock, PublicRate: cache.Rate{Limit: 2, Per: time.Minute, Burst: 2},
		CORSOrigins: []string{"http://localhost:5173"},
	})
	for i := 0; i < 2; i++ {
		testkit.Status(t, testkit.Do(t, h, "GET", "/public/v1/testmod/ping", "", nil), 200)
	}
	rec := testkit.Do(t, h, "GET", "/public/v1/testmod/ping", "", nil)
	if rec.Code != 429 || rec.Header().Get("Retry-After") == "" || testkit.ProblemCode(rec) != "rate_limited" {
		t.Fatalf("rate limit: %d %v %s", rec.Code, rec.Header(), rec.Body)
	}
	// CORS preflight from an allowed origin
	rec = testkit.Do(t, h, "OPTIONS", "/v1/testmod/items", "", nil, "Origin", "http://localhost:5173", "Access-Control-Request-Method", "POST")
	if rec.Code != 204 || rec.Header().Get("Access-Control-Allow-Origin") != "http://localhost:5173" {
		t.Fatalf("preflight: %d %v", rec.Code, rec.Header())
	}
	rec = testkit.Do(t, h, "OPTIONS", "/v1/testmod/items", "", nil, "Origin", "http://evil.example", "Access-Control-Request-Method", "POST")
	if rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("disallowed origin got CORS headers")
	}
}

// fakeOps stands in for the ops module to check the /ops/v1 mount.
type fakeOps struct{}

func (fakeOps) Manifest() module.Manifest {
	return module.Manifest{ID: "ops", Product: "platform", Name: "owletly ops", Version: "0.1.0", Tier: module.TierPlatform}
}
func (fakeOps) Migrations() fs.FS                        { return nil }
func (fakeOps) Init(context.Context, *module.Deps) error { return nil }
func (fakeOps) Routes(r chi.Router) {
	r.Get("/ping", func(w http.ResponseWriter, _ *http.Request) { _ = httpx.OK(w, map[string]string{"ok": "ops"}) })
}

func TestOpsMountRequiresPlatformAdmin(t *testing.T) {
	env := testkit.New(t, fakeOps{})
	if rec := env.Do(t, "GET", "/ops/v1/ping", env.Token(t, "owner"), nil); rec.Code != 403 || testkit.ProblemCode(rec) != "platform_admin_required" {
		t.Fatalf("owner on ops: %d %s", rec.Code, rec.Body)
	}
	if rec := env.Do(t, "GET", "/ops/v1/ping", "", nil); rec.Code != 401 {
		t.Fatalf("anonymous on ops: %d", rec.Code)
	}
	testkit.Status(t, env.Do(t, "GET", "/ops/v1/ping", env.PlatformAdminToken(t), nil), 200)
	if rec := env.Do(t, "GET", "/v1/ops/ping", env.PlatformAdminToken(t), nil); rec.Code != 404 {
		t.Fatalf("/v1/ops must not exist: %d", rec.Code)
	}
}

func TestActionInvoke(t *testing.T) {
	ctx := context.Background()
	mod := testmod.New()
	env := testkit.New(t, mod)
	if _, err := mod.CreateItem(ctx, env.Tenant, testmod.CreateInput{Name: "a"}); err != nil {
		t.Fatal(err)
	}
	reg := env.Deps.Platform.Registry
	tid := env.Tenant
	if _, err := reg.Invoke(ctx, module.ActionCall{Key: "testmod.purge", TenantID: &tid}, env.Deps.Audit); err == nil {
		t.Fatal("dangerous action ran without confirm")
	}
	if _, err := reg.Invoke(ctx, module.ActionCall{Key: "testmod.purge", TenantID: &tid, Confirm: true,
		Input: []byte(`{"older_than_days":"x"}`)}, env.Deps.Audit); err == nil {
		t.Fatal("schema-invalid input accepted")
	}
	if _, err := reg.Invoke(ctx, module.ActionCall{Key: "testmod.purge", Confirm: true}, env.Deps.Audit); err == nil {
		t.Fatal("tenant action without tenant accepted")
	}
	res, err := reg.Invoke(ctx, module.ActionCall{Key: "testmod.purge", TenantID: &tid, Confirm: true}, env.Deps.Audit)
	if err != nil {
		t.Fatal(err)
	}
	if res.(map[string]any)["deleted"].(int64) != 1 {
		t.Fatalf("result %v", res)
	}
	recs, _, err := env.Deps.Audit.Query(ctx, audit.Filter{TenantID: &tid, ActionPrefix: "testmod.purge"})
	if err != nil || len(recs) != 1 {
		t.Fatalf("audit records %d err %v", len(recs), err)
	}
	var _ uuid.UUID
}
