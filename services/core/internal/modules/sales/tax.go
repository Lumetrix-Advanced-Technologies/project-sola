package sales

// Country-locked tax in pricing (founders' request 2026-12-02; engine internal/platform/taxpack; regime and the
// merchant's declared registration through contracts.TaxRegimes, provided by books):
//
//   - the workspace's regime is chosen by its country only. vat_inclusive and default_tax_bps follow the regime
//     (BD and AU: tax-inclusive consumer prices; the declared status's default code) unless an operator set them;
//   - no tax is computed for UNCONFIGURED countries or for a merchant who declared a status that charges none
//     (below enlistment, not registered for GST): every catalog line is priced at 0 %;
//   - tax is rounded with the regime's rule (half up: the ATO's "0.5 cent up", BD per line in poisha);
//   - each line stores the regime's rate code (VAT15, GST10, VATEX, GST_FREE …) so AU orders never read "VAT".

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/taxpack"
)

// salesTax is the tenant's tax position for pricing (Settings.tax).
type salesTax struct {
	// Known is false when neither books (TaxRegimes) nor identity (Workspace) could name the regime: pricing then
	// keeps the legacy behaviour (settings only, banker's rounding, VAT<n> labels).
	Known  bool
	Regime taxpack.Regime
	Status string
	// Forbidden: no tax may be computed (UNCONFIGURED regime, or a declared status that charges no tax).
	Forbidden bool
	// ZeroCode labels the (0 %) lines of a configured regime whose declared status charges no tax: NO_TAX — such a
	// merchant makes no supply under the regime, never a GST-free / exempt one (C-AU-4) — or the status's own 0 %
	// default code (BD registered startup: VATEX). "" otherwise.
	ZeroCode string
	Warnings []string
}

// applyTax loads the tenant's regime into cfg and derives the regime defaults.
func (s *service) applyTax(ctx context.Context, tenantID uuid.UUID, cfg *Settings) {
	t := salesTax{}
	statusDefault := -1
	if tr, err := ports.Get[contracts.TaxRegimes](s.d.Ports); err == nil {
		if ws, err := tr.Workspace(ctx, tenantID); err == nil {
			t = salesTax{Known: true, Regime: ws.Regime, Status: ws.RegistrationStatus, Warnings: ws.Warnings,
				Forbidden: !ws.Configured || (ws.RegistrationStatus != "" && !ws.ChargesTax)}
			if ws.Configured && t.Forbidden {
				t.ZeroCode = "NO_TAX"
				if r, ok := ws.Regime.Rate(ws.DefaultSalesCode); ok && r.RateBps == 0 {
					t.ZeroCode = r.Code
				}
			}
			if ws.RegistrationStatus != "" {
				statusDefault = ws.DefaultSalesRateBps
			}
		} else {
			s.d.Log.Warn("sales: tax regime unavailable; pricing with settings only", "tenant_id", tenantID, "err", err)
		}
	}
	if !t.Known {
		if wsp, err := ports.Get[contracts.Workspace](s.d.Ports); err == nil {
			if p, err := wsp.Profile(ctx, tenantID); err == nil && p.Country != "" {
				r := taxpack.For(p.Country)
				t = salesTax{Known: true, Regime: r, Forbidden: !r.Configured(), Warnings: r.Warnings}
			}
		}
	}
	cfg.tax = t
	if !t.Known {
		return
	}
	if t.Regime.Configured() && !s.settingChosen(ctx, tenantID, "vat_inclusive") {
		cfg.VATInclusive = t.Regime.PricesInclusive
	}
	if statusDefault >= 0 && !s.settingChosen(ctx, tenantID, "default_tax_bps") {
		cfg.DefaultTaxBPS = int64(statusDefault)
	}
	if t.Forbidden {
		cfg.DefaultTaxBPS = 0
	}
}

// settingChosen reports whether an operator set a sales setting for the tenant or platform-wide.
func (s *service) settingChosen(ctx context.Context, tenantID uuid.UUID, key string) bool {
	for _, layer := range []*uuid.UUID{&tenantID, nil} {
		l, err := s.d.Settings.Get(ctx, layer, ModuleID)
		if err != nil {
			return true // cannot tell: keep the configured value
		}
		if v, ok := l[key]; ok && v != nil {
			return true
		}
	}
	return false
}

// roundingMode is the regime's rounding mode ("" = legacy banker's rounding when the regime is unknown).
func (t salesTax) roundingMode() string {
	if !t.Known {
		return ""
	}
	return t.Regime.Rounding.Mode
}

// rateCode labels a sales rate with the regime's code: the regime's own code for the rate (VAT15, VAT7_5, GST10,
// VATEX / GST_FREE for 0 %), else the regime's tax name and rate ("GST15"); UNCONFIGURED → NO_TAX; unknown regime →
// the legacy "VAT<n>".
func (t salesTax) rateCode(bp int64) string {
	if !t.Known {
		return taxCode(bp)
	}
	if !t.Regime.Configured() {
		if bp == 0 {
			return "NO_TAX"
		}
		return prefixedCode("TAX", bp)
	}
	if bp == 0 && t.ZeroCode != "" {
		return t.ZeroCode
	}
	if r, ok := t.Regime.CodeForRate(taxpack.ScopeSales, int(bp)); ok {
		return r.Code
	}
	return prefixedCode(strings.ToUpper(t.Regime.TaxName), bp)
}

// checkRate enforces the country lock on a newly priced catalog line: where the regime computes tax, the line's
// rate must be one of the regime's own sales rates (BD: 15 / 7.5 / 5 / 0 %; AU: 10 / 0 % — with operator overrides
// in force today). A product or default rate of another country (15 % in Australia, 10 % in Bangladesh) is refused
// with 422 tax_country_locked instead of being charged under an invented label ("GST15"). Unknown regimes keep the
// legacy behaviour; Forbidden regimes price at 0 % anyway. Stored lines keep the rate they were priced with.
func (t salesTax) checkRate(bp int64, sku, field string) error {
	if !t.Known || t.Forbidden || !t.Regime.Configured() || bp <= 0 {
		return nil
	}
	if _, ok := t.Regime.CodeForRate(taxpack.ScopeSales, int(bp)); ok {
		return nil
	}
	allowed := []string{}
	for _, r := range t.Regime.RatesFor(taxpack.ScopeSales) {
		if l := taxpack.PercentLabel(r.RateBps); !slices.Contains(allowed, l) {
			allowed = append(allowed, l)
		}
	}
	return apperr.Unprocessable("tax_country_locked",
		fmt.Sprintf("%s carries a tax rate of %s, which is not a %s rate in %s (%s): a workspace can only charge its own country's rates (%s). Change the product's tax rate or the sales default_tax_bps",
			sku, taxpack.PercentLabel(int(bp)), t.Regime.TaxName, t.Regime.Country, t.Regime.Code, strings.Join(allowed, ", "))).
		WithMeta("field", field).WithMeta("rate_bps", bp).WithMeta("regime", t.Regime.Code).WithMeta("country", t.Regime.Country)
}

// warnings are the regime's warnings for the console ([] when none).
func (t salesTax) warnings() []string {
	if t.Warnings == nil {
		return []string{}
	}
	return t.Warnings
}

// taxLabel is the tax's display name ("VAT", "GST", "" when not configured).
func (t salesTax) taxLabel() string {
	if !t.Known {
		return "VAT"
	}
	return t.Regime.TaxName
}

// prefixedCode renders a rate as <prefix><rate>: 1500 → "GST15", 750 → "GST7.5".
func prefixedCode(prefix string, bp int64) string {
	whole, frac := bp/100, bp%100
	if frac == 0 {
		return prefix + strconv.FormatInt(whole, 10)
	}
	return prefix + strings.TrimRight(fmt.Sprintf("%d.%02d", whole, frac), "0")
}
