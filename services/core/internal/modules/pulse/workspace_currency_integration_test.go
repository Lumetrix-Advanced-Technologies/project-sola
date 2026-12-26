package pulse_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/pulse"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// fakeWorkspace stands in for identity's contracts.Workspace (embedded: a new method panics instead of compiling
// silently).
type fakeWorkspace struct {
	contracts.Workspace
	currency string
}

func (f fakeWorkspace) Profile(_ context.Context, tenantID uuid.UUID) (contracts.WorkspaceProfile, error) {
	return contracts.WorkspaceProfile{TenantID: tenantID, Currency: f.currency, Pack: countrypack.ForTenant("AU", f.currency)}, nil
}

// E2E (TestPaymentsInternational): every order event of an Australian workspace failed in pulse with
// fx_rate_missing (no AUD→BDT rate) and was retried until dead-lettered, because the reporting currency was BDT for
// every workspace. It now follows the workspace's currency unless an operator set reporting_currency.
func TestReportingCurrencyFollowsTheWorkspace(t *testing.T) {
	h := newHarness(t)
	ports.Replace[contracts.Workspace](h.env.Deps.Ports, fakeWorkspace{currency: "AUD"})
	o := newOrder(h.at(2, 0), 9500, 0, 3000)
	o.Lines = nil
	h.emit("sales.order.created", o.ID.String(), withCurrency(o.nextPayload("draft", nil), "AUD"), h.at(2, 0))
	h.emit("sales.order.pending_verification", o.ID.String(), withCurrency(o.nextPayload("pending_verification", nil), "AUD"), h.at(2, 1))
	e := testkit.StatusJSON[map[string]any](t, h.get("/orders/"+o.ID.String()+"/economics"), 200)
	if e["currency"] != "AUD" || e["total_minor"] != float64(9500) {
		t.Fatalf("AUD order economics: %+v", e)
	}

	// an operator's reporting_currency still wins (the workspace's AUD orders then need an AUD rate)
	tid := h.tid
	_, err := h.env.Deps.Settings.Set(context.Background(), &tid, pulse.ModuleID, map[string]any{"reporting_currency": "USD",
		"fx_rates": map[string]any{"AUD": "0.65"}}, "test")
	must.NoErr(t, err)
	ov := testkit.StatusJSON[map[string]any](t, h.get("/overview?from="+h.day(3)+"&to="+h.day(0)), 200)
	if ov["currency"] != "USD" {
		t.Fatalf("overview currency %v, want the operator's USD", ov["currency"])
	}
}

func withCurrency(p map[string]any, cur string) map[string]any {
	p["currency"] = cur
	return p
}
