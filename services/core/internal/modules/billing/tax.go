package billing

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/taxpack"
)

// Tax on Owletly's own subscription invoices (Flow A), per market and COUNTRY-LOCKED (founders' request of
// 2026-12-02; research kb/legal/tax-per-market.md, kb/legal/tax-regimes.proposed.json; NOT tax advice).
//
//   - The regime is the RAIL's (ADR-0028: Lumetrix issues every rail; the rail's profile names the regime): BD VAT on
//     the Bangladesh rail, AU GST on the international (Stripe) rail. The profile's country comes from settings and is
//     locked to its rail (issuer_bd is always BD; the international profile is never BD). The Mushak-6.3 seller is
//     Lumetrix: the public line "Lumetrix · Owletly team" with the legal name, registered address, billing email and ABN
//     of setting issuer, plus the collection agent's legal line when one is recorded (setting bd_collection_agent;
//     Bangladesh invoices only).
//   - The customer workspace's country (platform.tenants.country via its pack) picks the rule: domestic (same
//     country) or foreign. A BD workspace is never billed by the international issuer and vice versa: any such
//     combination is refused (422 billing_country_locked) — the rail follows the pack, so it only happens after
//     a country migration.
//   - Rates, effective dates, rounding and invoice rules come from the platform tax engine (taxpack, operator
//     overrides through contracts.TaxRegimes). Billing only chooses WHICH of the issuer regime's own codes applies
//     (setting tax.rules.<issuer country>); a code of another regime is refused (taxpack 422 tax_country_locked,
//     and the settings schema only lists the regime's own codes).
//   - Catalog prices are declared tax-inclusive or tax-exclusive per currency (tax.price_basis).
//   - Invoices store a full snapshot (regime, code, rate, parties, title, required fields, provenance) and
//     net + tax = total. Invoices issued before 0.2 stay tax_status "legacy" (tax 0) and are never rewritten.

// TaxStatus is one of the constants below.
type TaxStatus = string

// Invoice tax statuses (billing.invoices.tax_status).
const (
	TaxLegacy        TaxStatus = "legacy"         // issued before tax was computed (net = total, tax 0)
	TaxComputed      TaxStatus = "computed"       // billing computed the tax (bKash rail, Owletly-collected invoices)
	TaxNotRegistered TaxStatus = "not_registered" // the issuer is not registered for VAT / GST: no tax charged
	TaxUnconfigured  TaxStatus = "unconfigured"   // the issuer's country has no configured regime: no tax computed
	TaxProvider      TaxStatus = "provider"       // mirrored from the provider's invoice (Stripe Billing applied the rate)
)

// Price bases (tax.price_basis).
const (
	BasisInclusive = "inclusive"
	BasisExclusive = "exclusive"
)

// taxRule is one of the rule keys of the decision snapshot below.
type taxRule = string

// Rule keys of the decision snapshot.
const (
	ruleDomestic        taxRule = "domestic"
	ruleForeign         taxRule = "foreign"
	ruleForeignFallback taxRule = "foreign_fallback"
)

// BusinessStatus is one of the constants below.
type BusinessStatus = string

// Business statuses a customer declares (billing.tax_profiles.business_status).
const (
	StatusUnknownBuyer BusinessStatus = "unknown"
	StatusBusiness     BusinessStatus = "business"
	StatusConsumer     BusinessStatus = "consumer"
)

// TaxSettings are billing's tax settings (global).
type TaxSettings struct {
	// PriceBasis declares, per billing currency, whether catalog prices include VAT / GST ("inclusive": the price
	// is the total, tax is carved out) or exclude it ("exclusive": tax is added on top). A currency without an entry
	// is exclusive.
	PriceBasis map[string]string `json:"price_basis" keys:"^[A-Z]{3}$" elem.enum:"inclusive,exclusive" doc:"Per billing currency: catalog prices include tax (inclusive) or exclude it (exclusive). Missing = exclusive."`
	// Rules choose the rate codes per ISSUER country (keys BD, AU): only that country's own regime codes.
	Rules map[string]TaxRule `json:"rules" doc:"Which of the issuer country's own codes applies to Owletly's subscription (C-BD-6, C-AU-2/3)."`
}

// TaxRule is how one issuer country taxes Owletly's subscription (kb/legal platform_billing_rules).
type TaxRule struct {
	// DomesticCode applies to customers in the issuer's country (BD: VAT15 | VAT5 | VATEX — C-BD-6).
	DomesticCode string `json:"domestic_code"`
	// ForeignCode applies to customers in another country who meet the export conditions ("" = the issuer never
	// bills foreign customers: refused). AU: GST_EXPORT (s.38-190 item 2).
	ForeignCode string `json:"foreign_code,omitempty"`
	// ForeignFallbackCode applies to a foreign customer whose evidence does not meet the conditions (C-AU-3: GST10
	// until an operator reviews).
	ForeignFallbackCode string `json:"foreign_fallback_code,omitempty"`
	// ForeignRequiresBusiness: the export code needs a declared business customer (or an operator review).
	ForeignRequiresBusiness bool `json:"foreign_requires_business"`
	// ForeignRequiresNoLocalEstablishment: the export code needs the customer to declare that the service is not
	// provided to an entity in the issuer's country (s.38-190(3)).
	ForeignRequiresNoLocalEstablishment bool `json:"foreign_requires_no_local_establishment"`
	// HoldForeignConsumers: paid checkouts by declared consumers abroad are refused until an operator reviews
	// (foreign-supplier registration duties for B2C digital services; kb/legal §5.1).
	HoldForeignConsumers bool `json:"hold_foreign_consumers"`
	// WithholdingAtSource: domestic customers may declare that they withhold the VAT at source (BD VDS, s.49):
	// they pay the invoice net of VAT and settle the VAT with a Mushak-6.6 certificate.
	WithholdingAtSource bool `json:"withholding_at_source"`
	// CreditNoteRecipientThresholdMinor: a credit note whose tax effect exceeds this must carry the recipient's
	// name, address and registration id (BD s.52: Tk 5,000; 0 = never).
	CreditNoteRecipientThresholdMinor int64 `json:"credit_note_recipient_threshold_minor"`
	// DecisionRequired: the founders / adviser still have to choose the code (shown on the invoice snapshot and in
	// ops); VerifiedByAdviser: an adviser confirmed it; Note: the reasoning and the alternatives.
	DecisionRequired  bool   `json:"decision_required"`
	VerifiedByAdviser bool   `json:"verified_by_adviser"`
	Note              string `json:"note,omitempty"`
}

// inclusive reports the price basis of currency.
func (t TaxSettings) inclusive(currency string) bool {
	return t.PriceBasis[strings.ToUpper(currency)] == BasisInclusive
}

// validate checks what the schema cannot: every rule's codes belong to its country's built-in regime and are sales
// codes (the operator registry adds no codes). It is re-checked against the effective registry when used.
func (t TaxSettings) validate() []apperr.FieldError {
	var fes []apperr.FieldError
	for cur, b := range t.PriceBasis {
		if !currencyRe.MatchString(cur) || (b != BasisInclusive && b != BasisExclusive) {
			fes = append(fes, apperr.Field("tax.price_basis."+cur, "invalid", "inclusive | exclusive per ISO currency"))
		}
	}
	for cc, r := range t.Rules {
		reg := taxpack.For(cc)
		f := "tax.rules." + cc
		if !reg.Configured() {
			fes = append(fes, apperr.Field(f, "tax_regime_unconfigured", "no tax regime is configured for "+cc))
			continue
		}
		for name, code := range map[string]string{"domestic_code": r.DomesticCode, "foreign_code": r.ForeignCode,
			"foreign_fallback_code": r.ForeignFallbackCode} {
			if code == "" {
				if name == "domestic_code" {
					fes = append(fes, apperr.Field(f+"."+name, "required", "the domestic code is required"))
				}
				continue
			}
			if _, err := reg.CheckCode(code, taxpack.ScopeSales); err != nil {
				fes = append(fes, apperr.Field(f+"."+name, "tax_country_locked", apperr.From(err).Message))
			}
		}
		if r.ForeignCode != "" && r.ForeignFallbackCode == "" {
			fes = append(fes, apperr.Field(f+".foreign_fallback_code", "required", "a foreign code needs a fallback code"))
		}
	}
	return fes
}

func ruleSchema(country string, allowed []string, desc string) map[string]any {
	codes := func(cs []string) []any {
		out := []any{}
		for _, c := range cs {
			if r, ok := taxpack.For(country).Rate(c); ok && r.Scope == taxpack.ScopeSales {
				out = append(out, c)
			}
		}
		return out
	}
	sales := []string{}
	for _, r := range taxpack.For(country).RatesFor(taxpack.ScopeSales) {
		sales = append(sales, r.Code)
	}
	if len(allowed) == 0 {
		allowed = sales
	}
	return map[string]any{"type": "object", "additionalProperties": false, "description": desc,
		"properties": map[string]any{
			"domestic_code":             map[string]any{"type": "string", "enum": codes(allowed), "description": "Code for customers in " + country + " (only " + country + "'s own codes: country lock)."},
			"foreign_code":              map[string]any{"type": "string", "enum": append(codes(sales), ""), "description": "Code for customers abroad who meet the export conditions (empty: never bills abroad)."},
			"foreign_fallback_code":     map[string]any{"type": "string", "enum": append(codes(sales), ""), "description": "Code for customers abroad whose evidence does not meet the conditions."},
			"foreign_requires_business": map[string]any{"type": "boolean", "description": "The export code needs a declared business customer (or an operator review)."},
			"foreign_requires_no_local_establishment": map[string]any{"type": "boolean",
				"description": "The export code needs the customer's declaration that the service is not provided to an entity in " + country + "."},
			"hold_foreign_consumers": map[string]any{"type": "boolean", "description": "Refuse paid checkouts by consumers abroad until an operator reviews them."},
			"withholding_at_source":  map[string]any{"type": "boolean", "description": "Customers may declare VAT withholding at source (BD VDS): they pay net of VAT; the VAT is settled by a Mushak-6.6 certificate."},
			"credit_note_recipient_threshold_minor": map[string]any{"type": "integer", "minimum": 0,
				"description": "Credit notes whose tax effect exceeds this carry the recipient's name, address and registration id (minor units; 0 = never)."},
			"decision_required":   map[string]any{"type": "boolean", "description": "The code still needs a founders' / adviser's decision."},
			"verified_by_adviser": map[string]any{"type": "boolean", "description": "An adviser confirmed this rule (record who and when in kb/legal)."},
			"note":                map[string]any{"type": "string", "maxLength": 2000},
		}}
}

// taxRulesSchema is the JSON Schema of setting tax.rules: one rule per issuer country, its codes the country's own.
func taxRulesSchema() map[string]any {
	return map[string]any{"type": "object", "additionalProperties": false,
		"description": "Which of the issuer country's own codes applies to Owletly's subscription (C-BD-6, C-AU-2/3).",
		"properties": map[string]any{
			"BD": ruleSchema("BD", []string{"VAT15", "VAT5", "VATEX"}, "Lumetrix (Bangladesh rail) → Bangladeshi customers. Default VAT15 (s.15(3)); VAT5 only if an adviser confirms ITES S099.10; VATEX only if an adviser confirms an exemption applies to the seller (SRO 147/2026 named a registered startup)."),
			"AU": ruleSchema("AU", nil, "Lumetrix (Stripe rail) → Australian customers (GST10) and customers abroad (GST_EXPORT under s.38-190 item 2 when the evidence holds, else the fallback)."),
		}}
}

func taxDefaults() map[string]any {
	return map[string]any{
		// Every price is tax-inclusive (founders' P2-05, D-1058: "Tax inclusive, final costs show after the user selects"):
		// the price is what the merchant pays, VAT / GST is carved out (Mushak-6.3 shows value excl. VAT + VAT; AUD
		// single-price display, ACL s.48; USD mostly GST-free exports, where inclusive and exclusive agree).
		"price_basis": map[string]any{"BDT": BasisInclusive, "AUD": BasisInclusive, "USD": BasisInclusive},
		"rules": map[string]any{
			"BD": map[string]any{"domestic_code": "VAT5", "withholding_at_source": true, "credit_note_recipient_threshold_minor": 500000,
				"decision_required": true, "verified_by_adviser": false,
				"note": "VAT5 (IT-enabled services, S099.10) is the founders' answer P1-03 (D-1049, 2026-12-07), chosen without an adviser: lawful only if the Bangladeshi seller is VAT-registered and the service code fits (alpha-plan CF-01, CF-04). Prices are tax-inclusive, so the rate changes the VAT carved out, never what the merchant pays. Alternatives: VAT15 (a registered person may always pay 15 %, s.15(3) proviso 2: cannot under-collect); VATEX while the seller is a registered startup (SRO 147/2026). kb/legal/tax-per-market.md §3.3, questions 1, 2, 6, 7."},
			"AU": map[string]any{"domestic_code": "GST10", "foreign_code": "GST_EXPORT", "foreign_fallback_code": "GST10",
				"foreign_requires_business": true, "foreign_requires_no_local_establishment": true, "hold_foreign_consumers": true,
				"credit_note_recipient_threshold_minor": 0, "decision_required": true, "verified_by_adviser": false,
				"note": "GST10 to Australian customers while Lumetrix is GST-registered. Customers abroad: GST-free export (s.38-190(1) item 2) only with a declared business customer and no Australian establishment (s.38-190(3)/(3A)); otherwise GST10 until an operator reviews (C-AU-3). Customer-country VAT/GST is not computed. kb/legal/tax-per-market.md §4.4-4.5, questions 3, 4, 12-14."},
		},
	}
}

// --- the decision ------------------------------------------------------------------------------------------------

// TaxParty is a party on the invoice.
type TaxParty struct {
	// Name is the party as printed: the public issuer line for the seller ("Lumetrix · Owletly team", B-01), the
	// customer's legal name for the buyer.
	Name string `json:"name"`
	// LegalName is the seller's registered company name behind the public line (setting issuer.legal_name, ADR-0028:
	// Lumetrix issues every rail); empty on the buyer and on snapshots issued before 2026-12-22.
	LegalName string `json:"legal_name,omitempty"`
	Address   string `json:"address,omitempty"`
	Country   string `json:"country,omitempty"`
	// IDLabel / ID: the registration id under the REGIME's label (BIN on the Bangladesh rail, ABN on the international
	// rail, Tax ID elsewhere) — the one registration the regime's tax invoice requires (taxpack RequiredFields).
	IDLabel string `json:"id_label,omitempty"`
	ID      string `json:"id,omitempty"`
	// ABN is the seller's Australian Business Number (setting issuer.abn, ADR-0028: Lumetrix is the seller on every rail),
	// printed as an additional seller field on both rails once set; on the international rail it is also the
	// registration (ID). Empty on the buyer, on the agent and on snapshots issued before the setting was recorded.
	ABN string `json:"abn,omitempty"`
	// Email is the seller's billing contact (setting issuer.email); empty when none is recorded.
	Email string `json:"email,omitempty"`
}

// TaxBuyer is the customer party plus its declarations (tax evidence).
type TaxBuyer struct {
	TaxParty
	BusinessStatus          BusinessStatus `json:"business_status"`
	WithholdingEntity       bool           `json:"withholding_entity,omitempty"`
	AustralianEstablishment bool           `json:"australian_establishment,omitempty"`
	OperatorReviewed        bool           `json:"operator_reviewed,omitempty"`
}

// InvoiceTax is the tax snapshot an invoice was issued with (billing.invoices.tax). It never changes after issue.
type InvoiceTax struct {
	Status        TaxStatus `json:"status"` // Tax*
	Regime        string    `json:"regime"`
	RegimeVersion string    `json:"regime_version,omitempty"`
	RegimeStatus  string    `json:"regime_status,omitempty"` // proposed | active | unconfigured
	Country       string    `json:"country"`                 // the regime's (issuer's) country
	TaxName       string    `json:"tax_name,omitempty"`
	// Title of the document: "Tax Invoice" (BD Mushak-6.3), "Tax invoice" (AU) or "Invoice".
	Title      string `json:"title"`
	TitleLocal string `json:"title_local,omitempty"`
	Form       string `json:"form,omitempty"` // "Mushak-6.3"
	TaxInvoice bool   `json:"tax_invoice"`
	// The rate applied.
	Code      string `json:"code,omitempty"`
	CodeName  string `json:"code_name,omitempty"`
	RateBps   int    `json:"rate_bps"`
	Treatment string `json:"treatment,omitempty"`
	Inclusive bool   `json:"inclusive"`
	Rounding  string `json:"rounding,omitempty"` // "half_up/per_line"
	// Rule: which billing rule chose the code (domestic | foreign | foreign_fallback) and why.
	Rule             taxRule `json:"rule,omitempty"`
	RuleReason       string  `json:"rule_reason,omitempty"`
	DecisionRequired bool    `json:"decision_required"`
	// Parties. CollectionAgent (ADR-0028) is the Bangladesh collection agent's legal line, on Bangladesh invoices only and
	// only when setting bd_collection_agent is recorded: "Collected on behalf of the seller by <name>, BIN <bin>".
	Issuer          TaxParty  `json:"issuer"`
	CollectionAgent *TaxParty `json:"collection_agent,omitempty"`
	Buyer           TaxBuyer  `json:"buyer"`
	// BuyerDetailsRequired: the regime requires the buyer's identity on this invoice; BuyerDetailsMissing lists
	// what the customer has not given yet.
	BuyerDetailsRequired bool     `json:"buyer_details_required"`
	BuyerDetailsMissing  []string `json:"buyer_details_missing,omitempty"`
	RequiredFields       []string `json:"required_fields,omitempty"`
	Footer               string   `json:"footer,omitempty"`
	// Provenance of the rate (and whether an adviser verified the rate and the rule).
	SourceURL         string `json:"source_url,omitempty"`
	SourceRef         string `json:"source_ref,omitempty"`
	VerifiedAt        string `json:"verified_at,omitempty"`
	Confidence        string `json:"confidence,omitempty"`
	VerifiedByAdviser bool   `json:"verified_by_adviser"`
	// VAT withheld at source (BD VDS): the customer pays net of VAT and delivers a Mushak-6.6 certificate.
	WithholdingAtSource bool `json:"withholding_at_source,omitempty"`
	// ProviderTaxRateIDs: provider tax rates applied by the provider (Stripe Billing).
	ProviderTaxRateIDs []string `json:"provider_tax_rate_ids,omitempty"`
	// Warnings: not advice; mismatches; missing registration ids.
	Warnings []string `json:"warnings,omitempty"`
}

// taxDecision is the outcome of deciding an invoice's tax.
type taxDecision struct {
	Snap   InvoiceTax
	Regime taxpack.Regime
	Code   string // "" = untaxed (not registered / unconfigured)
	// Withhold: the customer withholds the VAT at source (the invoice's VAT is due by certificate, not payment).
	Withhold bool
	// Hold: a paid checkout must be refused until an operator reviews (foreign consumer); HoldReason explains.
	Hold       bool
	HoldReason string
}

// taxInput is everything a decision depends on.
type taxInput struct {
	Rail            string
	CustomerCountry string
	CustomerName    string
	Currency        string
	Profile         TaxProfile
	On              time.Time
	// CardContingency: a Bangladeshi workspace billed on the card rail through the Bangladesh card contingency (D-586,
	// contingency.go) — a checkout while the switch is on, or a subscription already moved to the card rail. It relaxes
	// exactly one row of the country lock (international issuer → BD customer) and makes the export rule strict: the
	// export code applies only with the documented evidence (business, tax id, no establishment in the issuer's
	// country, or an operator review), otherwise the purchase is HELD for review — never the domestic fallback.
	CardContingency bool
}

// issuerParty is the seller line of an invoice of a rail (ADR-0028: Lumetrix issues every rail): the rail profile's public
// name (B-01: "Lumetrix · Owletly team" is what the merchant reads), and from setting issuer the legal name, the registered
// address (one line; the profile's address until address_lines is recorded), the billing email and the ABN. The
// registration (id_label / id) stays the REGIME's — the profile's registration_id under the regime's label (a BIN on the
// Bangladesh rail: the one id a Mushak-6.3 requires, never replaced by the ABN) — and the ABN is an additional seller
// field on both rails; on the international rail (regime label ABN) the setting's ABN is the registration itself.
func issuerParty(cfg Settings, is Issuer, country, idLabel string) TaxParty {
	p := TaxParty{Name: is.Name, LegalName: strings.TrimSpace(cfg.Issuer.LegalName), Address: orStr(cfg.issuerAddress(), is.Address),
		Country: country, IDLabel: idLabel, ID: is.registrationID(), ABN: cfg.abn(), Email: strings.TrimSpace(cfg.Issuer.Email)}
	if p.ABN != "" && idLabel == "ABN" {
		p.ID = p.ABN
	}
	return p
}

// collectionAgentParty is the Bangladesh collection agent's legal line (ADR-0028): nil unless the regime is Bangladesh's
// and setting bd_collection_agent is recorded. Never on an international invoice.
func collectionAgentParty(cfg Settings, country string) *TaxParty {
	a := cfg.BDCollectionAgent
	if country != countrypack.CodeBD || !a.set() {
		return nil
	}
	return &TaxParty{Name: strings.TrimSpace(a.LegalName), Address: strings.TrimSpace(a.Address), Country: countrypack.CodeBD,
		IDLabel: "BIN", ID: strings.TrimSpace(a.BIN)}
}

// errCountryLocked is the 422 refusing a rail / customer country combination the lock forbids.
func errCountryLocked(issuerCountry, customerCountry string) error {
	return apperr.Unprocessable("billing_country_locked",
		fmt.Sprintf("a %s workspace cannot be billed by the %s entity: Bangladeshi workspaces are billed only on the Bangladesh rail (bKash or Nagad, BD VAT) and other workspaces only through the international rail (country lock)",
			orStr(customerCountry, "??"), orStr(issuerCountry, "??"))).
		WithMeta("issuer_country", issuerCountry).WithMeta("customer_country", customerCountry)
}

// decideTax is the country-locked tax decision for an invoice of a rail to a customer (pure).
func decideTax(cfg Settings, reg *taxpack.Registry, in taxInput) (taxDecision, error) {
	is := cfg.issuer(in.Rail)
	ic := strings.ToUpper(strings.TrimSpace(is.Country))
	cc := strings.ToUpper(strings.TrimSpace(in.CustomerCountry))
	if cc == "" {
		cc = countrypack.DefaultCountry
	}
	// the lock between rails and countries: bKash bills BD only; the international issuer never bills BD — except a
	// Bangladeshi workspace on the card contingency (international issuer → BD customer, D-586; never the reverse)
	contingency := in.CardContingency && ic != countrypack.CodeBD && cc == countrypack.CodeBD
	if (ic == countrypack.CodeBD) != (cc == countrypack.CodeBD) && !contingency {
		return taxDecision{}, errCountryLocked(ic, cc)
	}
	regime := reg.For(ic)
	day := in.On.In(is.location()).Format(time.DateOnly)
	regime = regime.At(day)
	p := in.Profile
	snap := InvoiceTax{Regime: regime.Code, RegimeVersion: regime.Version, RegimeStatus: regime.Status, Country: regime.Country,
		TaxName: regime.TaxName, Inclusive: cfg.Tax.inclusive(in.Currency), Rounding: regime.Rounding.Mode + "/" + regime.Rounding.Level,
		Issuer: issuerParty(cfg, is, ic, regime.Registration.IDLabel), CollectionAgent: collectionAgentParty(cfg, ic),
		Buyer: TaxBuyer{TaxParty: TaxParty{Name: orStr(strings.TrimSpace(p.LegalName), in.CustomerName), Address: p.Address, Country: cc,
			IDLabel: taxpack.For(cc).Registration.IDLabel, ID: p.TaxID}, BusinessStatus: orStr(p.BusinessStatus, StatusUnknownBuyer),
			WithholdingEntity: p.WithholdingEntity, AustralianEstablishment: p.AustralianEstablishment, OperatorReviewed: p.OperatorReviewedAt != nil},
		Footer: regime.Footer()}
	if snap.Buyer.IDLabel == "" {
		snap.Buyer.IDLabel = "Tax ID"
	}
	dec := taxDecision{Regime: regime}
	plain := func(status, warning string) (taxDecision, error) {
		snap.Status, snap.Title = status, orStr(regime.Invoice.PlainTitle, "Invoice")
		if warning != "" {
			snap.Warnings = append(snap.Warnings, warning)
		}
		dec.Snap = snap
		return dec, nil
	}
	if !regime.Configured() {
		return plain(TaxUnconfigured, fmt.Sprintf("Tax rules for %s are not configured in Owletly: no tax was calculated.", ic))
	}
	if !is.TaxRegistered {
		snap.Footer = ""
		return plain(TaxNotRegistered, fmt.Sprintf("%s is not registered for %s: no %s is charged and this is not a tax invoice.",
			is.Name, regime.TaxName, regime.TaxName))
	}
	rule, ok := cfg.Tax.Rules[ic]
	if !ok {
		return taxDecision{}, apperr.Unavailable("billing_tax_rule_missing", "no billing tax rule for "+ic+" (settings tax.rules)")
	}
	snap.DecisionRequired, snap.VerifiedByAdviser = rule.DecisionRequired, rule.VerifiedByAdviser
	code, which, reason := rule.DomesticCode, ruleDomestic, ic+" customer of a "+ic+" issuer"
	if cc != ic {
		if rule.ForeignCode == "" {
			return taxDecision{}, errCountryLocked(ic, cc)
		}
		eligible := true
		var why []string
		business := p.BusinessStatus == StatusBusiness || p.OperatorReviewedAt != nil
		if rule.ForeignRequiresBusiness && !business {
			eligible = false
			why = append(why, "no business status declared")
		}
		if rule.ForeignRequiresNoLocalEstablishment && p.AustralianEstablishment {
			eligible = false
			why = append(why, "the service is provided to an entity in "+ic)
		}
		if rule.HoldForeignConsumers && p.BusinessStatus == StatusConsumer && p.OperatorReviewedAt == nil {
			dec.Hold = true
			dec.HoldReason = "paid plans for customers outside " + ic + " who are not businesses are held for review: contact Owletly support"
		}
		if contingency {
			snap.Warnings = append(snap.Warnings, contingencyTaxWarning)
		}
		switch {
		case eligible && contingency:
			code, which, reason = rule.ForeignCode, ruleForeign, "Bangladeshi business on the card contingency (D-586) with export evidence (business, tax id, no "+ic+" establishment)"
		case eligible:
			code, which, reason = rule.ForeignCode, ruleForeign, "customer in "+cc+" with export evidence (business, no "+ic+" establishment)"
		case contingency:
			// the card contingency never falls back to the issuer's domestic tax: no evidence = held for review
			code, which, reason = rule.ForeignFallbackCode, ruleForeignFallback, "export conditions not met ("+strings.Join(why, "; ")+"): held for review (card contingency)"
			dec.Hold = true
			dec.HoldReason = "paying Owletly by card needs your business details for the invoice (business status, tax id / BIN, no establishment in " +
				ic + "): add them in Billing → Tax details, or contact Owletly support for a review"
			snap.Warnings = append(snap.Warnings, "Export conditions are not met ("+strings.Join(why, "; ")+"); the card contingency holds the purchase for review instead of charging "+code+".")
		default:
			code, which, reason = rule.ForeignFallbackCode, ruleForeignFallback, "export conditions not met ("+strings.Join(why, "; ")+"): fallback until an operator reviews"
			snap.Warnings = append(snap.Warnings, "Export conditions are not met ("+strings.Join(why, "; ")+"); "+code+" applies until the customer's declarations or an operator review change it.")
		}
	}
	rate, err := regime.CheckCode(code, taxpack.ScopeSales) // the lock, again, against the effective registry
	if err != nil {
		return taxDecision{}, err
	}
	// a registered issuer under a configured regime issues the regime's tax invoice (Mushak-6.3 / "Tax invoice")
	snap.Status, snap.Title, snap.TitleLocal, snap.Form = TaxComputed, regime.Invoice.TaxInvoiceTitle, regime.Invoice.TaxInvoiceTitleLocal, regime.Invoice.Form
	snap.TaxInvoice = snap.Title != ""
	if !snap.TaxInvoice {
		snap.Title = orStr(regime.Invoice.PlainTitle, "Invoice")
	}
	snap.Code, snap.CodeName, snap.RateBps, snap.Treatment = rate.Code, rate.Name, rate.RateBps, rate.Treatment
	snap.Rule, snap.RuleReason = which, reason
	snap.SourceURL, snap.SourceRef, snap.VerifiedAt, snap.Confidence = rate.SourceURL, rate.SourceRef, rate.VerifiedAt, rate.Confidence
	snap.VerifiedByAdviser = rule.VerifiedByAdviser && rate.VerifiedByAdviser
	snap.RequiredFields = slices.Clone(regime.Invoice.RequiredFields)
	if snap.Issuer.ID == "" {
		snap.Warnings = append(snap.Warnings, fmt.Sprintf("The issuer's %s is not configured (settings issuer_*.registration_id).", regime.Registration.IDLabel))
	}
	if !snap.VerifiedByAdviser {
		snap.Warnings = append(snap.Warnings, "Rate and rule not yet verified by a tax adviser.")
	}
	dec.Code = rate.Code
	dec.Withhold = which == ruleDomestic && rule.WithholdingAtSource && withholdingAccepted(cfg, p) && rate.RateBps > 0 &&
		rate.Treatment == taxpack.TreatmentTaxable
	if which == ruleDomestic && rule.WithholdingAtSource && p.WithholdingEntity && !dec.Withhold && rate.RateBps > 0 { // P2-07
		snap.Warnings = append(snap.Warnings, "VAT withholding is declared but not approved by Owletly yet (BIN check): the full VAT is charged on this invoice.")
	}
	snap.WithholdingAtSource = dec.Withhold
	dec.Snap = snap
	return dec, nil
}

// buyerDetails applies the regime's buyer-details rule to a total in the regime currency (other currencies: not
// evaluated — the export evidence asks for the tax id anyway).
func (d *taxDecision) buyerDetails(total int64, currency string) {
	if !d.Snap.TaxInvoice {
		return
	}
	need := false
	if strings.EqualFold(currency, d.Regime.Currency) {
		need = d.Regime.Invoice.BuyerDetailsRequired(total)
	}
	if d.Snap.Rule == ruleForeign && d.Snap.Buyer.BusinessStatus == StatusBusiness {
		need = true // export evidence: identity and tax id of the business customer (a reviewed consumer: the review)
	}
	d.Snap.BuyerDetailsRequired = need
	if !need {
		return
	}
	var missing []string
	b := d.Snap.Buyer
	if strings.TrimSpace(b.Name) == "" {
		missing = append(missing, "legal_name")
	}
	if strings.TrimSpace(b.Address) == "" && d.Snap.Rule != ruleForeign {
		missing = append(missing, "address")
	}
	if strings.TrimSpace(b.ID) == "" {
		missing = append(missing, "tax_id")
	}
	d.Snap.BuyerDetailsMissing = missing
}

// taxedLines computes the tax of invoice lines under a decision: each line's net, tax and gross; totals.
func taxedLines(dec taxDecision, lines []InvoiceLine) ([]InvoiceLine, int64, int64, error) {
	out := slices.Clone(lines)
	if dec.Code == "" {
		var net int64
		for i := range out {
			out[i].NetMinor, out[i].TaxMinor, out[i].GrossMinor = out[i].AmountMinor, 0, out[i].AmountMinor
			net += out[i].AmountMinor
		}
		return out, net, 0, nil
	}
	doc := taxpack.Document{Inclusive: dec.Snap.Inclusive, Scope: taxpack.ScopeSales}
	for i, l := range out {
		doc.Lines = append(doc.Lines, taxpack.Line{Ref: fmt.Sprint(i), Code: dec.Code, AmountMinor: l.AmountMinor})
	}
	res, err := dec.Regime.Compute(doc)
	if err != nil {
		return nil, 0, 0, err
	}
	for i, lr := range res.Lines {
		out[i].TaxCode, out[i].TaxRateBps = lr.Code, lr.RateBps
		out[i].NetMinor, out[i].TaxMinor, out[i].GrossMinor = lr.NetMinor, lr.TaxMinor, lr.GrossMinor
	}
	return out, res.NetMinor, res.TaxMinor, nil
}

// taxRegistry is the effective tax registry: books' contracts.TaxRegimes (operator overrides) when registered,
// else the built-in regimes.
func (s *service) taxRegistry(ctx context.Context) (*taxpack.Registry, error) {
	if tr, err := ports.Get[contracts.TaxRegimes](s.d.Ports); err == nil {
		reg, err := tr.Registry(ctx, uuid.Nil)
		if err != nil {
			return nil, apperr.Unavailable("tax_unavailable", "the tax engine is not available: "+apperr.From(err).Message)
		}
		return reg, nil
	}
	return taxpack.Builtin(), nil
}

// inclusiveTax is the tax inside a tax-inclusive amount (half up), for MRR estimates.
func inclusiveTax(gross int64, bps int) int64 {
	_, tax, err := taxpack.TaxOn(gross, bps, true, taxpack.RoundHalfUp)
	if err != nil {
		return 0
	}
	return tax
}

// taxSetupWarnings lists what an operator still has to confirm before tax on Owletly's invoices can be relied on
// (health details and the ops console; informational).
func taxSetupWarnings(cfg Settings) []string {
	out := []string{}
	for _, rail := range []string{countrypack.RailBkash, countrypack.RailStripe} {
		is := cfg.issuer(rail)
		label := taxpack.For(is.Country).Registration.IDLabel
		if is.TaxRegistered && is.registrationID() == "" {
			out = append(out, fmt.Sprintf("%s (%s rail) is marked tax-registered but has no %s (issuer registration_id).", is.Name, rail, orStr(label, "registration id")))
		}
		if !is.TaxRegistered {
			out = append(out, fmt.Sprintf("%s (%s rail) is not tax-registered: its invoices carry no tax.", is.Name, rail))
		}
	}
	for _, cc := range slices.Sorted(maps.Keys(cfg.Tax.Rules)) {
		r := cfg.Tax.Rules[cc]
		if r.DecisionRequired {
			out = append(out, "tax.rules."+cc+": the rate code still needs the founders' / adviser's decision.")
		}
		if !r.VerifiedByAdviser {
			out = append(out, "tax.rules."+cc+": not verified by a tax adviser.")
		}
	}
	return out
}
