package ops_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/ops"
	"github.com/patihash/owletly/core/internal/platform/app"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/auth"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// ---------------------------------------------------------------------------
// Fake modules (no other module package is imported)
// ---------------------------------------------------------------------------

// probe is a fake business module: routes on every surface, a settings schema
// with secrets, a flag, actions, a job kind, an event subscription and health.
type probe struct {
	id        string
	deps      []string
	d         *module.Deps
	hookCalls atomic.Int64
	onAction  atomic.Value // func(): runs inside RunAction (tests cancel the request there)
}

const probeSecret = "sk_live_PROBE_SECRET_0123456789"

func (p *probe) Manifest() module.Manifest {
	secret := func(desc string) map[string]any {
		return map[string]any{"type": "string", "maxLength": 200, "writeOnly": true, "format": "password", "description": desc}
	}
	return module.Manifest{
		ID: p.id, Product: "probe", Name: "owletly " + p.id, Tagline: "test module", Color: "#123456", Version: "0.1.0",
		Tier: module.TierCore, DependsOn: p.deps,
		Permissions: []module.Permission{{Key: p.id + ".thing.read", Description: "read"}},
		Settings: module.SettingsSpec{
			Schema: map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
				"greeting": map[string]any{"type": "string", "maxLength": 50},
				"limit":    map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
				"api_key":  secret("probe api key"),
				"credentials": map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
					"steadfast": map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
						"secret_key": secret("steadfast secret"), "base_url": map[string]any{"type": "string"},
					}},
				}},
			}},
			Defaults: map[string]any{"greeting": "hello", "limit": 10, "api_key": "", "credentials": map[string]any{}},
		},
		Flags: []module.FlagSpec{{Key: p.id + ".beta", Description: "beta feature", Default: false}},
		Actions: []module.ActionSpec{
			{Key: p.id + ".rotate_token", Title: "Rotate token", Description: "returns a fresh token", Dangerous: true, Scope: module.ScopeTenant,
				InputSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []any{"password"},
					"properties": map[string]any{"password": map[string]any{"type": "string", "minLength": 3}}}},
			{Key: p.id + ".noop", Title: "No-op", Scope: module.ScopeGlobal,
				InputSchema: map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{"fail": map[string]any{"type": "boolean"}}}},
		},
		Publishes:    []string{p.id + ".thing.happened"},
		Consumes:     []string{p.id + ".thing.happened"},
		Integrations: []string{"courier.steadfast", "courier.pathao"},
		Metrics:      []string{p.id + "_pings_total"},
	}
}

func (p *probe) Migrations() fs.FS { return nil }

func (p *probe) Init(_ context.Context, d *module.Deps) error {
	p.d = d
	d.Jobs.Register(p.id+".work", func(ctx context.Context, j jobs.Job) error {
		var in struct {
			Fail bool `json:"fail"`
		}
		_ = j.Decode(&in)
		if in.Fail {
			return jobs.Permanent(errors.New("probe job failed on purpose"))
		}
		return nil
	})
	return nil
}

func (p *probe) Routes(r chi.Router) {
	r.With(httpx.Require(p.id+".thing.read")).Get("/ping", func(w http.ResponseWriter, _ *http.Request) {
		_ = httpx.OK(w, map[string]string{"pong": p.id})
	})
}

func (p *probe) PublicRoutes(r chi.Router) {
	r.Get("/ping", func(w http.ResponseWriter, _ *http.Request) { _ = httpx.OK(w, map[string]string{"pong": "public"}) })
}

func (p *probe) Hooks(r chi.Router) {
	r.Post("/ping", func(w http.ResponseWriter, _ *http.Request) {
		p.hookCalls.Add(1)
		_ = httpx.OK(w, map[string]string{"pong": "hook"})
	})
}

func (p *probe) Subscriptions() []events.Subscription {
	return []events.Subscription{{Name: "on_thing", Types: []string{p.id + ".thing.happened"}, MaxAttempts: 1,
		Handler: func(_ context.Context, e events.Event) error {
			var in struct {
				Fail bool `json:"fail"`
			}
			_ = e.Decode(&in)
			if in.Fail {
				return events.Permanent(errors.New("probe handler failed on purpose"))
			}
			return nil
		}}}
}

func (p *probe) RunAction(_ context.Context, call module.ActionCall) (any, error) {
	if fn, ok := p.onAction.Load().(func()); ok && fn != nil {
		fn()
	}
	switch call.Key {
	case p.id + ".rotate_token":
		return map[string]any{"token": "new-secret-token-" + call.TenantID.String()[:8], "rotated": true}, nil
	case p.id + ".noop":
		var in struct {
			Fail bool `json:"fail"`
		}
		_ = call.DecodeInput(&in)
		if in.Fail {
			return nil, apperr.Unprocessable("probe_failed", "noop failed on purpose")
		}
		return map[string]any{"done": true}, nil
	}
	return nil, apperr.NotFound("action", call.Key)
}

func (p *probe) Health(context.Context) module.Health {
	return module.Health{Status: module.HealthOK, Details: map[string]any{"pings": 0}}
}

// fakeIdentity stands in for the identity module's POST /v1/identity/users
// (owner provisioning goes through identity's public API) and its
// contracts.Workspace owners (ops.finish_tenant_creation, BUG-0133).
type fakeIdentity struct {
	fail     atomic.Bool
	emailed  atomic.Bool  // the notifications module emailed the one-time password (invitation_sent, no password)
	lastBody atomic.Value // map[string]any
	lastPrin atomic.Value // httpx.Principal
	onCall   atomic.Value // func(): runs before the handler answers (tests cancel the request there)

	mu     sync.Mutex
	owners map[uuid.UUID][]contracts.WorkspaceUser // invited with role owner, per tenant
}

func (f *fakeIdentity) Manifest() module.Manifest {
	return module.Manifest{ID: "identity", Product: "platform", Name: "fake identity", Version: "0.0.1", Tier: module.TierPlatform}
}
func (f *fakeIdentity) Migrations() fs.FS { return nil }
func (f *fakeIdentity) Init(_ context.Context, d *module.Deps) error {
	ports.ProvideAs[contracts.Workspace](d.Ports, "identity", f)
	return nil
}

// Profile implements contracts.Workspace (unused by ops).
func (f *fakeIdentity) Profile(_ context.Context, tenantID uuid.UUID) (contracts.WorkspaceProfile, error) {
	return contracts.WorkspaceProfile{}, apperr.NotFound("tenant", tenantID)
}

// Owners implements contracts.Workspace: the owners this fake created.
func (f *fakeIdentity) Owners(_ context.Context, tenantID uuid.UUID) ([]contracts.WorkspaceUser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.owners[tenantID]), nil
}

func (f *fakeIdentity) Routes(r chi.Router) {
	r.Post("/users", httpx.H(func(w http.ResponseWriter, r *http.Request) error {
		p, _ := httpx.PrincipalFrom(r.Context())
		f.lastPrin.Store(p)
		var in map[string]any
		if err := httpx.Decode(r, &in); err != nil {
			return err
		}
		f.lastBody.Store(in)
		if fn, ok := f.onCall.Load().(func()); ok && fn != nil {
			fn()
		}
		if f.fail.Load() {
			return apperr.Invalid("invalid invitation", apperr.Field("email", "invalid_email", "rejected by fake identity"))
		}
		uid := ids.New()
		member := map[string]any{"user_id": uid, "email": in["email"], "name": in["name"]}
		if roles, _ := in["roles"].([]any); slices.Contains(roles, any("owner")) {
			email, _ := in["email"].(string)
			f.mu.Lock()
			if f.owners == nil {
				f.owners = map[uuid.UUID][]contracts.WorkspaceUser{}
			}
			f.owners[p.TenantID] = append(f.owners[p.TenantID], contracts.WorkspaceUser{ID: uid, Email: email})
			f.mu.Unlock()
		}
		if f.emailed.Load() {
			return httpx.Created(w, map[string]any{"member": member, "created": true, "invitation_sent": true})
		}
		return httpx.Created(w, map[string]any{"member": member, "created": true, "temporary_password": "Temp-Pass-0001"})
	}))
}

// ---------------------------------------------------------------------------
// Environment
// ---------------------------------------------------------------------------

type harness struct {
	*testkit.Env
	mod      *ops.Module
	probe    *probe
	dep      *probe
	identity *fakeIdentity
	kbDir    string
	adminID  uuid.UUID
	admin    string // platform admin token
	guarded  http.Handler
}

// newHarness registers identity (fake), ops and the probes, plus extra (manifest-only stand-ins of other modules).
func newHarness(t *testing.T, extra ...module.Module) *harness {
	t.Helper()
	return newHarnessWith(t, nil, extra...)
}

// newHarnessWith is newHarness with a change to the platform configuration (cfg may be nil).
func newHarnessWith(t *testing.T, cfg func(*config.Config), extra ...module.Module) *harness {
	t.Helper()
	kbDir := writeKBTree(t)
	h := &harness{mod: ops.New().(*ops.Module), probe: &probe{id: "probe"}, dep: &probe{id: "probedep", deps: []string{"probe"}},
		identity: &fakeIdentity{}, kbDir: kbDir}
	h.Env = testkit.NewWith(t, append([]module.Module{h.identity, h.mod, h.probe, h.dep}, extra...),
		[]testkit.Option{testkit.WithConfig(func(c *config.Config) {
			c.KBDir = kbDir
			if cfg != nil {
				cfg(c)
			}
		})})
	h.adminID = ids.New()
	h.admin = h.adminToken(t, h.adminID, "ops@owletly.local")
	// The router as Platform will wire it: Guard = the ops guard hook.
	d := h.Deps
	h.guarded = httpx.NewRouter(httpx.RouterConfig{Registry: d.Platform.Registry, Authn: app.Authenticator(d),
		Guard: h.mod.Guard(), DB: d.DB, Cache: d.Cache, Clock: d.Clock, Log: d.Log})
	return h
}

func (h *harness) adminToken(t *testing.T, id uuid.UUID, email string) string {
	t.Helper()
	tok, _, err := h.Deps.Platform.Tokens.Issue(auth.TokenInput{UserID: id, PlatformAdmin: true, Name: email})
	must.NoErr(t, err)
	return tok
}

// do calls the default router; status is asserted when want > 0.
func (h *harness) do(t *testing.T, method, path, token string, body any, want int) *httptest.ResponseRecorder {
	t.Helper()
	rec := h.Do(t, method, path, token, body)
	if want > 0 && rec.Code != want {
		t.Fatalf("%s %s = %d, want %d; body: %s", method, path, rec.Code, want, rec.Body.String())
	}
	return rec
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	return testkit.JSON[T](t, rec)
}

type problem struct {
	Status int                 `json:"status"`
	Code   string              `json:"code"`
	Detail string              `json:"detail"`
	Errors []apperr.FieldError `json:"errors"`
}

func asProblem(t *testing.T, rec *httptest.ResponseRecorder) problem {
	t.Helper()
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
		t.Fatalf("content-type %q, body %s", ct, rec.Body.String())
	}
	return testkit.JSON[problem](t, rec)
}

// outboxEvents returns the data of every outbox row of type typ.
func (h *harness) outboxEvents(t *testing.T, typ string) []map[string]any {
	t.Helper()
	var out []map[string]any
	err := h.DB.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT data, coalesce(tenant_id::text, '') FROM platform.outbox WHERE type=$1 ORDER BY created_at, id`, typ)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var raw []byte
			var tid string
			if err := rows.Scan(&raw, &tid); err != nil {
				return err
			}
			var m map[string]any
			if err := json.Unmarshal(raw, &m); err != nil {
				return err
			}
			m["_envelope_tenant"] = tid
			out = append(out, m)
		}
		return rows.Err()
	})
	must.NoErr(t, err)
	return out
}

// auditRows returns audit records for action (exact).
func (h *harness) auditRows(t *testing.T, action string) []audit.Record {
	t.Helper()
	recs, _, err := h.Deps.Audit.Query(context.Background(), audit.Filter{ActionPrefix: action, Limit: 200})
	must.NoErr(t, err)
	var out []audit.Record
	for _, r := range recs {
		if r.Action == action {
			out = append(out, r)
		}
	}
	return out
}

// writeKBTree creates a knowledge base with traversal traps.
func writeKBTree(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	root := filepath.Join(base, "kb")
	must := func(err error) {
		must.NoErr(t, err)
	}
	for _, d := range []string{root, filepath.Join(root, "adr"), filepath.Join(root, "runbooks"), filepath.Join(root, ".git"), filepath.Join(base, "private")} {
		must(os.MkdirAll(d, 0o755))
	}
	write := func(p, c string) { must(os.WriteFile(p, []byte(c), 0o644)) }
	write(filepath.Join(root, "README.md"), "# Owletly knowledge base\nStart here.")
	write(filepath.Join(root, "adr", "0014-manifest-driven-ops.md"), "# ADR-0014: Manifest-driven ops\nKill switch semantics are near-immediate.")
	write(filepath.Join(root, "runbooks", "kill-switch.md"), "# Runbook — Kill switches\nEngage the kill switch when closer loops.")
	write(filepath.Join(root, "logo.png"), "\x89PNG\r\n\x1a\nfake")
	write(filepath.Join(root, "notes.txt"), "plain text is not served")
	write(filepath.Join(root, ".git", "config"), "[core]")
	write(filepath.Join(base, "private", "secret.md"), "# SECRET outside the KB")
	if err := os.Symlink(filepath.Join(base, "private", "secret.md"), filepath.Join(root, "escape.md")); err != nil {
		t.Skip("symlinks unsupported:", err)
	}
	must(os.Symlink("../private/secret.md", filepath.Join(root, "climb.md")))
	return root
}
