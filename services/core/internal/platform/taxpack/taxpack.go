// Package taxpack is Owletly's country-locked indirect-tax engine (VAT / GST): the registry of tax regimes keyed by
// ISO country, the operator overrides on top of it, and the pure computation of tax on lines and documents.
// Owned by Platform (accounting). Research input: kb/legal/tax-per-market.md and kb/legal/tax-regimes.proposed.json.
//
// NOTHING HERE IS TAX ADVICE. Every rate and rule carries its source, the date it was checked, a confidence
// level and verified_by_adviser (false until a qualified adviser signs off). Rates are operator-editable
// configuration (books global setting tax_rate_overrides), never constants a merchant can change.
//
// # Country lock
//
// A workspace's regime is chosen by its country only (platform.tenants.country, via the country pack): never by
// its currency, its billing rail or a merchant setting. A workspace may only use the rate codes of its own
// country's regime; a code of another regime (or no regime) is rejected with 422 tax_country_locked. A country
// without a configured regime resolves to the explicit UNCONFIGURED regime: no tax is computed, documents are
// titled "Invoice", a warning is shown, and the regime of another country is never borrowed.
//
// # Using the engine
//
//	reg := taxpack.Builtin()                          // or a books-provided registry with operator overrides
//	r := reg.For("BD")                                // Regime (never fails; unknown → UNCONFIGURED)
//	rate, err := r.CheckCode("VAT15", taxpack.ScopeSales) // country lock (422 tax_country_locked)
//	res, err := r.Compute(taxpack.Document{Inclusive: true, Lines: []taxpack.Line{{Code: "VAT15", AmountMinor: 11500}}})
//	// res.TaxMinor == 1500, res.NetMinor == 10000
//
// Modules that need a workspace's regime together with its registration facts (status, BIN/ABN) and the
// operator overrides use the contracts.TaxRegimes port (provided by books); platform callers that only need
// built-in data use Builtin(). Everything in this package is pure data and pure functions: no I/O, safe for
// concurrent use, and every accessor returns copies.
//
// # Changing regime data
//
//  1. Change the research first (kb/legal/tax-per-market.md + tax-regimes.proposed.json) with sources.
//  2. Edit data_bd.go / data_au.go (or add data_<cc>.go and register it in builtinRegimes), bump Version.
//  3. TestParityWithResearchJSON checks the Go data against the research JSON; extend the table tests.
//  4. Adding a country is an ADR-0019 / ADR-0021 amendment; operators cannot add codes through settings.
package taxpack

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// Version is the built-in data version (bump whenever regime data changes; documents may snapshot it).
const Version = "2026.12.0"

// Regime codes.
const (
	RegimeBDVAT        = "BD_VAT"
	RegimeAUGST        = "AU_GST"
	RegimeUnconfigured = "UNCONFIGURED"
)

// Regime statuses.
const (
	StatusProposed     = "proposed"     // researched, not reviewed by an adviser; computes tax
	StatusActive       = "active"       // adviser-reviewed
	StatusUnconfigured = "unconfigured" // no regime for the country: no tax computed
)

// Confidence is one of the constants below.
type Confidence = string

// Confidence levels (kb/legal/tax-per-market.md).
const (
	ConfidenceHigh   Confidence = "high"   // statute, gazette or official authority page
	ConfidenceMedium Confidence = "medium" // professional secondary source or official page seen as an extract
	ConfidenceLow    Confidence = "low"    // single weak source or working assumption; never drives a hard block
)

// Scope is one of the constants below.
type Scope = string

// Scopes (books.taxes.scope).
const (
	ScopeSales    Scope = "sales"
	ScopePurchase Scope = "purchase"
)

// Treatments: how a rate code behaves in computation.
const (
	TreatmentTaxable       = "taxable"        // tax charged at the rate (standard, reduced or truncated)
	TreatmentZeroRated     = "zero_rated"     // 0 %, supplier keeps input credit (exports)
	TreatmentExempt        = "exempt"         // no tax, no input credit (BD exempt, AU input taxed)
	TreatmentGSTFree       = "gst_free"       // AU GST-free (0 %, credit kept)
	TreatmentNonCreditable = "non_creditable" // purchase tax paid but not claimable (charged on the document)
	TreatmentReverseCharge = "reverse_charge" // recipient self-assesses: no tax on the document; notional amount reported
)

// zeroTreatments must always carry rate 0.
var zeroTreatments = map[string]bool{TreatmentZeroRated: true, TreatmentExempt: true, TreatmentGSTFree: true}

// Registration status codes (merchant-declared, books company). "" = undeclared.
const (
	BDBelowEnlistment      = "below_enlistment"
	BDEnlistedTurnoverTax  = "enlisted_turnover_tax"
	BDRegisteredVAT        = "registered_vat"
	BDRegisteredStartupExe = "registered_startup_exempt"
	AUNotRegistered        = "not_registered"
	AURegisteredGST        = "registered_gst"
)

// Provenance records where a value comes from and how sure we are. Nothing is settled until
// VerifiedByAdviser is true.
type Provenance struct {
	SourceURL         string     `json:"source_url,omitempty"`
	SourceRef         string     `json:"source_ref,omitempty"`
	VerifiedAt        string     `json:"verified_at,omitempty"` // YYYY-MM-DD the source was checked; "" = not checked
	Confidence        Confidence `json:"confidence"`
	VerifiedByAdviser bool       `json:"verified_by_adviser"`
	Note              string     `json:"note,omitempty"`
}

// Rate is one rate code of a regime.
type Rate struct {
	Code      string `json:"code"`
	Name      string `json:"name"`
	NameLocal string `json:"name_local,omitempty"`
	RateBps   int    `json:"rate_bps"` // basis points: 1500 = 15 %
	Scope     string `json:"scope"`    // sales | purchase
	Treatment string `json:"treatment"`
	// AccountCode is the books chart account the tax posts to (2210 output, 1170 input); "" for 0 % codes.
	AccountCode string `json:"account_code,omitempty"`
	// ReturnLabels are the return boxes the base is reported under (Mushak-9.1 notes, BAS labels). Illustrative.
	ReturnLabels []string `json:"return_labels,omitempty"`
	// Seed marks codes books provisions for every workspace of the country.
	Seed bool `json:"seed"`
	// EffectiveFrom is when RateBps applies from (YYYY-MM-DD, "" = always). Before it, PreviousRateBps applies
	// when set (an operator override announcing a rate change).
	EffectiveFrom   string `json:"effective_from,omitempty"`
	PreviousRateBps *int   `json:"previous_rate_bps,omitempty"`
	// Overridden is true when an operator override changed this rate.
	Overridden bool     `json:"overridden"`
	AppliesTo  []string `json:"applies_to,omitempty"`
	Provenance
}

// BpsOn returns the rate in force on date (YYYY-MM-DD; "" = the current rate).
func (r Rate) BpsOn(date string) int {
	if date != "" && r.EffectiveFrom != "" && r.PreviousRateBps != nil && date < r.EffectiveFrom {
		return *r.PreviousRateBps
	}
	return r.RateBps
}

// RegStatus is a merchant registration status of a regime.
type RegStatus struct {
	Code    string `json:"code"`
	Meaning string `json:"meaning"`
	// ChargesTax: invoices of a merchant with this status carry tax.
	ChargesTax bool `json:"charges_tax"`
	// TaxInvoice: the merchant issues the regime's tax invoice (Mushak-6.3 / "Tax invoice").
	TaxInvoice bool `json:"tax_invoice"`
	// DefaultSalesCode / DefaultPurchaseCode: the codes applied when a line names none ("" = untaxed).
	DefaultSalesCode    string `json:"default_sales_code"`
	DefaultPurchaseCode string `json:"default_purchase_code"`
}

// Registration describes tax registration in a regime.
type Registration struct {
	IDLabel      string      `json:"id_label"` // BIN, ABN, Tax ID
	IDLabelLocal string      `json:"id_label_local,omitempty"`
	IDFormat     string      `json:"id_format,omitempty"` // human rule; validation is loose (never reject on format alone)
	Statuses     []RegStatus `json:"statuses"`
	// ThresholdMinor is the turnover at which registration is required (regime currency minor units; 0 = n/a).
	ThresholdMinor int64  `json:"threshold_minor,omitempty"`
	ThresholdLabel string `json:"threshold_label,omitempty"`
	Provenance
}

// Rounding modes and levels.
const (
	RoundHalfUp   = "half_up"   // half away from zero (0.5 cent up; negatives mirror)
	RoundHalfEven = "half_even" // banker's rounding

	LevelPerLine     = "per_line"     // round each line's tax
	LevelPerDocument = "per_document" // sum unrounded tax per rate code, round once, spread back (ATO total invoice rule)
)

// Rounding is a regime's tax rounding rule.
type Rounding struct {
	Mode  string `json:"mode"`
	Level string `json:"level"`
	Provenance
}

// InvoiceRules are the document rules of a regime.
type InvoiceRules struct {
	// TaxInvoiceTitle is used when the merchant's status issues tax invoices; PlainTitle otherwise.
	TaxInvoiceTitle      string `json:"tax_invoice_title"`
	TaxInvoiceTitleLocal string `json:"tax_invoice_title_local,omitempty"`
	PlainTitle           string `json:"plain_title"`
	Form                 string `json:"form,omitempty"` // "Mushak-6.3"
	CreditNoteForm       string `json:"credit_note_form,omitempty"`
	// BuyerDetailsThresholdMinor: buyer identity / tax id must be on the invoice when the total reaches it
	// (BuyerDetailsInclusive: "A$1,000 or more") or exceeds it (BD: "above Tk 25,000"). 0 = never required.
	BuyerDetailsThresholdMinor int64    `json:"buyer_details_threshold_minor,omitempty"`
	BuyerDetailsInclusive      bool     `json:"buyer_details_inclusive"`
	RequiredFields             []string `json:"required_fields,omitempty"`
	Numbering                  string   `json:"numbering,omitempty"`
	// Footer is printed on every document of the regime ({country} is replaced by the country code).
	Footer string `json:"footer,omitempty"`
	Provenance
}

// BuyerDetailsRequired reports whether a document total (regime currency minor units, ≥ 0) needs the buyer's
// identity and tax id on the invoice.
func (i InvoiceRules) BuyerDetailsRequired(totalMinor int64) bool {
	if i.BuyerDetailsThresholdMinor <= 0 {
		return false
	}
	if i.BuyerDetailsInclusive {
		return totalMinor >= i.BuyerDetailsThresholdMinor
	}
	return totalMinor > i.BuyerDetailsThresholdMinor
}

// Regime is one country's indirect-tax regime.
type Regime struct {
	Code         string `json:"code"`    // BD_VAT, AU_GST, UNCONFIGURED
	Country      string `json:"country"` // ISO 3166-1 alpha-2 (the requested country for UNCONFIGURED)
	Status       string `json:"status"`
	Version      string `json:"version"`
	TaxName      string `json:"tax_name"` // VAT, GST, "" for UNCONFIGURED
	TaxNameLocal string `json:"tax_name_local,omitempty"`
	Authority    string `json:"authority,omitempty"`
	Law          string `json:"law,omitempty"`
	Currency     string `json:"currency,omitempty"`
	// FiscalYearStartMonth of the tax year (BD and AU: July).
	FiscalYearStartMonth int          `json:"fiscal_year_start_month,omitempty"`
	Registration         Registration `json:"registration"`
	// PricesInclusive: consumer prices are shown tax-inclusive by default (sales / checkout default).
	PricesInclusive     bool         `json:"prices_inclusive"`
	PricesInclusiveNote Provenance   `json:"prices_inclusive_provenance"`
	Rounding            Rounding     `json:"rounding"`
	Rates               []Rate       `json:"rates"`
	Invoice             InvoiceRules `json:"invoice"`
	// TaxAccountNames rename the books chart's tax accounts for this regime ("2210" → "GST collected").
	TaxAccountNames map[string]string `json:"tax_account_names,omitempty"`
	// Warnings are shown to the merchant (console banner) and to ops.
	Warnings []string `json:"warnings,omitempty"`
	Notes    []string `json:"notes,omitempty"`
	Provenance
}

// Configured reports whether the regime computes tax (false for UNCONFIGURED).
func (r Regime) Configured() bool {
	return r.Code != RegimeUnconfigured && r.Status != StatusUnconfigured
}

// Rate returns the rate with code (upper-cased, trimmed).
func (r Regime) Rate(code string) (Rate, bool) {
	code = NormCode(code)
	for _, x := range r.Rates {
		if x.Code == code {
			return x.clone(), true
		}
	}
	return Rate{}, false
}

// RatesFor returns the regime's rates of a scope ("" = all).
func (r Regime) RatesFor(scope string) []Rate {
	out := []Rate{}
	for _, x := range r.Rates {
		if scope == "" || x.Scope == scope {
			out = append(out, x.clone())
		}
	}
	return out
}

// SeedRates returns the codes books provisions for every workspace of the regime's country.
func (r Regime) SeedRates() []Rate {
	out := []Rate{}
	for _, x := range r.Rates {
		if x.Seed {
			out = append(out, x.clone())
		}
	}
	return out
}

// Codes returns every rate code of the regime.
func (r Regime) Codes() []string {
	out := make([]string, 0, len(r.Rates))
	for _, x := range r.Rates {
		out = append(out, x.Code)
	}
	return out
}

// RegStatus returns a registration status ("" → the undeclared pseudo status).
func (r Regime) RegStatus(code string) (RegStatus, bool) {
	code = strings.TrimSpace(code)
	if code == "" {
		return r.undeclared(), true
	}
	for _, s := range r.Registration.Statuses {
		if s.Code == code {
			return s, true
		}
	}
	return RegStatus{}, false
}

// undeclared is the status of a merchant who has not declared one: tax follows the caller's own defaults (no
// default code), and documents are never titled "Tax invoice".
func (r Regime) undeclared() RegStatus {
	return RegStatus{Code: "", Meaning: "registration status not declared", ChargesTax: r.Configured()}
}

// ValidateStatus checks a registration status for the regime ("" is always valid).
func (r Regime) ValidateStatus(code string) error {
	if _, ok := r.RegStatus(code); ok {
		return nil
	}
	codes := make([]string, 0, len(r.Registration.Statuses))
	for _, s := range r.Registration.Statuses {
		codes = append(codes, s.Code)
	}
	if len(codes) == 0 {
		return apperr.Invalid("invalid tax status", apperr.Field("tax_status", "tax_country_locked",
			fmt.Sprintf("tax is not configured for %s; no registration status can be declared", r.Country)))
	}
	return apperr.Invalid("invalid tax status", apperr.Field("tax_status", "invalid",
		fmt.Sprintf("one of %s for %s", strings.Join(codes, ", "), r.Code)))
}

// DocumentTitle returns the title a document of a merchant with registration status takes, and whether it is
// the regime's tax invoice. Undeclared, non-registered and UNCONFIGURED merchants issue plain invoices.
func (r Regime) DocumentTitle(status string) (title string, taxInvoice bool) {
	st, ok := r.RegStatus(status)
	if r.Configured() && ok && st.TaxInvoice {
		return r.Invoice.TaxInvoiceTitle, true
	}
	return orDefault(r.Invoice.PlainTitle, "Invoice"), false
}

// Footer returns the regime's document footer for the country ("" when none).
func (r Regime) Footer() string { return strings.ReplaceAll(r.Invoice.Footer, "{country}", r.Country) }

// CheckCode enforces the country lock for using (or creating) rate code in scope ("" = any scope): the code must
// be one of the regime's own codes. Errors: 422 tax_regime_unconfigured (no regime: no codes at all),
// 422 tax_country_locked (a code of another country's regime, or of none), 422 tax_scope_mismatch.
func (r Regime) CheckCode(code, scope string) (Rate, error) {
	code = NormCode(code)
	if !r.Configured() {
		return Rate{}, ErrUnconfigured(r.Country)
	}
	rate, ok := r.Rate(code)
	if !ok {
		return Rate{}, ErrCountryLocked(r, code)
	}
	if scope != "" && rate.Scope != scope {
		return Rate{}, apperr.Unprocessable("tax_scope_mismatch",
			fmt.Sprintf("tax %s is a %s tax, not a %s tax", rate.Code, rate.Scope, scope)).
			WithMeta("code", rate.Code).WithMeta("scope", rate.Scope)
	}
	return rate, nil
}

// CodeForRate returns the regime's first code of scope with a positive treatment and rate bps (seeded codes
// first), for callers that only carry a rate (sales order lines). ok=false when the regime has none.
func (r Regime) CodeForRate(scope string, bps int) (Rate, bool) {
	var best *Rate
	for i := range r.Rates {
		x := &r.Rates[i]
		if x.Scope != scope || x.RateBps != bps || x.Treatment == TreatmentReverseCharge {
			continue
		}
		if bps == 0 && x.Treatment != TreatmentExempt && x.Treatment != TreatmentGSTFree {
			continue // 0 % order lines are exempt / GST-free supplies, not exports
		}
		if best == nil || (x.Seed && !best.Seed) {
			best = x
		}
	}
	if best == nil {
		return Rate{}, false
	}
	return best.clone(), true
}

// ErrCountryLocked is the 422 tax_country_locked error for code under regime r.
func ErrCountryLocked(r Regime, code string) *apperr.Error {
	msg := fmt.Sprintf("tax code %s is not part of %s (%s): a workspace can only use its own country's tax codes", code, r.Code, r.Country)
	e := apperr.Unprocessable("tax_country_locked", msg).WithMeta("code", code).WithMeta("regime", r.Code).WithMeta("country", r.Country)
	if owner, ok := CountryOfCode(code); ok {
		e = apperr.Unprocessable("tax_country_locked",
			fmt.Sprintf("tax code %s belongs to %s; this workspace is in %s (%s) and can only use its own country's tax codes",
				code, owner, r.Country, r.Code)).
			WithMeta("code", code).WithMeta("regime", r.Code).WithMeta("country", r.Country).WithMeta("code_country", owner)
	}
	return e
}

// ErrUnconfigured is the 422 tax_regime_unconfigured error: no regime for country, so no tax codes exist.
func ErrUnconfigured(country string) *apperr.Error {
	return apperr.Unprocessable("tax_regime_unconfigured",
		fmt.Sprintf("tax is not configured for %s: Owletly does not compute tax there and no tax codes can be used until an operator configures the regime", country)).
		WithMeta("country", country).WithMeta("regime", RegimeUnconfigured)
}

// NormCode upper-cases and trims a rate code.
func NormCode(code string) string { return strings.ToUpper(strings.TrimSpace(code)) }

// NormCountry upper-cases and trims a country code.
func NormCountry(country string) string { return strings.ToUpper(strings.TrimSpace(country)) }

// --- registry -----------------------------------------------------------------------------------------------

// Registry is an immutable set of regimes keyed by country (built-in data plus operator overrides).
type Registry struct {
	regimes   map[string]Regime
	overrides Overrides
}

var builtin = func() *Registry {
	r := &Registry{regimes: map[string]Regime{}}
	for _, x := range builtinRegimes() {
		r.regimes[x.Country] = x
	}
	return r
}()

// Builtin returns the compiled-in registry (no operator overrides).
func Builtin() *Registry { return builtin }

// NewRegistry returns the built-in registry with validated operator overrides applied. Overrides that break the
// country lock (a code edited under another country) or a treatment's rules fail with 400 validation_failed.
func NewRegistry(ov Overrides) (*Registry, error) {
	if len(ov) == 0 {
		return builtin, nil
	}
	if err := ov.Validate(); err != nil {
		return nil, err
	}
	r := &Registry{regimes: map[string]Regime{}, overrides: ov.clone()}
	for cc, x := range builtin.regimes {
		r.regimes[cc] = applyOverrides(x.clone(), ov[cc])
	}
	return r, nil
}

// For returns the regime of country (case-insensitive). Unknown or empty countries get UNCONFIGURED for that
// country: never another country's regime.
func (g *Registry) For(country string) Regime {
	cc := NormCountry(country)
	if x, ok := g.regimes[cc]; ok {
		return x.clone()
	}
	return unconfigured(cc)
}

// Overrides returns the operator overrides applied to the registry.
func (g *Registry) Overrides() Overrides { return g.overrides.clone() }

// Countries returns the countries with a configured regime, sorted.
func (g *Registry) Countries() []string { return slices.Sorted(maps.Keys(g.regimes)) }

// All returns every configured regime (sorted by country).
func (g *Registry) All() []Regime {
	out := make([]Regime, 0, len(g.regimes))
	for _, cc := range g.Countries() {
		out = append(out, g.regimes[cc].clone())
	}
	return out
}

// For returns the built-in regime of country (Builtin().For).
func For(country string) Regime { return builtin.For(country) }

// CodeFor returns the regime code of a country (BD_VAT, AU_GST, UNCONFIGURED).
func CodeFor(country string) string {
	if x, ok := builtin.regimes[NormCountry(country)]; ok {
		return x.Code
	}
	return RegimeUnconfigured
}

// CountryOfCode returns the country whose built-in regime owns a rate code (codes are disjoint across regimes).
func CountryOfCode(code string) (string, bool) {
	code = NormCode(code)
	for cc, x := range builtin.regimes {
		for _, r := range x.Rates {
			if r.Code == code {
				return cc, true
			}
		}
	}
	return "", false
}

func (r Rate) clone() Rate {
	r.ReturnLabels = slices.Clone(r.ReturnLabels)
	r.AppliesTo = slices.Clone(r.AppliesTo)
	if r.PreviousRateBps != nil {
		v := *r.PreviousRateBps
		r.PreviousRateBps = &v
	}
	return r
}

func (r Regime) clone() Regime {
	rates := make([]Rate, len(r.Rates))
	for i, x := range r.Rates {
		rates[i] = x.clone()
	}
	r.Rates = rates
	r.Registration.Statuses = slices.Clone(r.Registration.Statuses)
	r.Invoice.RequiredFields = slices.Clone(r.Invoice.RequiredFields)
	r.TaxAccountNames = maps.Clone(r.TaxAccountNames)
	r.Warnings = slices.Clone(r.Warnings)
	r.Notes = slices.Clone(r.Notes)
	return r
}

func orDefault(s, d string) string {
	if strings.TrimSpace(s) == "" {
		return d
	}
	return s
}
