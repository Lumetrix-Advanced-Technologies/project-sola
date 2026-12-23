package testkit

import (
	"bytes"
	"encoding/json"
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

// ProblemCode returns the "code" member of a problem+json body ("" if none).
func ProblemCode(rec *httptest.ResponseRecorder) string {
	var p struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	return p.Code
}
