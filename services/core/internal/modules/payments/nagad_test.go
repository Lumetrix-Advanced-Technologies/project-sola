package payments_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// TestNagadIsNotAShopperRail: founders, 2026-12-07 — "Nagad only for our subscriptions". Nagad collects Owletly's own
// invoices (billing, Flow A) and is no longer a checkout provider anywhere (it was a first-class Bangladesh provider
// from 2026-12-02): not listed, not enableable, no payment can start with it, and the 0006 migration removes it from
// every stored providers_enabled.
func TestNagadIsNotAShopperRail(t *testing.T) {
	h := newHarness(t)
	bd, au := h.tenant(t, "BD"), h.tenant(t, "AU")

	// no kill flag of a provider nobody can use
	for _, f := range h.mod.Manifest().Flags {
		if f.Key == "payments.provider.nagad.enabled" {
			t.Fatalf("payments still declares %s", f.Key)
		}
	}
	for _, tid := range []uuid.UUID{bd, au} {
		list := testkit.JSON[providersResp](t, h.do(t, "GET", "/v1/payments/providers", h.owner(t, tid), nil))
		for _, p := range list.Data {
			if p.Name == "nagad" {
				t.Fatalf("nagad listed: %+v", p)
			}
		}
	}
	for _, tid := range []uuid.UUID{bd, au} {
		owner := h.owner(t, tid)
		testkit.Problem(t, h.do(t, "POST", "/v1/payments/providers/nagad/enable", owner, nil), 404, "not_found") // no such checkout provider
		testkit.Problem(t, h.do(t, "PUT", "/v1/payments/settings", owner, map[string]any{"providers_enabled": []string{"nagad"}}), 422, "provider_unavailable")
	}
	_, err := h.port.CreatePayment(h.ctx, bd, h.request(50000, "BDT", "nagad"))
	if !errors.Is(err, contracts.ErrProviderUnavailable) || apperr.From(err).Meta["reason"] != contracts.PaymentReasonNotInPack {
		t.Fatalf("a Nagad payment started: %v", err)
	}

	// the migration's clean-up: a layer stored before 2026-12-07 loses "nagad", keeps the rest; idempotent
	must.NoErr(t, h.env.DB.InPlatformTx(h.ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(h.ctx, `INSERT INTO platform.module_settings (module_id, tenant_id, data) VALUES ('payments', $1, '{"providers_enabled": ["bkash", "nagad"]}')
			ON CONFLICT (module_id, tenant_id) DO UPDATE SET data = EXCLUDED.data`, bd)
		return err
	}))
	var changed, again int
	var left string
	must.NoErr(t, h.env.DB.InPlatformTx(h.ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(h.ctx, `SELECT payments.remove_nagad_from_checkout()`).Scan(&changed); err != nil {
			return err
		}
		if err := tx.QueryRow(h.ctx, `SELECT payments.remove_nagad_from_checkout()`).Scan(&again); err != nil {
			return err
		}
		return tx.QueryRow(h.ctx, `SELECT (data -> 'providers_enabled')::text FROM platform.module_settings WHERE module_id = 'payments' AND tenant_id = $1`, bd).Scan(&left)
	}))
	if changed != 1 || again != 0 || left != `["bkash"]` {
		t.Fatalf("clean-up changed %d then %d, left %s", changed, again, left)
	}
}
