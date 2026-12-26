package billing

import (
	"context"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/db"
)

// Quotes and the catalogue view (P2b backend): the configurator in the console and the public pricing page price a
// module selection with its tax, per currency and country, exactly as the invoice would (the same tax decision and
// per-line rounding: tax.go). Prices are tax-inclusive (P2-05): the total is what the merchant pays; the tax is shown
// as included (BD VAT 5 % for IT-enabled services, P1-03; AU GST 10 %; exports GST-free).

// QuoteTax is the tax part of a quote.
type QuoteTax struct {
	Status    string `json:"status"` // computed | not_registered | unconfigured (tax.go)
	Inclusive bool   `json:"inclusive"`
	Code      string `json:"code,omitempty"`
	Name      string `json:"name,omitempty"`
	RateBps   int    `json:"rate_bps"`
	Label     string `json:"label,omitempty"`
	// Held: a paid purchase for this customer would be held for review (a consumer outside the issuer's country).
	Held bool `json:"held,omitempty"`
	// Note explains assumptions (the public quote assumes a business customer) and that it is not advice.
	Note              string `json:"note,omitempty"`
	VerifiedByAdviser bool   `json:"verified_by_adviser"`
}

// TaxedQuote is a quote with its tax for one customer country.
type TaxedQuote struct {
	Quote
	Country string `json:"country"`
	Issuer  string `json:"issuer"`
	// NetMinor + TaxMinor = TotalMinor: what the merchant pays per interval (= PriceMinor when tax-inclusive).
	NetMinor   int64    `json:"net_minor"`
	TaxMinor   int64    `json:"tax_minor"`
	TotalMinor int64    `json:"total_minor"`
	Tax        QuoteTax `json:"tax"`
	// MonthlyMinor is TotalMinor per month (a yearly total / 12, half-even) for display.
	MonthlyMinor int64 `json:"monthly_minor"`
	// Tiers: a quote of v2 tiers (ADR-0027): what the selection gives (tokens, seats, features, modules).
	Tiers *TierQuoteDetail `json:"tiers,omitempty"`
}

// taxQuote adds the tax of decision dec to q (the invoice's own line rounding).
func taxQuote(q Quote, dec taxDecision, country, issuer string) (TaxedQuote, error) {
	out := TaxedQuote{Quote: q, Country: country, Issuer: issuer}
	var lines []InvoiceLine
	for _, l := range q.Lines {
		if l.AmountMinor > 0 {
			lines = append(lines, InvoiceLine{Code: l.Code, Quantity: 1, AmountMinor: l.AmountMinor, UnitAmountMinor: l.AmountMinor})
		}
	}
	_, net, tax, err := taxedLines(dec, lines)
	if err != nil {
		return TaxedQuote{}, err
	}
	out.NetMinor, out.TaxMinor, out.TotalMinor = net, tax, net+tax
	out.MonthlyMinor = out.TotalMinor
	if q.Interval == IntervalYear {
		out.MonthlyMinor = monthlyMinor(out.TotalMinor, IntervalYear)
	}
	out.Tax = QuoteTax{Status: dec.Snap.Status, Inclusive: dec.Snap.Inclusive, Code: dec.Code, Name: dec.Snap.TaxName,
		RateBps: dec.Snap.RateBps, Label: taxLabel(dec), Held: dec.Hold, VerifiedByAdviser: dec.Snap.VerifiedByAdviser}
	if dec.Code == "" {
		out.Tax.Inclusive = false
	}
	return out, nil
}

// tenantQuote prices a quote for a workspace (its own tax profile and country).
func (s *service) tenantQuote(ctx context.Context, cfg Settings, sub Subscription, q Quote) (TaxedQuote, error) {
	dec, err := s.checkoutDecision(ctx, cfg, sub.TenantID, sub.Rail, sub.Currency, sub.Contingency != "")
	if err != nil {
		return TaxedQuote{}, err
	}
	prof, err := s.profile(ctx, sub.TenantID)
	if err != nil {
		return TaxedQuote{}, err
	}
	return taxQuote(q, dec, prof.Pack.Country, cfg.issuer(sub.Rail).Name)
}

// TenantQuoteResult answers POST /v1/billing/quote: the selection priced for this workspace, and what choosing it
// now would do (a purchase, a prorated upgrade, removals at the period end).
type TenantQuoteResult struct {
	Quote   TaxedQuote   `json:"quote"`
	Preview ModuleChange `json:"preview"`
}

// quoteForTenant is POST /v1/billing/quote (read: owner, admin, accountant).
func (s *service) quoteForTenant(ctx context.Context, tenantID uuid.UUID, in ModulesInput) (TenantQuoteResult, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return TenantQuoteResult{}, err
	}
	sub, err := s.ensure(ctx, tenantID)
	if err != nil {
		return TenantQuoteResult{}, err
	}
	if len(in.Tiers) > 0 { // v2 tiers (ADR-0027): quoted, not sold while the catalogue is a proposal
		if err := cfg.pricingErr(); err != nil {
			return TenantQuoteResult{}, err
		}
		q, det, err := cfg.Pricing.quoteTiers(cfg.Catalog, TierQuoteInput{Tiers: in.Tiers, Currency: sub.Currency, Interval: in.Interval,
			Pilot: sub.pilotAt(s.now()), ExtraSeats: in.ExtraSeats, Outlets: in.Outlets})
		if err != nil {
			return TenantQuoteResult{}, err
		}
		tq, err := s.tenantQuote(ctx, cfg, sub, q)
		if err != nil {
			return TenantQuoteResult{}, err
		}
		tq.Tiers = &det
		return TenantQuoteResult{Quote: tq, Preview: ModuleChange{Kind: ChangeNone, Added: det.Tiers, Removed: []string{}, Restored: []string{},
			SwitchedOff: []string{}, SwitchedOn: []string{}, RenewalMinor: q.PriceMinor}}, nil
	}
	// paying by card under the Bangladesh card contingency (while offered): the card quote (contingency.go)
	if st, card, err := s.cardRequest(ctx, cfg, sub, in.Provider); err != nil {
		return TenantQuoteResult{}, err
	} else if card && st.Offered {
		return s.cardQuote(ctx, cfg, sub, in)
	}
	now := s.now()
	paidModular := sub.modular() && sub.Status == StatusActive && !sub.CancelAtPeriodEnd
	interval := orStr(in.Interval, IntervalMonth)
	if paidModular {
		interval = sub.Interval
	}
	var items []Item
	if paidModular {
		if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
			var err error
			items, err = s.st.items(ctx, tx, tenantID)
			return err
		}); err != nil {
			return TenantQuoteResult{}, err
		}
	}
	// the modules the workspace holds stay priceable when an operator paused or removed them (QuoteInput.Held)
	q, err := cfg.Catalog.quote(QuoteInput{Modules: in.Modules, SwitchOff: in.SwitchOff, Currency: sub.Currency, Interval: interval,
		Pilot: sub.pilotAt(now), Held: heldPrices(items)})
	if err != nil {
		return TenantQuoteResult{}, err
	}
	tq, err := s.tenantQuote(ctx, cfg, sub, q)
	if err != nil {
		return TenantQuoteResult{}, err
	}
	pv := ModuleChange{Kind: ChangePurchase, Added: q.Codes(), Removed: []string{}, Restored: []string{},
		SwitchedOff: minus(q.SwitchedOff, sub.optedOut()), SwitchedOn: minus(sub.optedOut(), q.SwitchedOff), RenewalMinor: q.PriceMinor}
	switch {
	case paidModular:
		billed := codesOf(items, ItemActive, ItemRemoving)
		pv.Added = minus(q.Codes(), billed)
		pv.Removed = minus(codesOf(items, ItemActive), q.Codes())
		pv.Restored = minus(codesOf(items, ItemRemoving), minus(codesOf(items, ItemRemoving), q.Codes()))
		oldQ, err1 := cfg.priceOf(sub, billed, sub.CurrentPeriodStart, items...)
		newQ, err2 := cfg.priceOf(sub, union(billed, pv.Added), sub.CurrentPeriodStart, items...)
		if err1 == nil && err2 == nil {
			pv.ProratedMinor = prorate(newQ.PriceMinor-oldQ.PriceMinor, sub.CurrentPeriodEnd.Sub(now), sub.CurrentPeriodEnd.Sub(sub.CurrentPeriodStart))
		}
		end := sub.CurrentPeriodEnd
		if len(pv.Removed) > 0 {
			pv.RemoveAt = &end
		}
		pv.Kind = ChangeImmediate
		if pv.ProratedMinor > 0 {
			pv.Kind = ChangeUpgrade
		} else if len(pv.Added)+len(pv.Removed)+len(pv.Restored)+len(pv.SwitchedOff)+len(pv.SwitchedOn) == 0 {
			pv.Kind = ChangeNone
		}
	case !sub.modular() && sub.Status == StatusActive && sub.AmountMinor > 0 && sub.PlanCode != cfg.FreePlan && !sub.providerManaged():
		at := sub.CurrentPeriodEnd
		pv.Kind, pv.StartsAt = ChangeScheduled, &at
	case q.PriceMinor == 0:
		pv.Kind = ChangeImmediate
	}
	return TenantQuoteResult{Quote: tq, Preview: pv}, nil
}

// --- public catalogue and quote (the site's pricing page; no auth, rate limited) --------------------------------------

// PublicQuoteInput is GET|POST /public/v1/billing/quote.
type PublicQuoteInput struct {
	Modules   []string `json:"modules" ts:"!"`
	SwitchOff []string `json:"switch_off"`
	Country   string   `json:"country"`  // ISO country (default from the currency: BDT → BD, AUD → AU, USD → US)
	Currency  string   `json:"currency"` // optional; must be the country's billing currency
	Interval  string   `json:"interval" ts:"'month' | 'year'"`
	// Consumer: price for a consumer instead of a business (the public page assumes a business by default).
	Consumer bool `json:"consumer"`
	// Tiers prices v2 product tiers instead of modules (ADR-0027); ExtraSeats and Outlets with them.
	Tiers      []string `json:"tiers,omitempty"`
	ExtraSeats int      `json:"extra_seats,omitempty"`
	Outlets    int      `json:"outlets,omitempty"`
}

// marketOf resolves a public request's country and currency (country lock: the country's billing rail and currency).
func marketOf(country, currency string) (countrypack.Pack, string, error) {
	cc := strings.ToUpper(strings.TrimSpace(country))
	cur := strings.ToUpper(strings.TrimSpace(currency))
	if cc == "" {
		switch cur {
		case "", "BDT":
			cc = countrypack.CodeBD
		case "AUD":
			cc = "AU"
		default:
			cc = "US"
		}
	}
	if !countrypack.Valid(cc) {
		return countrypack.Pack{}, "", apperr.Invalid("invalid country", apperr.Field("country", "invalid", "an ISO 3166-1 alpha-2 country code"))
	}
	pack := countrypack.For(cc)
	_, billing := railFor(pack)
	if cur != "" && cur != billing {
		return countrypack.Pack{}, "", apperr.Unprocessable("currency_not_offered",
			"workspaces in "+cc+" are billed in "+billing).WithMeta("country", cc).WithMeta("currency", billing)
	}
	return pack, billing, nil
}

// publicDecision decides the tax for a prospective customer in pack's country (no workspace yet): a business with
// export evidence by default, a consumer when asked.
func (s *service) publicDecision(ctx context.Context, cfg Settings, pack countrypack.Pack, currency string, consumer bool) (taxDecision, string, error) {
	reg, err := s.taxRegistry(ctx)
	if err != nil {
		return taxDecision{}, "", err
	}
	rail, _ := railFor(pack)
	prof := TaxProfile{BusinessStatus: StatusBusiness}
	note := "Prices include tax. Shown for a business customer; the invoice applies your own tax details. Not tax advice."
	if consumer {
		prof.BusinessStatus = StatusConsumer
		note = "Prices include tax. Shown for a consumer; the invoice applies your own tax details. Not tax advice."
	}
	dec, err := decideTax(cfg, reg, taxInput{Rail: rail, CustomerCountry: pack.Country, Currency: currency, Profile: prof, On: s.now()})
	return dec, note, err
}

// publicQuote is the pricing page's quote.
func (s *service) publicQuote(ctx context.Context, in PublicQuoteInput) (TaxedQuote, error) {
	if err := s.d.RefuseIfKilled(ctx, uuid.Nil); err != nil {
		return TaxedQuote{}, err
	}
	cfg, err := s.settings(ctx)
	if err != nil {
		return TaxedQuote{}, err
	}
	pack, cur, err := marketOf(in.Country, in.Currency)
	if err != nil {
		return TaxedQuote{}, err
	}
	if len(in.Modules) > 40 || len(in.SwitchOff) > 40 {
		return TaxedQuote{}, apperr.Invalid("too many modules", apperr.Field("modules", "invalid", "at most 40"))
	}
	var q Quote
	var det *TierQuoteDetail
	if len(in.Tiers) > 0 {
		if err := cfg.pricingErr(); err != nil {
			return TaxedQuote{}, err
		}
		tq, d, err := cfg.Pricing.quoteTiers(cfg.Catalog, TierQuoteInput{Tiers: in.Tiers, Currency: cur, Interval: in.Interval,
			ExtraSeats: in.ExtraSeats, Outlets: in.Outlets})
		if err != nil {
			return TaxedQuote{}, err
		}
		q, det = tq, &d
	} else if q, err = cfg.Catalog.quote(QuoteInput{Modules: in.Modules, SwitchOff: in.SwitchOff, Currency: cur, Interval: in.Interval}); err != nil {
		return TaxedQuote{}, err
	}
	dec, note, err := s.publicDecision(ctx, cfg, pack, cur, in.Consumer)
	if err != nil {
		return TaxedQuote{}, err
	}
	rail, _ := railFor(pack)
	out, err := taxQuote(q, dec, pack.Country, cfg.issuer(rail).Name)
	out.Tax.Note = note
	out.Tiers = det
	return out, err
}

// CatalogModuleView is a catalogue module priced in one currency.
type CatalogModuleView struct {
	Code          string           `json:"code"`
	Name          string           `json:"name"`
	NameBN        string           `json:"name_bn,omitempty"`
	Description   string           `json:"description,omitempty"`
	DescriptionBN string           `json:"description_bn,omitempty"`
	Suite         string           `json:"suite"`
	Kind          ModuleKind       `json:"kind"`
	Availability  string           `json:"availability" ts:"'available' | 'coming_soon'"`
	Requires      []string         `json:"requires"`
	Modules       []string         `json:"modules"`
	MonthlyMinor  int64            `json:"monthly_minor"`
	YearlyMinor   int64            `json:"yearly_minor"`
	Limits        map[string]int64 `json:"limits,omitempty" ts:"Partial<Record<LimitKey, number>>"`
	// Current: the workspace has it (tenant view only); Status its item status (active | removing | scheduled).
	Current bool       `json:"current,omitempty"`
	Status  ItemStatus `json:"status,omitempty"`
}

// BundleView is a bundle priced in one currency.
type BundleView struct {
	Code         string   `json:"code"`
	Name         string   `json:"name"`
	NameBN       string   `json:"name_bn,omitempty"`
	Description  string   `json:"description,omitempty"`
	Modules      []string `json:"modules"`
	MonthlyMinor int64    `json:"monthly_minor"`
	ListMinor    int64    `json:"list_minor"` // the members' monthly sum
	SavingMinor  int64    `json:"saving_minor"`
}

// CatalogView is GET /public/v1/billing/catalog and GET /v1/billing/catalog.
type CatalogView struct {
	Currency     string              `json:"currency"`
	Country      string              `json:"country"`
	Status       string              `json:"status" ts:"'proposal' | 'approved'"` // proposal | approved
	Note         string              `json:"note,omitempty"`
	AnnualMonths int                 `json:"annual_months"`
	TaxInclusive bool                `json:"tax_inclusive"`
	TaxLabel     string              `json:"tax_label,omitempty"`
	Issuer       string              `json:"issuer"`
	Modules      []CatalogModuleView `json:"modules"`
	Bundles      []BundleView        `json:"bundles"`
	// Tenant view: the workspace's selection.
	SwitchedOff []string `json:"switched_off,omitempty"`
	Pilot       bool     `json:"pilot,omitempty"`
	// v2 (ADR-0027): action tokens — products with their tiers, metered actions, token packs and bundles of plan tiers,
	// priced in the view's currency (actions for its country). PricingStatus: approved since the founders' D-1130 (2026-12-11); proposal after an unapproved edit.
	PricingStatus CatalogPricingStatus `json:"pricing_status,omitempty"`
	Token         *TokenUnitView       `json:"token,omitempty"`
	Actions       []TokenActionView    `json:"actions,omitempty"`
	Products      []ProductView        `json:"products,omitempty"`
	Packs         []PackView           `json:"packs,omitempty"`
	TierBundles   []TierBundleView     `json:"tier_bundles,omitempty"`
	NeverMetered  []string             `json:"never_metered,omitempty"`
	// Tiers the workspace holds (tenant view only).
	CurrentTiers []string `json:"current_tiers,omitempty"`
}

// TokenUnitView is the action token in one currency.
type TokenUnitView struct {
	Name             string `json:"name"`
	NameBN           string `json:"name_bn,omitempty"`
	What             string `json:"what,omitempty"`
	ListPricePer1000 int64  `json:"list_price_per_1000_minor"`
	AnnualMonths     int    `json:"annual_months"`
	// The token rules the pricing page states (N-11): plan tokens carry over once (D-1131), an untouched pack is refundable
	// within this many business days (D-1133; 0: never).
	PlanRollover           PlanRollover `json:"plan_rollover" ts:"?"`
	PackRefundBusinessDays int          `json:"pack_refund_business_days" ts:"?"`
}

// withTokens adds the v2 catalogue to a catalogue view.
func (v *CatalogView) withTokens(tc *TokenCatalogView) {
	if tc == nil {
		return
	}
	v.PricingStatus = tc.Status
	v.Token = &TokenUnitView{Name: tc.TokenName, NameBN: tc.TokenNameBN, What: tc.TokenWhat, ListPricePer1000: tc.ListPricePer1000, AnnualMonths: tc.AnnualMonths,
		PlanRollover: tc.PlanRollover, PackRefundBusinessDays: tc.PackRefundBusinessDays}
	v.Actions, v.Products, v.Packs, v.TierBundles, v.NeverMetered = tc.Actions, tc.Products, tc.Packs, tc.Bundles, tc.NeverMetered
}

func catalogView(cfg Settings, currency, country string, dec taxDecision) CatalogView {
	c := cfg.Catalog
	v := CatalogView{Currency: currency, Country: country, Status: c.Status, Note: c.Note, AnnualMonths: c.AnnualMonths,
		TaxInclusive: dec.Code != "" && dec.Snap.Inclusive, TaxLabel: taxLabel(dec), Modules: []CatalogModuleView{}, Bundles: []BundleView{}}
	for _, m := range c.Modules {
		mv := CatalogModuleView{Code: m.Code, Name: m.Name, NameBN: m.NameBN, Description: m.Description, DescriptionBN: m.DescriptionBN,
			Suite: m.Suite, Kind: m.Kind, Availability: m.Availability, Requires: append([]string{}, m.Requires...),
			Modules: slices.Clone(m.Modules), Limits: m.Limits}
		mv.MonthlyMinor = m.Prices[currency]
		mv.YearlyMinor = mv.MonthlyMinor * c.months(IntervalYear)
		v.Modules = append(v.Modules, mv)
	}
	for _, b := range c.Bundles {
		p, ok := b.Prices[currency]
		if !ok {
			continue
		}
		var sum int64
		for _, code := range b.Modules {
			m, _ := c.module(code)
			sum += m.Prices[currency]
		}
		v.Bundles = append(v.Bundles, BundleView{Code: b.Code, Name: b.Name, NameBN: b.NameBN, Description: b.Description,
			Modules: slices.Clone(b.Modules), MonthlyMinor: p, ListMinor: sum, SavingMinor: sum - p})
	}
	return v
}

// publicCatalog is the pricing page's catalogue.
func (s *service) publicCatalog(ctx context.Context, country, currency string) (CatalogView, error) {
	if err := s.d.RefuseIfKilled(ctx, uuid.Nil); err != nil {
		return CatalogView{}, err
	}
	cfg, err := s.settings(ctx)
	if err != nil {
		return CatalogView{}, err
	}
	if len(cfg.Catalog.Modules) == 0 {
		return CatalogView{}, apperr.Unavailable("catalog_not_configured", "per-module billing is not configured")
	}
	pack, cur, err := marketOf(country, currency)
	if err != nil {
		return CatalogView{}, err
	}
	dec, _, err := s.publicDecision(ctx, cfg, pack, cur, false)
	if err != nil {
		return CatalogView{}, err
	}
	rail, _ := railFor(pack)
	v := catalogView(cfg, cur, pack.Country, dec)
	v.Issuer = cfg.issuer(rail).Name
	if cfg.pricingErr() == nil { // the v2 part only while its catalogue is valid (the v1 catalogue never depends on it)
		v.withTokens(cfg.Pricing.tokenCatalog(cur, pack.Country, nil))
	}
	return v, nil
}

// tenantCatalog is GET /v1/billing/catalog: the catalogue in the workspace's currency with its current modules.
func (s *service) tenantCatalog(ctx context.Context, tenantID uuid.UUID) (CatalogView, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return CatalogView{}, err
	}
	if len(cfg.Catalog.Modules) == 0 {
		return CatalogView{}, apperr.Unavailable("catalog_not_configured", "per-module billing is not configured")
	}
	sub, err := s.ensure(ctx, tenantID)
	if err != nil {
		return CatalogView{}, err
	}
	dec, err := s.checkoutDecision(ctx, cfg, tenantID, sub.Rail, sub.Currency, sub.Contingency != "")
	if err != nil {
		return CatalogView{}, err
	}
	prof, err := s.profile(ctx, tenantID)
	if err != nil {
		return CatalogView{}, err
	}
	v := catalogView(cfg, sub.Currency, prof.Pack.Country, dec)
	v.Issuer = cfg.issuer(sub.Rail).Name
	v.SwitchedOff = append([]string{}, sub.optedOut()...)
	v.Pilot = sub.pilotAt(s.now())
	items, err := db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) ([]Item, error) {
		return s.st.items(ctx, tx, tenantID)
	})
	if err != nil {
		return CatalogView{}, err
	}
	status := map[string]string{}
	for _, it := range items {
		status[it.Code] = it.Status
	}
	held := map[string]bool{}
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		ts, err := s.st.tiers(ctx, tx, tenantID, false)
		for _, t := range ts {
			held[t.Tier] = true
			v.CurrentTiers = append(v.CurrentTiers, t.Tier)
		}
		return err
	}); err != nil {
		return CatalogView{}, err
	}
	if cfg.pricingErr() == nil {
		v.withTokens(cfg.Pricing.tokenCatalog(sub.Currency, prof.Pack.Country, held))
	}
	// a ladder plan (a legacy plan, the trial's) has no items: a catalogue module is current when the plan entitles
	// every platform module it switches on, so the configurator starts from what the workspace already has
	var planned map[string]bool
	if !sub.modular() && sub.Status != StatusCancelled {
		planned = map[string]bool{}
		for _, id := range s.entitlementsWith(cfg, sub, nil).Modules {
			planned[id] = true
		}
	}
	for i := range v.Modules {
		m := &v.Modules[i]
		switch {
		case status[m.Code] != "":
			m.Current, m.Status = status[m.Code] != ItemScheduled, status[m.Code]
		case m.Kind == ModuleCore && (sub.modular() || planned != nil):
			m.Current = true
		case m.Kind == ModuleFree:
			m.Current = !slices.Contains(v.SwitchedOff, m.Code)
		case planned != nil && len(m.Modules) > 0:
			m.Current = !slices.ContainsFunc(m.Modules, func(id string) bool { return !planned[id] })
		}
	}
	return v, nil
}
