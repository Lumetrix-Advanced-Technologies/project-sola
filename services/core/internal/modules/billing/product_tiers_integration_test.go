package billing

import (
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// contracts.ProductTiers (public beta C3: the autopilot's "act" mode is for the ERP tier and above, D-1681): the tiers a
// workspace holds, derived without writing — the Free starts without a paid plan, the alpha's top plans, a tier an
// operator set, and the tiers bought: owlERP's ERP plan alone, the Business bundle (ERP) and Business Pro (ERP Pro).
func TestProductTiersFollowTheSubscription(t *testing.T) {
	h := newHarness(t)
	b, err := ports.Get[contracts.Billing](h.env.Deps.Ports)
	if err != nil {
		t.Fatal(err)
	}
	pt, ok := b.(contracts.ProductTiers)
	if !ok {
		t.Fatalf("billing's port %T does not provide ProductTiers", b)
	}
	fresh := h.tenant("BD", "BDT") // no subscription row yet: the Free starts
	got, err := pt.ProductTiers(h.ctx, fresh)
	if err != nil || got["erp"] != "erp_free" || got["edu"] != "edu_free" {
		t.Fatalf("a workspace without a subscription: %v %v", got, err)
	}
	n := -1
	if err := h.env.DB.InTenantReadTx(h.ctx, fresh, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT count(*) FROM billing.workspace_tiers WHERE tenant_id=$1`, fresh).Scan(&n)
	}); err != nil || n != 0 {
		t.Fatalf("ProductTiers wrote %d workspace_tiers rows (%v): it only reads", n, err)
	}

	alpha := h.tenant("BD", "BDT")
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionSetPlan, &alpha, `{"plan_code":"alpha"}`)); err != nil {
		t.Fatal(err)
	}
	if got, err := pt.ProductTiers(h.ctx, alpha); err != nil || got["erp"] != "erp_pro" {
		t.Fatalf("the alpha holds the top plans: %v %v", got, err)
	}

	op := h.tenant("BD", "BDT")
	if _, err := h.runAs("op-ana", ActionSetTiers, &op, map[string]any{"tiers": []string{"erp"}, "reason": "beta tester"}); err != nil {
		t.Fatal(err)
	}
	if got, err := pt.ProductTiers(h.ctx, op); err != nil || got["erp"] != "erp" {
		t.Fatalf("an operator's tier is kept: %v %v", got, err)
	}

	// bought on the card rail: the tiers start once the checkout is paid
	for _, c := range []struct {
		name  string
		tiers []string
		want  map[string]string
	}{
		{"the ERP plan alone", []string{"erp"}, map[string]string{"erp": "erp"}},
		{"the Business bundle", []string{"keeper", "erp", "connect"}, map[string]string{"erp": "erp", "keeper": "keeper", "connect": "connect"}},
		{"the Business Pro bundle", []string{"keeper_pro", "erp_pro", "connect_pro"},
			map[string]string{"erp": "erp_pro", "keeper": "keeper_pro", "connect": "connect_pro"}},
	} {
		au := h.tenant("AU", "AUD")
		if _, err := h.mod.RunAction(h.ctx, actionCall(ActionSetPlan, &au, `{"plan_code":"free"}`)); err != nil {
			t.Fatal(err)
		}
		if got, err := pt.ProductTiers(h.ctx, au); err != nil || got["erp"] != "erp_free" {
			t.Fatalf("%s: before the purchase %v %v", c.name, got, err)
		}
		res := testkit.JSON[ModulesResult](t, h.do("POST", "/v1/billing/subscription/modules", h.token(au), map[string]any{"tiers": c.tiers}))
		if res.NextAction.Type != NextRedirect {
			t.Fatalf("%s: %+v", c.name, res)
		}
		h.complete(payment.NameStripe, res.NextAction.URL, payment.OutcomeApprove)
		got, err := pt.ProductTiers(h.ctx, au)
		if err != nil {
			t.Fatal(err)
		}
		for product, tier := range c.want {
			if got[product] != tier {
				t.Fatalf("%s: %s holds %q, want %q (%v)", c.name, product, got[product], tier, got)
			}
		}
	}
}
