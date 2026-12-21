package ops_test

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/ops"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Manifest-only stand-ins of payments and billing that declare the contingency's flags and billing's counsel setting
// (ops reads them generically; it never imports another module).
type contPayments struct{}

func (contPayments) Manifest() module.Manifest {
	fl := []module.FlagSpec{{Key: "payments.bd_card_contingency"}, {Key: "payments.live_mode"}}
	for _, p := range []string{"bkash", "nagad", "sslcommerz", "stripe"} {
		fl = append(fl, module.FlagSpec{Key: "payments.provider." + p + ".enabled", Default: true})
	}
	return module.Manifest{ID: "payments", Product: "platform", Name: "online payments", Tagline: "test", Color: "#1C1917", Version: "0.1.0",
		Tier: module.TierCore, Flags: fl}
}
func (contPayments) Migrations() fs.FS                        { return nil }
func (contPayments) Init(context.Context, *module.Deps) error { return nil }

type contBilling struct{}

func (contBilling) Manifest() module.Manifest {
	return module.Manifest{ID: "billing", Product: "platform", Name: "owletly billing", Tagline: "test", Color: "#1C1917", Version: "0.2.0",
		Tier: module.TierPlatform, Flags: []module.FlagSpec{{Key: "billing.bd_card_contingency"}, {Key: "billing.live_mode"},
			{Key: "billing.provider.bkash.enabled", Default: true}, {Key: "billing.provider.nagad.enabled", Default: true},
			{Key: "billing.suspend_on_nonpayment", Default: true}},
		Settings: module.SettingsSpec{Schema: map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
			"bd_card_contingency_counsel_cleared": map[string]any{"type": "boolean"},
			"mode":                                map[string]any{"type": "string", "enum": []any{"test", "live"}},
		}}, Defaults: map[string]any{"bd_card_contingency_counsel_cleared": false, "mode": "test"}}}
}
func (contBilling) Migrations() fs.FS                        { return nil }
func (contBilling) Init(context.Context, *module.Deps) error { return nil }

const counselWarning = "Counsel gate (D-586): … legal §8 Q14, decision report P1-16 …"

// contBillingPort answers the subscription, the counsel gate (live is set by the test; cleared is billing's setting)
// and billing's side of the panel.
type contBillingPort struct {
	contracts.Billing
	h    *harness
	mu   sync.Mutex
	live bool
	subs map[uuid.UUID]contracts.SubscriptionSummary
}

func (b *contBillingPort) Subscription(_ context.Context, tid uuid.UUID) (contracts.SubscriptionSummary, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if s, ok := b.subs[tid]; ok {
		return s, nil
	}
	return contracts.SubscriptionSummary{Plan: "growth", Status: contracts.SubscriptionTrialing, Rail: "bkash"}, nil
}

func (b *contBillingPort) CardContingencyGate(ctx context.Context) (bool, bool, string, error) {
	eff, err := b.h.Deps.Settings.Effective(ctx, uuid.Nil, "billing")
	if err != nil {
		return false, false, counselWarning, err
	}
	cleared, _ := eff["bd_card_contingency_counsel_cleared"].(bool)
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.live, cleared, counselWarning, nil
}

func (b *contBillingPort) CardContingencyDetail(context.Context) (map[string]any, error) {
	return map[string]any{"currency": "USD", "holder": "lumetrix", "card_rail_workspaces": 1,
		"platform_credentials": map[string]bool{"bkash": true, "nagad": true, "stripe": true}}, nil
}

type contPaymentsPort struct{ contracts.Payments }

func (contPaymentsPort) ListProviders(context.Context, uuid.UUID) ([]contracts.PaymentProviderStatus, error) {
	return []contracts.PaymentProviderStatus{
		{Name: "bkash", Available: true, Enabled: false, Ready: true, Reason: contracts.PaymentReasonKilled},
		{Name: "nagad", Available: true, Enabled: true, Ready: true},
		{Name: "sslcommerz", Available: true, Enabled: true, Ready: false, Reason: contracts.PaymentReasonCredentialsMissing, Methods: []string{"card"}},
	}, nil
}

func newContingencyHarness(t *testing.T) (*harness, *contBillingPort) {
	t.Helper()
	h := newHarness(t, contPayments{}, contBilling{})
	b := &contBillingPort{h: h, subs: map[uuid.UUID]contracts.SubscriptionSummary{}}
	ports.Replace[contracts.Billing](h.Deps.Ports, b)
	ports.Replace[contracts.Payments](h.Deps.Ports, contPaymentsPort{})
	return h, b
}

func switchOf(p ops.ContingencyPanel, key string) ops.ContingencySwitch {
	for _, s := range p.Switches {
		if s.Key == key {
			return s
		}
	}
	return ops.ContingencySwitch{}
}

func (h *harness) panel(t *testing.T, query, token string) ops.ContingencyPanel {
	t.Helper()
	return decode[ops.ContingencyPanel](t, h.do(t, "GET", "/ops/v1/payments/contingency"+query, token, nil, http.StatusOK))
}

// One panel for the whole Bangladesh contingency: every switch globally and per workspace, the counsel gate, billing's
// side and the workspace's providers; switching goes through the existing audited flag endpoints.
func TestOpsContingencyPanel(t *testing.T) {
	h, b := newContingencyHarness(t)
	p := h.panel(t, "", h.admin)
	if len(p.Switches) != 11 || p.Runbook == "" || p.Tenant != nil {
		t.Fatalf("panel %+v", p)
	}
	for _, s := range p.Switches {
		if !s.Registered || s.Global != nil || s.Overrides == nil || len(s.Overrides) != 0 || s.Side == "" || s.Purpose == "" {
			t.Fatalf("switch %+v", s)
		}
	}
	if c := switchOf(p, "billing.bd_card_contingency"); c.Default || c.GlobalEffective || c.Kind != ops.SwitchContingency || c.Side != ops.SideSubscription || c.Provider != "stripe" {
		t.Fatalf("billing contingency %+v", c)
	}
	if c := switchOf(p, "payments.provider.sslcommerz.enabled"); !c.Default || c.Kind != ops.SwitchKill || c.Side != ops.SideShopper {
		t.Fatalf("sslcommerz kill %+v", c)
	}
	if p.Engaged.Shopper || p.Engaged.Subscription || len(p.Engaged.KilledGlobal) != 0 {
		t.Fatalf("dormant by default: %+v", p.Engaged)
	}
	if !p.Counsel.Available || p.Counsel.Live || p.Counsel.Blocked || p.Counsel.Warning != counselWarning ||
		p.Counsel.Setting != "billing.bd_card_contingency_counsel_cleared" {
		t.Fatalf("counsel %+v", p.Counsel)
	}
	if p.Billing["currency"] != "USD" || p.Billing["holder"] != "lumetrix" {
		t.Fatalf("billing side %+v", p.Billing)
	}

	// bKash rejects Owletly: kill it on both sides, turn on the shopper contingency globally and the subscription one for a
	// pilot workspace — through the ordinary audited flag endpoints
	bd := h.Tenant
	off, on := false, true
	for _, k := range []string{"payments.provider.bkash.enabled", "billing.provider.bkash.enabled"} {
		h.do(t, "PUT", "/ops/v1/flags/"+k, h.admin, map[string]any{"value": off, "reason": "bKash rejected Owletly"}, http.StatusOK)
	}
	h.do(t, "PUT", "/ops/v1/flags/payments.bd_card_contingency", h.admin, map[string]any{"value": on, "reason": "bKash rejected Owletly"}, http.StatusOK)
	h.do(t, "PUT", "/ops/v1/flags/billing.bd_card_contingency", h.admin,
		map[string]any{"value": on, "tenant_id": bd, "reason": "pilot"}, http.StatusOK)
	rows := h.auditRows(t, "ops.flag.set")
	var engaged map[string]any
	for _, r := range rows {
		if r.ResourceID == "billing.bd_card_contingency" {
			_ = json.Unmarshal(r.After, &engaged)
		}
	}
	if c, _ := engaged["counsel"].(map[string]any); c == nil || c["live"] != false || c["counsel_warning"] != nil {
		t.Fatalf("engagement audit %+v", engaged)
	}

	p = h.panel(t, "", h.admin)
	if !p.Engaged.Shopper || p.Engaged.Subscription || p.Engaged.SubscriptionTenants != 1 ||
		!slices.Equal(p.Engaged.KilledGlobal, []string{"payments.provider.bkash.enabled", "billing.provider.bkash.enabled"}) {
		t.Fatalf("engaged %+v", p.Engaged)
	}
	if c := switchOf(p, "billing.bd_card_contingency"); len(c.Overrides) != 1 || *c.Overrides[0].TenantID != bd || !c.Overrides[0].Enabled || c.GlobalEffective {
		t.Fatalf("pilot override %+v", c)
	}

	// one workspace: its switches, subscription (on the card rail) and Flow B providers; the read is audited
	b.mu.Lock()
	b.subs[bd] = contracts.SubscriptionSummary{Plan: "growth", Status: contracts.SubscriptionActive, Rail: "stripe", Collection: contracts.CollectionProviderManaged,
		Currency: "USD", Amount: money.New(3900, "USD"), LegalIssuer: "Lumetrix · Owletly team"}
	b.mu.Unlock()
	p = h.panel(t, "?tenant_id="+bd.String()+"&reason=contingency+check", h.admin)
	tn := p.Tenant
	if tn == nil || tn.TenantID != bd || !tn.Bangladesh || !tn.OnCardRail || tn.Subscription == nil || tn.Subscription.LegalIssuer != "Lumetrix · Owletly team" ||
		len(tn.PaymentProviders) != 3 || tn.PaymentProviders[2].Name != "sslcommerz" || tn.PaymentProviders[2].Reason != contracts.PaymentReasonCredentialsMissing {
		t.Fatalf("tenant side %+v", tn)
	}
	if c := switchOf(p, "billing.bd_card_contingency"); c.Tenant == nil || !*c.Tenant || c.TenantEffective == nil || !*c.TenantEffective {
		t.Fatalf("tenant switch %+v", c)
	}
	if c := switchOf(p, "payments.provider.bkash.enabled"); c.TenantEffective == nil || *c.TenantEffective {
		t.Fatalf("killed for the tenant too %+v", c)
	}
	if len(h.auditRows(t, "ops.tenant_data.viewed")) == 0 {
		t.Fatal("the tenant read must be audited")
	}
	h.do(t, "GET", "/ops/v1/payments/contingency?tenant_id="+ids.New().String(), h.admin, nil, http.StatusNotFound)
	h.do(t, "GET", "/ops/v1/payments/contingency?tenant_id=nope", h.admin, nil, http.StatusBadRequest)
}

// Only platform administrators read the panel; read-only operators read it but cannot switch anything.
func TestOpsContingencyAuthz(t *testing.T) {
	h, _ := newContingencyHarness(t)
	h.do(t, "GET", "/ops/v1/payments/contingency", "", nil, http.StatusUnauthorized)
	tenantTok := h.TokenFor(t, h.Tenant, ids.New(), "owner")
	h.do(t, "GET", "/ops/v1/payments/contingency", tenantTok, nil, http.StatusForbidden)
	support := ids.New()
	supportTok := h.adminToken(t, support, "support")
	h.do(t, "PATCH", "/ops/v1/modules/ops/settings", h.admin,
		map[string]any{"values": map[string]any{"read_only_operators": []string{support.String()}}}, http.StatusOK)
	h.panel(t, "", supportTok)
	rec := h.do(t, "PUT", "/ops/v1/flags/billing.bd_card_contingency", supportTok, map[string]any{"value": true}, http.StatusForbidden)
	if p := asProblem(t, rec); p.Code != "permission_denied" {
		t.Fatalf("read-only switch: %+v", p)
	}
	h.do(t, "PATCH", "/ops/v1/modules/billing/settings", supportTok,
		map[string]any{"values": map[string]any{"bd_card_contingency_counsel_cleared": true}, "reason": "x"}, http.StatusForbidden)
}

// In live mode the subscription contingency is refused unless counsel cleared it: the refusal shows the counsel
// warning, is logged and audited, and changes nothing; clearance needs a reason; then engaging is allowed and its audit
// record carries the warning. Switching it OFF is always allowed.
func TestOpsContingencyLiveModeNeedsCounselClearance(t *testing.T) {
	h, b := newContingencyHarness(t)
	b.mu.Lock()
	b.live = true
	b.mu.Unlock()
	if p := h.panel(t, "", h.admin); !p.Counsel.Live || !p.Counsel.Blocked {
		t.Fatalf("counsel %+v", p.Counsel)
	}
	for _, body := range []map[string]any{{"value": true, "reason": "bKash rejected Owletly"}, {"value": true, "tenant_id": h.Tenant}} {
		rec := h.do(t, "PUT", "/ops/v1/flags/billing.bd_card_contingency", h.admin, body, http.StatusUnprocessableEntity)
		if p := asProblem(t, rec); p.Code != "counsel_not_cleared" || !strings.Contains(p.Detail, "P1-16") {
			t.Fatalf("refusal %+v", p)
		}
	}
	if n := len(h.auditRows(t, "ops.flag.refused")); n != 2 {
		t.Fatalf("refusals audited: %d", n)
	}
	if c := switchOf(h.panel(t, "", h.admin), "billing.bd_card_contingency"); c.Global != nil || c.GlobalEffective || len(c.Overrides) != 0 {
		t.Fatalf("a refused switch changed: %+v", c)
	}
	// switching it off (or clearing) is never blocked; other flags are unaffected
	h.do(t, "PUT", "/ops/v1/flags/billing.bd_card_contingency", h.admin, map[string]any{"value": false}, http.StatusOK)
	h.do(t, "PUT", "/ops/v1/flags/payments.bd_card_contingency", h.admin, map[string]any{"value": true}, http.StatusOK)

	// counsel's clearance needs a reason (audited with it)
	rec := h.do(t, "PATCH", "/ops/v1/modules/billing/settings", h.admin,
		map[string]any{"values": map[string]any{"bd_card_contingency_counsel_cleared": true}}, http.StatusBadRequest)
	if p := asProblem(t, rec); len(p.Errors) == 0 || p.Errors[0].Field != "reason" {
		t.Fatalf("clearance without a reason: %+v", p)
	}
	h.do(t, "PATCH", "/ops/v1/modules/billing/settings", h.admin, map[string]any{"values": map[string]any{"bd_card_contingency_counsel_cleared": true},
		"reason": "Counsel's written advice of 2026-12-20 (ref. L-14)"}, http.StatusOK)
	if p := h.panel(t, "", h.admin); !p.Counsel.CounselCleared || p.Counsel.Blocked {
		t.Fatalf("cleared %+v", p.Counsel)
	}
	h.do(t, "PUT", "/ops/v1/flags/billing.bd_card_contingency", h.admin, map[string]any{"value": true, "reason": "bKash rejected Owletly"}, http.StatusOK)
	var after map[string]any
	for _, r := range h.auditRows(t, "ops.flag.set") {
		if r.ResourceID == "billing.bd_card_contingency" {
			_ = json.Unmarshal(r.After, &after)
		}
	}
	if c, _ := after["counsel"].(map[string]any); c == nil || c["live"] != true || c["counsel_cleared"] != true || c["counsel_warning"] != counselWarning {
		t.Fatalf("live engagement audit %+v", after)
	}
	if p := h.panel(t, "", h.admin); !p.Engaged.Subscription {
		t.Fatalf("engaged %+v", p.Engaged)
	}
}
