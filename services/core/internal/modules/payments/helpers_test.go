package payments_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/modules/payments"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/tenancy"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Fakes embed the port interface and override only what payments calls.

type fakeWorkspace struct {
	contracts.Workspace
	mu      sync.Mutex
	country map[uuid.UUID]string
}

func (f *fakeWorkspace) set(tenant uuid.UUID, country string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.country[tenant] = country
}

func (f *fakeWorkspace) Profile(_ context.Context, tenantID uuid.UUID) (contracts.WorkspaceProfile, error) {
	f.mu.Lock()
	cc := f.country[tenantID]
	f.mu.Unlock()
	if cc == "" {
		cc = "BD"
	}
	p := countrypack.For(cc)
	return contracts.WorkspaceProfile{TenantID: tenantID, Name: "Shop " + cc, Slug: "shop-" + strings.ToLower(cc), Country: cc,
		Currency: p.Currency, Timezone: p.Timezone, Locale: p.Locale, Plan: "trial", Status: contracts.WorkspaceActive, Pack: p}, nil
}

func (f *fakeWorkspace) Owners(context.Context, uuid.UUID) ([]contracts.WorkspaceUser, error) {
	return []contracts.WorkspaceUser{{ID: uuid.New(), Name: "Owner", Email: "owner@shop.test"}}, nil
}

type fakeOrders struct {
	contracts.Orders
	mu     sync.Mutex
	orders map[uuid.UUID]contracts.OrderSnapshot
}

func (f *fakeOrders) add(total int64, cur string) contracts.OrderSnapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	o := contracts.OrderSnapshot{ID: uuid.New(), Number: fmt.Sprintf("SO-%d", len(f.orders)+1), Currency: cur,
		PaymentMethod: "bkash", Customer: contracts.Customer{Name: "Rahim", Phone: "+8801711500001"},
		Totals: contracts.OrderTotals{Total: money.New(total, cur), Due: money.New(total, cur), Paid: money.Zero(cur)}}
	f.orders[o.ID] = o
	return o
}

func (f *fakeOrders) ListOrdersByContact(_ context.Context, _ uuid.UUID, contactID uuid.UUID, _ int) ([]contracts.OrderSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []contracts.OrderSnapshot
	for _, o := range f.orders {
		if o.ContactID != nil && *o.ContactID == contactID {
			out = append(out, o)
		}
	}
	return out, nil
}

type fakeContacts struct {
	contracts.Contacts
	byPhone map[string]uuid.UUID
}

func (f *fakeContacts) FindByPhone(_ context.Context, _ uuid.UUID, phone string) (contracts.Contact, error) {
	id, ok := f.byPhone[phone]
	if !ok {
		return contracts.Contact{}, contracts.ErrContactNotFound
	}
	return contracts.Contact{ID: id}, nil
}

func (f *fakeOrders) GetOrder(_ context.Context, _ uuid.UUID, id uuid.UUID) (contracts.OrderSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.orders[id]
	if !ok {
		return contracts.OrderSnapshot{}, contracts.ErrOrderNotFound
	}
	return o, nil
}

// harness is a payments test environment (simulator mode unless built with newLiveHarness).
type harness struct {
	env    *testkit.Env
	ctx    context.Context
	ws     *fakeWorkspace
	orders *fakeOrders
	port   contracts.Payments
	mod    *payments.Module
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	mod := payments.New().(*payments.Module)
	env := testkit.New(t, mod)
	return wire(t, env, mod)
}

func wire(t *testing.T, env *testkit.Env, mod *payments.Module) *harness {
	t.Helper()
	h := &harness{env: env, ctx: context.Background(), ws: &fakeWorkspace{country: map[uuid.UUID]string{}},
		orders: &fakeOrders{orders: map[uuid.UUID]contracts.OrderSnapshot{}}, mod: mod}
	ports.Replace[contracts.Workspace](env.Deps.Ports, h.ws)
	ports.Replace[contracts.Orders](env.Deps.Ports, h.orders)
	p, err := ports.Get[contracts.Payments](env.Deps.Ports)
	if err != nil {
		t.Fatalf("payments must provide contracts.Payments: %v", err)
	}
	h.port = p
	if err := env.Deps.Jobs.EnsureSchedules(h.ctx); err != nil { // periodic jobs (the worker does this at start)
		t.Fatal(err)
	}
	// simulator webhooks are dispatched into the router in-process (the running server posts them to itself)
	env.Deps.Integr.SetPaymentDeliverer(func(ctx context.Context, owner string, body []byte, hdr http.Header) error {
		req := httptest.NewRequest(http.MethodPost, "/hooks/"+owner+"/simulator", bytes.NewReader(body))
		req.Header = hdr.Clone()
		rec := httptest.NewRecorder()
		env.Handler.ServeHTTP(rec, req)
		if rec.Code >= 300 {
			return fmt.Errorf("hook %s: HTTP %d %s", owner, rec.Code, rec.Body.String())
		}
		return nil
	})
	return h
}

// tenant creates a tenant in country cc.
func (h *harness) tenant(t *testing.T, cc string) uuid.UUID {
	t.Helper()
	tn, err := h.env.Deps.Platform.Tenancy.CreateTenant(h.ctx, tenancy.NewTenant{Slug: "t-" + strings.ToLower(cc) + "-" + uuid.NewString()[:8],
		Name: "Shop " + cc, Country: cc, Currency: countrypack.For(cc).Currency})
	if err != nil {
		t.Fatal(err)
	}
	h.ws.set(tn.ID, cc)
	return tn.ID
}

func (h *harness) owner(t *testing.T, tenant uuid.UUID, roles ...string) string {
	t.Helper()
	return h.env.TokenFor(t, tenant, ids.New(), roles...)
}

func (h *harness) do(t *testing.T, method, path, token string, body any, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	return h.env.Do(t, method, path, token, body, headers...)
}

func (h *harness) enable(t *testing.T, tenant uuid.UUID, provider string) {
	t.Helper()
	rec := h.do(t, "POST", "/v1/payments/providers/"+provider+"/enable", h.owner(t, tenant), nil)
	testkit.Status(t, rec, 200)
}

func (h *harness) setFlag(t *testing.T, tenant *uuid.UUID, key string, on bool) {
	t.Helper()
	if err := h.env.Deps.Flags.Set(h.ctx, tenant, key, on, "test"); err != nil {
		t.Fatal(err)
	}
}

func (h *harness) setGlobal(t *testing.T, values map[string]any) {
	t.Helper()
	cur, err := h.env.Deps.Settings.Get(h.ctx, nil, payments.ModuleID)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range values {
		cur[k] = v
	}
	if _, err := h.env.Deps.Settings.Set(h.ctx, nil, payments.ModuleID, cur, "test"); err != nil {
		t.Fatal(err)
	}
}

// setPlatformStripe puts the Lumetrix Stripe account's keys in the integrations hub, as the server environment does
// (OWLETLY_STRIPE_SECRET_KEY, _CONNECT_WEBHOOK_SECRET, _PUBLISHABLE_KEY; D-1676): the one place payments reads them
// from. Empty values leave the account unconfigured.
func (h *harness) setPlatformStripe(t *testing.T, secretKey, connectWebhookSecret, publishableKey string) {
	t.Helper()
	h.env.Deps.Integr.SetPlatformCredentials(config.PlatformCredentials{Stripe: config.StripeAccount{SecretKey: secretKey,
		ConnectWebhookSecret: connectWebhookSecret, PublishableKey: publishableKey}})
}

var refCounter int

func (h *harness) request(amountMinor int64, cur, provider string) contracts.PaymentRequest {
	refCounter++
	return contracts.PaymentRequest{Purpose: contracts.PaymentPurposeOrderPrepayment, RefType: "checkout.session", RefID: uuid.New(),
		Amount: money.New(amountMinor, cur), Description: "Order", Customer: contracts.PaymentCustomer{Name: "Rahim", Phone: "+8801711500001", Email: "r@shop.test"},
		ReturnURL: "https://shop.test/thanks", CancelURL: "https://shop.test/cart", Provider: provider,
		IdempotencyKey: fmt.Sprintf("test-%d-%s", refCounter, uuid.NewString()[:8])}
}

// simToken extracts the TEST page token from a simulator next-action URL.
func simToken(t *testing.T, na contracts.PaymentNextAction) string {
	t.Helper()
	i := strings.Index(na.URL, payment.SimPagePath)
	if na.Type != contracts.PaymentNextRedirect || i < 0 {
		t.Fatalf("next action is not a simulator page: %+v", na)
	}
	return na.URL[i+len(payment.SimPagePath):]
}

// complete drives the TEST page like the checkout app does and returns the page view.
func (h *harness) complete(t *testing.T, tok, outcome string) payments.SimPage {
	t.Helper()
	rec := h.do(t, "POST", "/public/v1/payments/sim/"+tok+"/complete", "", map[string]string{"outcome": outcome})
	testkit.Status(t, rec, 200)
	return testkit.JSON[payments.SimPage](t, rec)
}

func (h *harness) attempt(t *testing.T, tenant, id uuid.UUID) payments.AttemptDetail {
	t.Helper()
	rec := h.do(t, "GET", "/v1/payments/attempts/"+id.String(), h.owner(t, tenant), nil)
	testkit.Status(t, rec, 200)
	return testkit.JSON[payments.AttemptDetail](t, rec)
}

// events returns the payloads of every outbox event of type typ for tenant.
func (h *harness) events(t *testing.T, tenant uuid.UUID, typ string) []map[string]any {
	t.Helper()
	var out []map[string]any
	err := h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(h.ctx, `SELECT data FROM platform.outbox WHERE type = $1 AND tenant_id = $2 ORDER BY occurred_at, created_at, id`, typ, tenant)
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
			_ = json.Unmarshal(raw, &m)
			out = append(out, m)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (h *harness) count(t *testing.T, tenant uuid.UUID, q string, args ...any) int {
	t.Helper()
	var n int
	if err := h.env.DB.InTenantReadTx(h.ctx, tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, q, args...).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

func redirectQuery(t *testing.T, rec *httptest.ResponseRecorder) (string, url.Values) {
	t.Helper()
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("want 303, got %d: %s", rec.Code, rec.Body.String())
	}
	u, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return u.Scheme + "://" + u.Host + u.Path, u.Query()
}

// returnPath turns a simulator redirect URL (absolute, on return_base_url) into a router path.
func returnPath(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(u.Path, "/public/v1/payments/return/") {
		t.Fatalf("not a payments return URL: %s", raw)
	}
	if u.RawQuery != "" {
		return u.Path + "?" + u.RawQuery
	}
	return u.Path
}

func problem(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if rec.Code != status || testkit.ProblemCode(rec) != code {
		t.Fatalf("want %d %s, got %d %s: %s", status, code, rec.Code, testkit.ProblemCode(rec), rec.Body.String())
	}
}

func eventually(t *testing.T, fn func() bool) {
	t.Helper()
	for i := 0; i < 50; i++ {
		if fn() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met")
}
