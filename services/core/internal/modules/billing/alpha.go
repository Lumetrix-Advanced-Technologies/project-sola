package billing

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// The end of the internal alpha (`owletly alpha graduate`, platform/alpha; kb/runbooks/alpha.md).

// LiveGates implements module.LiveGater: Owletly's own subscriptions are collected for real only with billing's
// live mode (setting mode=live AND flag billing.live_mode, ADR-0021) and the team's collection account for the
// Bangladesh rail — bKash or Nagad (Nagad only for Owletly's own subscriptions, founders 2026-12-07). The issuer and
// the Stripe account are reported, not blocking (international sales come later, P3-03).
func (m *Module) LiveGates(ctx context.Context) []module.LiveGate {
	s := m.svc
	cfg, err := s.settings(ctx)
	if err != nil {
		return []module.LiveGate{{Key: "billing.settings", Module: ModuleID, Title: "Billing settings", Blocking: true, Detail: err.Error()}}
	}
	live := s.live(ctx)
	g := []module.LiveGate{{Key: "billing.live_mode", Module: ModuleID, Title: "Billing collects for real (mode live + flag billing.live_mode)",
		OK: live && cfg.Mode == ModeLive, Blocking: true,
		Detail: "set billing's mode to live and switch on flag billing.live_mode once a sandbox run of the collecting rail is recorded"}}
	var ready []string
	for _, p := range []string{payment.NameBkash, payment.NameNagad} {
		if cfg.credentialsComplete(p) {
			ready = append(ready, p)
		}
	}
	coll := module.LiveGate{Key: "billing.bd_collection_account", Module: ModuleID, Title: "A Bangladesh collection account for Owletly's subscriptions",
		OK: len(ready) > 0, Blocking: true}
	if coll.OK {
		coll.Detail = "credentials complete: " + strings.Join(ready, ", ")
	} else {
		coll.Detail = "enter the team's bKash or Nagad merchant credentials in billing's settings (ops)"
	}
	issuer := cfg.issuer("bkash")
	g = append(g, coll,
		module.LiveGate{Key: "billing.bd_issuer_registration", Module: ModuleID, Title: "The Bangladesh issuer's tax registration (BIN) on invoices",
			OK: !issuer.TaxRegistered || issuer.registrationID() != "", Blocking: false,
			Detail: "a VAT-registered issuer prints its BIN on Mushak-6.3 invoices; set issuer_bd.registration_id (or tax_registered=false)"},
		module.LiveGate{Key: "billing.stripe_account", Module: ModuleID, Title: "Stripe account for international subscriptions",
			OK: cfg.credentialsComplete(payment.NameStripe), Blocking: false, Detail: "needed only for workspaces outside Bangladesh"})
	return g
}

// PurgeAlpha implements module.AlphaPurger: with every workspace (and so every invoice) gone, the invoice number
// series restart (Mushak-6.3 numbers must be gapless: the first real invoice is OWL-BD-<year>-000001) and the tax
// rates billing created at the payment simulator are dropped.
func (m *Module) PurgeAlpha(ctx context.Context, dryRun bool) (map[string]int64, error) {
	out := map[string]int64{}
	err := m.svc.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		var invoices int64
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM billing.invoices`).Scan(&invoices); err != nil {
			return err
		}
		out["invoices_left"] = invoices
		if dryRun {
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM billing.invoice_sequences`).Scan(&invoices); err != nil {
				return err
			}
			out["invoice_sequences"] = invoices
			var rates int64
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM billing.provider_tax_rates WHERE mode = 'simulator'`).Scan(&rates); err != nil {
				return err
			}
			out["simulator_tax_rates"] = rates
			return nil
		}
		tag, err := tx.Exec(ctx, `DELETE FROM billing.invoice_sequences WHERE NOT EXISTS (SELECT 1 FROM billing.invoices)`)
		if err != nil {
			return err
		}
		out["invoice_sequences"] = tag.RowsAffected()
		if tag, err = tx.Exec(ctx, `DELETE FROM billing.provider_tax_rates WHERE mode = 'simulator'`); err != nil {
			return err
		}
		out["simulator_tax_rates"] = tag.RowsAffected()
		return nil
	})
	return out, err
}
