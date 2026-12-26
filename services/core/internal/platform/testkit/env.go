package testkit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/app"
	"github.com/patihash/owletly/core/internal/platform/auth"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/seed"
)

// Env is a ready-to-use module test environment.
type Env struct {
	DB      *db.DB
	Deps    *module.Deps
	Clock   *clock.Fixed
	Tenant  uuid.UUID    // a fresh tenant with every module enabled
	Handler http.Handler // the full router (/v1, /public/v1, /hooks, /ops/v1)
}

// New creates a throw-away database migrated for mods, builds Deps,
// initialises the modules (ports, jobs, subscriptions), builds the HTTP
// router and creates one tenant. Skips when OWLETLY_TEST_DATABASE_URL is unset.
func New(t testing.TB, mods ...module.Module) *Env {
	t.Helper()
	return NewWith(t, mods, nil)
}

// NewWith is New with Deps options.
func NewWith(t testing.TB, mods []module.Module, opts []Option) *Env {
	t.Helper()
	database := NewDB(t, mods...)
	d := NewDeps(t, database, opts...)
	InitModules(t, d)
	return &Env{DB: database, Deps: d, Clock: Clock(d), Tenant: NewTenant(t, database), Handler: app.NewHandler(d, nil)}
}

// Token mints a JWT for a synthetic user in e.Tenant with roles (default
// "owner"). Without the identity module, permissions are computed from the
// registered manifests' role grants (rbac); with identity registered the
// user must exist (use identity's login instead).
func (e *Env) Token(t testing.TB, roles ...string) string {
	t.Helper()
	return e.TokenFor(t, e.Tenant, ids.New(), roles...)
}

// TokenFor mints a JWT for userID in tenantID (uuid.Nil = no tenant).
func (e *Env) TokenFor(t testing.TB, tenantID, userID uuid.UUID, roles ...string) string {
	t.Helper()
	if len(roles) == 0 {
		roles = []string{"owner"}
	}
	tok, _, err := e.Deps.Platform.Tokens.Issue(auth.TokenInput{UserID: userID, TenantID: tenantID, Roles: roles, Name: "test user"})
	if err != nil {
		t.Fatalf("testkit: token: %v", err)
	}
	return tok
}

// BranchToken mints a JWT for a synthetic member of e.Tenant with roles, scoped to branchIDs (the br claim, read by
// httpx.PrincipalFromToken; public beta, track B2). With identity registered the claim is ignored: assign the
// branches to the membership instead (PATCH /v1/identity/users/{id} branch_ids).
func (e *Env) BranchToken(t testing.TB, roles []string, branchIDs ...uuid.UUID) string {
	t.Helper()
	if len(roles) == 0 {
		roles = []string{"cashier"}
	}
	if branchIDs == nil {
		branchIDs = []uuid.UUID{}
	}
	tok, _, err := e.Deps.Platform.Tokens.Issue(auth.TokenInput{UserID: ids.New(), TenantID: e.Tenant, Roles: roles, Name: "branch user", BranchIDs: branchIDs})
	if err != nil {
		t.Fatalf("testkit: branch token: %v", err)
	}
	return tok
}

// PlatformAdminToken mints a token with pa=true and no tenant.
func (e *Env) PlatformAdminToken(t testing.TB) string {
	t.Helper()
	tok, _, err := e.Deps.Platform.Tokens.Issue(auth.TokenInput{UserID: ids.New(), PlatformAdmin: true, Name: "test admin"})
	if err != nil {
		t.Fatalf("testkit: token: %v", err)
	}
	return tok
}

// Do performs an in-memory HTTP request against the router. body may be nil,
// a string/[]byte (sent as-is) or any value (JSON-encoded). token "" sends
// no Authorization header. headers are key, value pairs.
func (e *Env) Do(t testing.TB, method, path, token string, body any, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	return Do(t, e.Handler, method, path, token, body, headers...)
}

// Expect is Do that fails the test unless the answer has status want.
func (e *Env) Expect(t testing.TB, method, path, token string, body any, want int) *httptest.ResponseRecorder {
	t.Helper()
	rec := e.Do(t, method, path, token, body)
	if rec.Code != want {
		t.Fatalf("%s %s = %d, want %d: %s", method, path, rec.Code, want, rec.Body.String())
	}
	return rec
}

// SignUp signs a workspace up through identity's public endpoint (201; identity must be registered) and returns it
// with its owner's access token: a real workspace with a real owner, for the flows that need identity's users.
func (e *Env) SignUp(t testing.TB, body map[string]string) (tenant uuid.UUID, token string) {
	t.Helper()
	rec := e.Do(t, "POST", "/public/v1/identity/auth/signup", "", body)
	Status(t, rec, http.StatusCreated)
	s := JSON[struct {
		AccessToken string `json:"access_token"`
		Tenant      struct {
			ID uuid.UUID `json:"id"`
		} `json:"tenant"`
	}](t, rec)
	return s.Tenant.ID, s.AccessToken
}

// Settle delivers events and runs due jobs until a round moves nothing, at most rounds times.
func (e *Env) Settle(t testing.TB, rounds int) {
	t.Helper()
	for i := 0; i < rounds; i++ {
		if e.Drain(t)+e.RunJobs(t) == 0 {
			return
		}
	}
}

// Login signs email in through identity's public endpoint (200; identity must be registered): the access token.
func (e *Env) Login(t testing.TB, email, password string) string {
	t.Helper()
	rec := e.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": email, "password": password})
	Status(t, rec, http.StatusOK)
	return JSON[struct {
		AccessToken string `json:"access_token"`
	}](t, rec).AccessToken
}

// Seed runs the dev seed (seed.Run: the demo workspace Dhaka Threads and its users) over the env's modules.
func (e *Env) Seed(t testing.TB) seed.Result {
	t.Helper()
	res, err := seed.Run(context.Background(), e.Deps)
	if err != nil {
		t.Fatalf("testkit: seed: %v", err)
	}
	return res
}

// DeliverPaymentHooks hands the payment simulators' webhooks to the router in-process, as a running server posts
// them to itself; a hook answered with anything but 2xx is the delivery's error.
func (e *Env) DeliverPaymentHooks() {
	e.Deps.Integr.SetPaymentDeliverer(func(_ context.Context, owner string, body []byte, hdr http.Header) error {
		req := httptest.NewRequest(http.MethodPost, "/hooks/"+owner+"/simulator", bytes.NewReader(body))
		req.Header = hdr.Clone()
		rec := httptest.NewRecorder()
		e.Handler.ServeHTTP(rec, req)
		if rec.Code >= 300 {
			return fmt.Errorf("hook %s: HTTP %d %s", owner, rec.Code, rec.Body.String())
		}
		return nil
	})
}

// MergeSettings sets kv in tenant's own settings layer of moduleID, over what the layer already holds.
func (e *Env) MergeSettings(t testing.TB, tenant uuid.UUID, moduleID string, kv map[string]any) {
	t.Helper()
	cur, err := e.Deps.Settings.Get(context.Background(), &tenant, moduleID)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range kv {
		cur[k] = v
	}
	if _, err := e.Deps.Settings.Set(context.Background(), &tenant, moduleID, cur, "test"); err != nil {
		t.Fatalf("settings: %v", err)
	}
}

// Drain delivers outbox events synchronously (see DrainOutbox).
func (e *Env) Drain(t testing.TB) int { t.Helper(); return DrainOutbox(t, e.Deps) }

// RunJobs runs due jobs synchronously (see RunJobs).
func (e *Env) RunJobs(t testing.TB, kinds ...string) int {
	t.Helper()
	return RunJobs(t, e.Deps, kinds...)
}

// Do performs an in-memory request against any handler (see Env.Do).
func Do(t testing.TB, h http.Handler, method, path, token string, body any, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = bytes.NewBufferString(b)
	case []byte:
		rd = bytes.NewReader(b)
	default:
		buf, err := json.Marshal(b)
		if err != nil {
			t.Fatalf("testkit: encode body: %v", err)
		}
		rd = bytes.NewReader(buf)
	}
	req := httptest.NewRequest(method, path, rd)
	if rd != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// Status fails the test unless rec has the wanted status (prints the body).
func Status(t testing.TB, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, want, rec.Body.String())
	}
}

// JSON decodes rec's body into T (fails the test on error).
func JSON[T any](t testing.TB, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("testkit: decode %q: %v", rec.Body.String(), err)
	}
	return v
}

// StatusJSON is JSON of an answer that must have status want (Status first).
func StatusJSON[T any](t testing.TB, rec *httptest.ResponseRecorder, want int) T {
	t.Helper()
	Status(t, rec, want)
	return JSON[T](t, rec)
}

// Data is the list of a list answer, {"data": [...]}, decoded as JSON does.
func Data[T any](t testing.TB, rec *httptest.ResponseRecorder) []T {
	t.Helper()
	return JSON[struct {
		Data []T `json:"data"`
	}](t, rec).Data
}

// Problem fails the test unless rec answered status with a problem+json body of code.
func Problem(t testing.TB, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	Status(t, rec, status)
	if got := ProblemCode(rec); got != code {
		t.Fatalf("problem code = %q, want %q; body: %s", got, code, rec.Body.String())
	}
}

// ExpectProblem is Do that fails the test unless the answer is status with a problem+json body of code ("" for any).
func (e *Env) ExpectProblem(t testing.TB, method, path, token string, body any, status int, code string) {
	t.Helper()
	rec := e.Do(t, method, path, token, body)
	if rec.Code != status || (code != "" && ProblemCode(rec) != code) {
		t.Fatalf("%s %s = %d %q, want %d %q: %s", method, path, rec.Code, ProblemCode(rec), status, code, rec.Body)
	}
}

// ProblemCode returns the "code" member of a problem+json body ("" if none).
func ProblemCode(rec *httptest.ResponseRecorder) string {
	var p struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	return p.Code
}
