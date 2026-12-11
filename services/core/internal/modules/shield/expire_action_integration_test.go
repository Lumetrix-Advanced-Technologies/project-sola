package shield_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/payments"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// TestExpireAdvancesAction: the ops action shield.expire_advances is the dev/test time lever of the advance deadline
// (the E2E suite drives "expiry → advance_fee_expired_action" with it, as it drives payments.expire_attempts and
// billing.run_dunning): an as_of before the deadline changes nothing; past it the last look cancels the open payments
// attempt and the configured action applies (manual review), exactly once; order_id restricts it.
func TestExpireAdvancesAction(t *testing.T) {
	h := newPayHarness(t)
	mod := findShield(t, h.harness)
	tid := h.env.Tenant
	o, token := h.advanceOrder(t, "+8801711000513", 150000, 12000)
	other, _ := h.advanceOrder(t, "+8801711000523", 150000, 12000)
	start := h.payWith(t, token, "")
	v := h.view(t, o.ID)
	if v.Verification.AdvanceDueAt == nil {
		t.Fatal("no advance deadline")
	}
	due := *v.Verification.AdvanceDueAt
	run := func(asOf time.Time, order uuid.UUID) map[string]any {
		t.Helper()
		in := map[string]any{"as_of": asOf.UTC().Format(time.RFC3339)}
		if order != uuid.Nil {
			in["order_id"] = order
		}
		res, err := mod.RunAction(h.ctx, actionCall(shield.ActExpireAdvances, &tid, in))
		if err != nil {
			t.Fatalf("expire_advances as of %s: %v", asOf, err)
		}
		h.settle(t)
		return res.(map[string]any)
	}

	if res := run(due.Add(-time.Minute), uuid.Nil); res["expired"] != 0 {
		t.Fatalf("before the deadline: %+v", res)
	}
	if v := h.view(t, o.ID); v.Verification.State != shield.StAwaitingPayment {
		t.Fatalf("before the deadline the advance is %s", v.Verification.State)
	}
	if a, _ := h.pay.GetAttempt(h.ctx, tid, *start.AttemptID); !contracts.PaymentStatusOpen(a.Status) {
		t.Fatalf("the shopper's attempt was closed before the deadline: %s", a.Status)
	}

	res := run(due.Add(time.Minute), o.ID) // one order only
	if res["expired"] != 1 {
		t.Fatalf("past the deadline: %+v", res)
	}
	if a, _ := h.pay.GetAttempt(h.ctx, tid, *start.AttemptID); a.Status != contracts.PaymentCancelled {
		t.Fatalf("the open attempt at the deadline: %s", a.Status)
	}
	v = h.view(t, o.ID)
	if st := h.orders.status(o.ID); st != contracts.StatusAdvanceRequired || v.Verification.State != shield.StManualReview || v.Advances[0].Status != shield.PayExpired {
		t.Fatalf("expired: order %s state %s advance %s", st, v.Verification.State, v.Advances[0].Status)
	}
	if ov := h.view(t, other.ID); ov.Verification.State != shield.StAwaitingPayment {
		t.Fatalf("order_id restricts the action: the other advance is %s", ov.Verification.State)
	}
	if res := run(due.Add(time.Minute), o.ID); res["expired"] != 0 { // idempotent
		t.Fatalf("second run: %+v", res)
	}
	if exp := h.outbox(t, tid, shield.EvAdvanceExpired); len(exp) != 1 || exp[0]["action"] != "manual_review" {
		t.Fatalf("expired events %+v", exp)
	}
}

// TestExpireAdvancesActionRefusesAsOfInProduction: the time lever moves "now" only outside production.
func TestExpireAdvancesActionRefusesAsOfInProduction(t *testing.T) {
	env := testkit.NewWith(t, []module.Module{shield.New(), payments.New()},
		[]testkit.Option{testkit.WithConfig(func(c *config.Config) { c.Env = config.EnvProd })})
	h := &harness{env: env, ctx: context.Background()}
	tid := env.Tenant
	_, err := findShield(t, h).RunAction(h.ctx, actionCall(shield.ActExpireAdvances, &tid,
		map[string]any{"as_of": time.Now().Add(48 * time.Hour).UTC().Format(time.RFC3339)}))
	if !apperr.HasCode(err, "as_of_not_allowed") {
		t.Fatalf("as_of in production: %v", err)
	}
	// without as_of it runs (nothing is due)
	res, err := findShield(t, h).RunAction(h.ctx, actionCall(shield.ActExpireAdvances, &tid, map[string]any{}))
	if err != nil || res.(map[string]any)["expired"] != 0 {
		t.Fatalf("expire now in production: %+v %v", res, err)
	}
}

// TestExpireAdvancesActionAsOfOnADisposableProductionCopy: the lever runs on the rehearsal / E2E copy of the production
// stack (prod + simulator on a reserved test domain, config.Disposable), never in live mode.
func TestExpireAdvancesActionAsOfOnADisposableProductionCopy(t *testing.T) {
	for _, tc := range []struct {
		mode string
		want string
	}{{config.ModeSimulator, ""}, {config.ModeLive, "as_of_not_allowed"}} {
		env := testkit.NewWith(t, []module.Module{shield.New(), payments.New()}, []testkit.Option{
			testkit.WithConfig(func(c *config.Config) {
				c.Env, c.Alpha, c.PublicBaseURL = config.EnvProd, true, "https://pay.owletly.test"
			}),
			testkit.WithIntegrationsMode(tc.mode)})
		h := &harness{env: env, ctx: context.Background()}
		tid := env.Tenant
		res, err := findShield(t, h).RunAction(h.ctx, actionCall(shield.ActExpireAdvances, &tid,
			map[string]any{"as_of": time.Now().Add(48 * time.Hour).UTC().Format(time.RFC3339)}))
		if tc.want == "" && (err != nil || res.(map[string]any)["expired"] != 0) {
			t.Fatalf("%s: as_of on a disposable copy: %+v %v", tc.mode, res, err)
		}
		if tc.want != "" && !apperr.HasCode(err, tc.want) {
			t.Fatalf("%s: as_of: %v, want %s", tc.mode, err, tc.want)
		}
	}
}
