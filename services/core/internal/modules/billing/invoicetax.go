package billing

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/taxpack"
)

// Applying the tax decision (tax.go) to invoices, provider-managed checkouts and the plan list.

// providerInvoice is a provider-managed invoice being mirrored (Stripe Billing applied the tax).
type providerInvoice struct {
	ID  string
	Tax *payment.InvoiceTax
}

// errTaxReview refuses a plan purchase the tax rules hold for an operator's review.
func errTaxReview(reason string) error {
	return apperr.Unprocessable("tax_review_required", reason)
}

// errTaxProfile refuses a plan purchase whose tax invoice needs buyer details the workspace has not given.
func errTaxProfile(missing []string, title string) error {
	return apperr.Unprocessable("tax_profile_required",
		fmt.Sprintf("the %s for this purchase must show your %s: add them in Billing → Tax details (PUT /v1/billing/tax-profile) and try again",
			strings.ToLower(orStr(title, "invoice")), strings.Join(missing, ", "))).WithMeta("missing", missing)
}

// decision is the tax decision for an invoice of the transition's tenant (profile read in the transaction).
// contingency: the subscription is on the Bangladesh card contingency (Subscription.Contingency, D-586).
func (t *txn) decision(rail, currency string, contingency bool) (taxDecision, error) {
	if t.customerErr != nil {
		return taxDecision{}, t.customerErr
	}
	if t.taxRegErr != nil {
		return taxDecision{}, t.taxRegErr
	}
	prof, _, err := t.s.st.taxProfile(t.ctx, t.tx, t.tid, false)
	if err != nil {
		return taxDecision{}, err
	}
	return decideTax(t.cfg, t.taxReg, taxInput{Rail: rail, CustomerCountry: t.customer.Pack.Country, CustomerName: t.customer.Name,
		Currency: currency, Profile: prof, On: t.now, CardContingency: contingency})
}

// applyTax taxes an invoice being issued (lines, net, tax, total, VAT withheld at source, snapshot). contingency:
// the invoice belongs to a subscription on the Bangladesh card contingency.
func (t *txn) applyTax(inv *Invoice, contingency, strict bool, provider *providerInvoice) error {
	dec, err := t.decision(inv.Rail, inv.Currency, contingency)
	if provider != nil {
		applyProviderTax(inv, dec, err, provider)
		return nil
	}
	if err != nil {
		return err
	}
	if strict && dec.Hold {
		return errTaxReview(dec.HoldReason)
	}
	lines, net, tax, err := taxedLines(dec, inv.Lines)
	if err != nil {
		return err
	}
	inv.Lines, inv.NetMinor, inv.TaxMinor, inv.AmountMinor = lines, net, tax, net+tax
	dec.buyerDetails(inv.AmountMinor, inv.Currency)
	if strict && len(dec.Snap.BuyerDetailsMissing) > 0 {
		return errTaxProfile(dec.Snap.BuyerDetailsMissing, dec.Snap.Title)
	}
	if len(dec.Snap.BuyerDetailsMissing) > 0 {
		dec.Snap.Warnings = append(dec.Snap.Warnings, "Buyer details required on this invoice are missing: "+strings.Join(dec.Snap.BuyerDetailsMissing, ", ")+".")
	}
	if dec.Withhold && tax > 0 {
		inv.VDSWithheldMinor, inv.VDSStatus = tax, VDSPending
	}
	inv.TaxStatus, inv.Tax = dec.Snap.Status, dec.Snap
	return nil
}

// applyProviderTax mirrors the tax a provider charged on its invoice; the expected decision only fills the
// snapshot (regime, code, parties) and flags a mismatch. A mirror never fails on tax.
func applyProviderTax(inv *Invoice, dec taxDecision, derr error, p *providerInvoice) {
	snap := dec.Snap
	if derr != nil {
		snap = InvoiceTax{Warnings: []string{"The expected tax could not be determined: " + apperr.From(derr).Message}}
	}
	expected := snap.Status == TaxComputed
	snap.Status = TaxProvider
	var tax int64
	if p.Tax != nil {
		tax = min(max(p.Tax.TaxMinor, 0), inv.AmountMinor)
		for _, l := range p.Tax.Lines {
			if l.TaxRateID != "" {
				snap.ProviderTaxRateIDs = append(snap.ProviderTaxRateIDs, l.TaxRateID)
			}
		}
	}
	if expected && snap.RateBps > 0 {
		_, want, err := taxpack.TaxOn(inv.AmountMinor, snap.RateBps, true, taxpack.RoundHalfUp)
		if err == nil && (want-tax > 1 || tax-want > 1) {
			snap.Warnings = append(snap.Warnings, fmt.Sprintf("The provider charged %s of tax; %s %s at %s would be %s. Check the subscription's tax rate.",
				fmtAmount(tax, inv.Currency), snap.TaxName, snap.Code, taxpack.PercentLabel(snap.RateBps), fmtAmount(want, inv.Currency)))
		}
	}
	if !expected && tax > 0 {
		snap.Warnings = append(snap.Warnings, "The provider charged tax although none was expected.")
	}
	inv.NetMinor, inv.TaxMinor, inv.TaxStatus, inv.Tax = inv.AmountMinor-tax, tax, TaxProvider, snap
	for i := range inv.Lines {
		inv.Lines[i].TaxCode, inv.Lines[i].TaxRateBps = snap.Code, snap.RateBps
		inv.Lines[i].GrossMinor, inv.Lines[i].TaxMinor, inv.Lines[i].NetMinor = inv.AmountMinor, tax, inv.AmountMinor-tax
	}
}

// --- decisions outside a transition (checkout on the Stripe rail, the plan list) ---------------------------------

// checkoutDecision decides the tax of a tenant's next invoice without issuing one. contingency: a checkout (or a
// subscription) on the Bangladesh card contingency (D-586).
func (s *service) checkoutDecision(ctx context.Context, cfg Settings, tenantID uuid.UUID, rail, currency string, contingency bool) (taxDecision, error) {
	prof, err := s.profile(ctx, tenantID)
	if err != nil {
		return taxDecision{}, err
	}
	reg, err := s.taxRegistry(ctx)
	if err != nil {
		return taxDecision{}, err
	}
	var p TaxProfile
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		p, _, err = s.st.taxProfile(ctx, tx, tenantID, false)
		return err
	})
	if err != nil {
		return taxDecision{}, err
	}
	return decideTax(cfg, reg, taxInput{Rail: rail, CustomerCountry: prof.Pack.Country, CustomerName: prof.Name, Currency: currency,
		Profile: p, On: s.now(), CardContingency: contingency})
}

// strictCheckout applies a plan purchase's refusals to a decision for a price (hold for review, missing buyer details).
func strictCheckout(dec *taxDecision, priceMinor int64, currency string) error {
	if dec.Hold {
		return errTaxReview(dec.HoldReason)
	}
	total := priceMinor
	if dec.Code != "" && !dec.Snap.Inclusive {
		if _, tax, err := taxpack.TaxOn(priceMinor, dec.Snap.RateBps, false, dec.Regime.Rounding.Mode); err == nil {
			total += tax
		}
	}
	dec.buyerDetails(total, currency)
	if len(dec.Snap.BuyerDetailsMissing) > 0 {
		return errTaxProfile(dec.Snap.BuyerDetailsMissing, dec.Snap.Title)
	}
	return nil
}

// taxLabel describes a catalog price's tax for the plan list ("includes VAT 15 %").
func taxLabel(dec taxDecision) string {
	switch {
	case dec.Code == "":
		return ""
	case dec.Snap.RateBps == 0:
		return dec.Snap.CodeName
	case dec.Snap.Inclusive:
		return fmt.Sprintf("includes %s %s", dec.Snap.TaxName, taxpack.PercentLabel(dec.Snap.RateBps))
	}
	return fmt.Sprintf("plus %s %s", dec.Snap.TaxName, taxpack.PercentLabel(dec.Snap.RateBps))
}

// providerTaxRateKey is Owletly's identity of a provider tax rate.
func providerTaxRateKey(dec taxDecision) string {
	basis := BasisExclusive
	if dec.Snap.Inclusive {
		basis = BasisInclusive
	}
	return fmt.Sprintf("%s:%s:%d:%s", dec.Regime.Code, dec.Code, dec.Snap.RateBps, basis)
}

// providerTaxRates is the TaxRateIDs a provider checkout carries for dec (providerTaxRate): none for an untaxed one.
func (s *service) providerTaxRates(ctx context.Context, p payment.Provider, tenantID uuid.UUID, dec taxDecision) ([]string, error) {
	id, err := s.providerTaxRate(ctx, p, tenantID, dec)
	if err != nil || id == "" {
		return nil, err
	}
	return []string{id}, nil
}

// providerTaxRate returns the provider tax rate id for a decision: reused from billing.provider_tax_rates, else
// created (TaxRates.EnsureTaxRate) and stored. Simulator rates live in memory only: never cached across restarts.
// Untaxed decisions need none ("").
func (s *service) providerTaxRate(ctx context.Context, p payment.Provider, tenantID uuid.UUID, dec taxDecision) (string, error) {
	if dec.Code == "" || dec.Snap.Status != TaxComputed {
		return "", nil
	}
	tr, ok := payment.AsTaxRates(p)
	if !ok {
		if dec.Snap.RateBps == 0 {
			return "", nil
		}
		return "", apperr.Unprocessable("tax_rates_not_supported", "the billing provider cannot charge "+dec.Snap.TaxName+" on subscriptions")
	}
	key, mode := providerTaxRateKey(dec), p.Mode()
	cache := mode != payment.ModeSimulator
	if cache {
		var id string
		err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT provider_id FROM billing.provider_tax_rates WHERE provider=$1 AND mode=$2 AND key=$3`,
				p.Name(), mode, key).Scan(&id)
		})
		switch {
		case err == nil:
			return id, nil
		case !errors.Is(err, pgx.ErrNoRows):
			return "", err
		}
	}
	idem, err := payment.IdempotencyKey(tenantID, payment.PurposeTaxRate, strings.NewReplacer(":", ".", "_", "-").Replace(key), 1, "")
	if err != nil {
		return "", err
	}
	r, err := tr.EnsureTaxRate(ctx, payment.TaxRateRequest{IdempotencyKey: idem, TenantID: tenantID, Key: key,
		DisplayName: orStr(dec.Snap.TaxName, "Tax"), Description: fmt.Sprintf("%s (%s %s), Owletly subscription", dec.Snap.CodeName, dec.Regime.Code, dec.Code),
		RateBps: dec.Snap.RateBps, Inclusive: dec.Snap.Inclusive, Country: dec.Regime.Country, TaxType: strings.ToLower(dec.Snap.TaxName)})
	if err != nil {
		return "", err
	}
	if !cache {
		return r.ID, nil
	}
	var id string
	err = s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO billing.provider_tax_rates (provider, mode, key, provider_id, created_at)
			VALUES ($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`, p.Name(), mode, key, r.ID, s.now()); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT provider_id FROM billing.provider_tax_rates WHERE provider=$1 AND mode=$2 AND key=$3`,
			p.Name(), mode, key).Scan(&id)
	})
	return id, err
}
