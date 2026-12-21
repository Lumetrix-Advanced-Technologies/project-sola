package billing

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/tenancy"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func simCfg(name string) ikit.Config {
	return ikit.Config{Name: name, WebhookSecret: "unit-test-secret"}
}

// fakeWorkspace stands in for identity's contracts.Workspace: profiles come from platform.tenants (tenancy),
// owners are configured per tenant. It embeds the interface so a new method panics loudly instead of compiling
// silently.
type fakeWorkspace struct {
	contracts.Workspace
	ten    *tenancy.Store
	mu     sync.Mutex
	owners map[uuid.UUID][]contracts.WorkspaceUser
}

func (f *fakeWorkspace) Profile(ctx context.Context, tenantID uuid.UUID) (contracts.WorkspaceProfile, error) {
	t, err := f.ten.GetTenant(ctx, tenantID)
	if err != nil {
		return contracts.WorkspaceProfile{}, err
	}
	return contracts.WorkspaceProfile{TenantID: t.ID, Name: t.Name, Slug: t.Slug, Country: t.Country, Currency: t.Currency,
		Timezone: t.Timezone, Locale: t.Locale, Plan: t.Plan, Status: t.Status, Pack: countrypack.ForTenant(t.Country, t.Currency)}, nil
}

func (f *fakeWorkspace) Owners(_ context.Context, tenantID uuid.UUID) ([]contracts.WorkspaceUser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]contracts.WorkspaceUser{}, f.owners[tenantID]...), nil
}

type harness struct {
	t    *testing.T
	env  *testkit.Env
	mod  *Module
	s    *service
	ws   *fakeWorkspace
	ctx  context.Context
	hook struct {
		mu    sync.Mutex
		codes []int
	}
	// deliver is the in-process webhook deliverer (tests that drop and re-order deliveries restore it)
	deliver payment.Deliverer
}

// newHarness registers billing alone (identity is replaced by fakeWorkspace, so synthetic tokens work) and
// routes the payment simulators' webhooks into the router in-process, like the running server posting to itself.
func newHarness(t *testing.T, extra ...module.Module) *harness {
	t.Helper()
	mod := New().(*Module)
	env := testkit.New(t, append([]module.Module{mod}, extra...)...)
	h := &harness{t: t, env: env, mod: mod, s: mod.svc, ctx: context.Background()}
	h.ws = &fakeWorkspace{ten: env.Deps.Platform.Tenancy, owners: map[uuid.UUID][]contracts.WorkspaceUser{}}
	ports.Replace[contracts.Workspace](env.Deps.Ports, h.ws)
	h.ws.owners[env.Tenant] = []contracts.WorkspaceUser{{ID: ids.New(), Name: "Owner", Email: "owner@example.test"}}
	h.wireSimulator()
	return h
}

// wireSimulator delivers the payment simulator's webhooks into the test server (newHarness does it; a harness built
// by hand calls it).
func (h *harness) wireSimulator() {
	env := h.env
	h.deliver = func(ctx context.Context, owner string, body []byte, hdr http.Header) error {
		// a delivery made while another request is served (a provider call inside a handler) is a NEW request: drop the
		// outer request's routing state, like the running server posting to itself
		ctx = context.WithValue(ctx, chi.RouteCtxKey, nil)
		req := httptest.NewRequest(http.MethodPost, "/hooks/"+owner+"/simulator", bytes.NewReader(body)).WithContext(ctx)
		req.Header = hdr.Clone()
		rec := httptest.NewRecorder()
		env.Handler.ServeHTTP(rec, req)
		h.hook.mu.Lock()
		h.hook.codes = append(h.hook.codes, rec.Code)
		h.hook.mu.Unlock()
		if rec.Code >= 300 {
			return fmt.Errorf("hook %d: %s", rec.Code, rec.Body)
		}
		return nil
	}
	env.Deps.Integr.SetPaymentDeliverer(h.deliver)
}

// tenant creates a workspace in country with an owner.
func (h *harness) tenant(country, currency string) uuid.UUID {
	h.t.Helper()
	pack := countrypack.ForTenant(country, currency)
	tn, err := h.env.Deps.Platform.Tenancy.CreateTenant(h.ctx, tenancy.NewTenant{Slug: "b-" + strings.ToLower(country) + "-" + ids.New().String()[28:],
		Name: "Shop " + country, Country: country, Currency: pack.Currency, Timezone: pack.Timezone, Locale: pack.Locale})
	if err != nil {
		h.t.Fatal(err)
	}
	h.ws.mu.Lock()
	h.ws.owners[tn.ID] = []contracts.WorkspaceUser{{ID: ids.New(), Name: "Owner " + country, Email: "owner-" + strings.ToLower(country) + "@example.test"}}
	h.ws.mu.Unlock()
	return tn.ID
}

func (h *harness) token(tenantID uuid.UUID, roles ...string) string {
	return h.env.TokenFor(h.t, tenantID, ids.New(), roles...)
}

func (h *harness) do(method, path, token string, body any) *httptest.ResponseRecorder {
	h.t.Helper()
	return h.env.Do(h.t, method, path, token, body)
}

func (h *harness) view(tenantID uuid.UUID) SubscriptionView {
	h.t.Helper()
	rec := h.do("GET", "/v1/billing/subscription", h.token(tenantID), nil)
	testkit.Status(h.t, rec, 200)
	return testkit.JSON[SubscriptionView](h.t, rec)
}

func (h *harness) sub(tenantID uuid.UUID) Subscription {
	h.t.Helper()
	s, err := h.s.read(h.ctx, tenantID)
	if err != nil {
		h.t.Fatal(err)
	}
	return s
}

func (h *harness) sim(name string) *payment.Simulator {
	h.t.Helper()
	p, err := h.env.Deps.Integr.Payment(name, nil)
	if err != nil {
		h.t.Fatal(err)
	}
	s, err := payment.AsSimulator(p)
	if err != nil {
		h.t.Fatal(err)
	}
	return s
}

// complete finishes a simulator TEST page (URL …/pay/sim/<token>) like a payer clicking a button.
func (h *harness) complete(name, pageURL, outcome string) payment.SimSession {
	h.t.Helper()
	i := strings.Index(pageURL, payment.SimPagePath)
	if i < 0 {
		h.t.Fatalf("not a simulator page: %s", pageURL)
	}
	tok := pageURL[i+len(payment.SimPagePath):]
	ss, err := h.sim(name).Complete(h.ctx, tok, outcome)
	if err != nil {
		h.t.Fatal(err)
	}
	return ss
}

// events lists the billing event types in the outbox for tenantID (oldest first).
func (h *harness) events(tenantID uuid.UUID) []string {
	h.t.Helper()
	var out []string
	err := h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(h.ctx, `SELECT type FROM platform.outbox WHERE tenant_id = $1 AND source = 'billing' ORDER BY occurred_at, created_at, id`, tenantID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				return err
			}
			out = append(out, s)
		}
		return rows.Err()
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return out
}

// eventPayloads returns the payloads of the tenant's billing events of type typ in publishing order (BUG-0478: a
// payload is binding only once a test asserts it, D-054).
func (h *harness) eventPayloads(tenantID uuid.UUID, typ string) []map[string]any {
	h.t.Helper()
	var out []map[string]any
	err := h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(h.ctx, `SELECT data FROM platform.outbox WHERE tenant_id = $1 AND source = 'billing' AND type = $2
			ORDER BY occurred_at, created_at, id`, tenantID, typ)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var raw []byte
			if err := rows.Scan(&raw); err != nil {
				return err
			}
			var m map[string]any
			if err := json.Unmarshal(raw, &m); err != nil {
				return err
			}
			out = append(out, m)
		}
		return rows.Err()
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return out
}

// noPII fails when an event payload carries a person's name, email or phone (event-catalog.md §2: ids, codes, amounts
// and states only).
func noPII(t *testing.T, what string, payload map[string]any) {
	t.Helper()
	for k := range payload {
		if k == "name" || k == "email" || k == "phone" || strings.Contains(k, "email") || strings.Contains(k, "phone") {
			t.Fatalf("%s carries %q: %v", what, k, payload)
		}
	}
}

func count(list []string, s string) int {
	n := 0
	for _, x := range list {
		if x == s {
			n++
		}
	}
	return n
}

func (h *harness) invoices(tenantID uuid.UUID) []Invoice {
	h.t.Helper()
	var out []Invoice
	err := h.env.DB.InTenantReadTx(h.ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = h.s.st.listInvoices(h.ctx, tx, tenantID, false, time.Time{}, uuid.Nil, 100)
		return err
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return out
}

func (h *harness) dunning(tenantID uuid.UUID) []DunningEvent {
	h.t.Helper()
	var out []DunningEvent
	err := h.env.DB.InTenantReadTx(h.ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = h.s.st.dunningEvents(h.ctx, tx, tenantID, 500)
		return err
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return out
}

func (h *harness) tenantRow(tenantID uuid.UUID) tenancy.Tenant {
	h.t.Helper()
	tn, err := h.env.Deps.Platform.Tenancy.GetTenant(h.ctx, tenantID)
	if err != nil {
		h.t.Fatal(err)
	}
	return tn
}

// runDunning runs the sweep now (ops action path).
func (h *harness) runDunning() sweepReport {
	h.t.Helper()
	rep, err := h.s.runDunning(h.ctx)
	if err != nil {
		h.t.Fatal(err)
	}
	if rep.Errors > 0 {
		h.t.Fatalf("sweep errors: %+v", rep)
	}
	return rep
}

func (h *harness) setSettings(values map[string]any) {
	h.t.Helper()
	cur, err := h.env.Deps.Settings.Get(h.ctx, nil, ModuleID)
	if err != nil {
		h.t.Fatal(err)
	}
	for k, v := range values {
		cur[k] = v
	}
	if _, err := h.env.Deps.Settings.Set(h.ctx, nil, ModuleID, cur, "test"); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) setFlag(tenantID *uuid.UUID, key string, on bool) {
	h.t.Helper()
	if err := h.env.Deps.Flags.Set(h.ctx, tenantID, key, on, "test"); err != nil {
		h.t.Fatal(err)
	}
}

// queryParam extracts a query parameter of a redirect Location.
func queryParam(t *testing.T, loc, key string) string {
	t.Helper()
	u, err := url.Parse(loc)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get(key)
}

// pathAfter returns the part of a URL after prefix.
func pathAfter(t *testing.T, raw, prefix string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	i := strings.Index(u.Path, prefix)
	if i < 0 {
		t.Fatalf("%s has no %s", raw, prefix)
	}
	return u.Path[i+len(prefix):]
}

// stubModule is a registered module with no behaviour (entitlement enforcement tests).
type stubModule struct {
	id, tier string
	deps     []string
}

func (m stubModule) Manifest() module.Manifest {
	return module.Manifest{ID: m.id, Product: "platform", Name: "stub " + m.id, Version: "0.0.1", Tier: m.tier, DependsOn: m.deps}
}
func (m stubModule) Migrations() fs.FS                        { return nil }
func (m stubModule) Init(context.Context, *module.Deps) error { return nil }

func actionCall(key string, tenantID *uuid.UUID, input string) module.ActionCall {
	return module.ActionCall{Key: key, TenantID: tenantID, Input: []byte(input), Confirm: true}
}
