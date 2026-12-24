package billing

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// Per-module billing (founders' answers of 2026-12-07: B-10, NEW-7, P2-05, P2-14; ADR-0026 §5; alpha-plan P2a).
//
// Every product and every future suite is a module of the CATALOGUE (setting catalog.modules) that a workspace pays
// for separately; the merchant picks modules, sees the tax-inclusive total (P2-05, "like Odoo") and pays only for what
// it uses. The catalogue has three kinds of module:
//
//   - core: what every workspace needs (the Owletly base: books, stock, CRM, sales, online payments). Always included,
//     never removable, priced once.
//   - paid: a product billed per module (owlKEEPER inbox and checkout, owlERP shield and profit, Owletly connect,
//     owlLIVE, owlXR, vouchers and games; coming-soon suites such as POS are listed but not sold yet).
//   - free: free and optional (owlEDU, B-10: free on every plan, a one-person shop may switch it off).
//
// A module may require others (closer needs checkout); they are added with it. BUNDLES are optional discounts: when a
// selection contains every module of a bundle, the bundle's price replaces their list prices (the best saving wins).
// Prices are per currency (BDT, USD, AUD), per month, in minor units and tax-inclusive (tax.price_basis); a yearly
// selection costs annual_months months. This is the LEGACY v1 catalogue (engineering's prices of 2026-12-07, never
// approved by the founders), superseded by the founders' approved plans and tokens (pricing v2.2, ADR-0027,
// pricing_v2.json): it prices only workspaces that pay per module. catalog.status stays "proposal" unless an operator
// records the founders' approval of these v1 prices (N-06).
//
// The modular plan ("modules") is the subscription envelope (rail, period, status, dunning) whose price and modules
// come from its items (billing.subscription_items, items.go). The plan ladder (closer, shield, books_stock, growth,
// scale) is legacy: kept for workspaces already on it, offered on the old plan endpoints only while
// catalog.offer_legacy_plans is on, never on the configurator or the public pricing page.

// Catalogue module kinds.
const (
	ModuleCore = "core"
	ModulePaid = "paid"
	ModuleFree = "free"
)

// Catalogue statuses (catalog.status).
const (
	CatalogProposal = "proposal" // v1 prices proposed by engineering, not approved by the founders (P2-14); legacy since v2.2
	CatalogApproved = "approved" // the founders approved these v1 prices (approved_by, approved_on recorded)
)

// Module availability.
const (
	ModuleAvailable  = "available"
	ModuleComingSoon = "coming_soon"
)

// PlanModules is the code of the modular plan (its price and modules come from the subscription's items).
const PlanModules = "modules"

// Selection reasons on a quote line.
const (
	ReasonCore     = "core"
	ReasonSelected = "selected"
	ReasonRequired = "required"
	ReasonFree     = "free"
)

// CatalogSettings is the module catalogue (setting catalog; global, ops-editable).
type CatalogSettings struct {
	// Status: proposal (engineering's v1 prices; the legacy catalogue, superseded by pricing v2.2) | approved (the founders
	// approved these v1 prices).
	Status     string `json:"status"`
	ApprovedBy string `json:"approved_by,omitempty"`
	ApprovedOn string `json:"approved_on,omitempty"`
	Note       string `json:"note,omitempty"`
	// AnnualMonths is what a yearly selection costs in months of its monthly price (10 = two months free).
	AnnualMonths int `json:"annual_months"`
	// OfferLegacyPlans keeps the plan ladder (closer, shield, books_stock, growth, scale) on sale through the old plan
	// endpoints (GET /plans, POST /subscription/checkout|change-plan). Off: only the modular plan is sold; workspaces
	// already on a ladder plan keep it (renewals unchanged) until they or an operator move it to modules.
	OfferLegacyPlans bool            `json:"offer_legacy_plans"`
	Modules          []CatalogModule `json:"modules"`
	Bundles          []Bundle        `json:"bundles"`
	Pilot            PilotSettings   `json:"pilot"`
}

// CatalogModule is one billable (or free) module of the catalogue.
type CatalogModule struct {
	Code          string `json:"code"`
	Name          string `json:"name"`
	NameBN        string `json:"name_bn,omitempty"`
	Description   string `json:"description,omitempty"`
	DescriptionBN string `json:"description_bn,omitempty"`
	// Suite is the product family shown in the configurator (Owletly, owlERP, owlKEEPER, owlLIVE, owlEDU, owlXR).
	Suite string `json:"suite"`
	Kind  string `json:"kind"` // core | paid | free
	// Modules are the platform module ids the catalogue module switches on (entitlements).
	Modules []string `json:"modules"`
	// Requires are catalogue codes added with this one (closer requires checkout).
	Requires []string `json:"requires,omitempty"`
	// Prices: monthly list price per currency in minor units (tax-inclusive per tax.price_basis). Free modules: none.
	Prices map[string]int64 `json:"prices,omitempty"`
	// Limits this module adds to the workspace's entitlements (seats, ai_conversations, shield_checks, …); summed over
	// the workspace's modules; a key no module sets is unlimited.
	Limits map[string]int64 `json:"limits,omitempty"`
	// Availability: available | coming_soon (listed, priced, not sold yet: every future suite is a module, NEW-7).
	Availability string `json:"availability"`
}

// Bundle is a discounted set of paid modules.
type Bundle struct {
	Code        string           `json:"code"`
	Name        string           `json:"name"`
	NameBN      string           `json:"name_bn,omitempty"`
	Description string           `json:"description,omitempty"`
	Modules     []string         `json:"modules"`
	Prices      map[string]int64 `json:"prices"` // monthly bundle price per currency (less than the members' sum)
}

// PilotSettings are the real-merchant pilot's terms (Q-7: a discounted price from day one; CF-24: charging needs a live
// Bangladeshi billing rail, real tax invoices and the legal pages, so the pilot is free until the founders settle it).
type PilotSettings struct {
	// Charging: pilot workspaces are invoiced (at the discount). Off (the interim reading of CF-24): they pay nothing.
	Charging bool `json:"charging"`
	// DiscountBps is the pilot discount once charging (5000 = 50 %).
	DiscountBps int `json:"discount_bps"`
	// Months a workspace keeps the pilot terms from the day an operator enrols it.
	Months int    `json:"months"`
	Note   string `json:"note,omitempty"`
}

var catalogCodeRe = regexp.MustCompile(`^[a-z][a-z0-9_]{1,30}$`)

// module returns the catalogue module with code.
func (c CatalogSettings) module(code string) (CatalogModule, bool) {
	for _, m := range c.Modules {
		if m.Code == code {
			return m, true
		}
	}
	return CatalogModule{}, false
}

// coreCodes lists the core modules (always included).
func (c CatalogSettings) coreCodes() []string {
	var out []string
	for _, m := range c.Modules {
		if m.Kind == ModuleCore && m.Availability != ModuleComingSoon {
			out = append(out, m.Code)
		}
	}
	return out
}

// freeCodes lists the free optional modules.
func (c CatalogSettings) freeCodes() []string {
	var out []string
	for _, m := range c.Modules {
		if m.Kind == ModuleFree && m.Availability != ModuleComingSoon {
			out = append(out, m.Code)
		}
	}
	return out
}

// currencies lists every currency some module or bundle is priced in.
func (c CatalogSettings) currencies() []string {
	set := map[string]bool{}
	for _, m := range c.Modules {
		for cur := range m.Prices {
			set[cur] = true
		}
	}
	out := make([]string, 0, len(set))
	for cur := range set {
		out = append(out, cur)
	}
	slices.Sort(out)
	return out
}

// months is how many monthly prices one interval costs.
func (c CatalogSettings) months(interval string) int64 {
	if interval == IntervalYear {
		if c.AnnualMonths > 0 {
			return int64(c.AnnualMonths)
		}
		return 12
	}
	return 1
}

// validate checks the catalogue rules JSON Schema cannot express.
func (c CatalogSettings) validate(plans []Plan) []apperr.FieldError {
	var fes []apperr.FieldError
	bad := func(field, msg string, args ...any) {
		fes = append(fes, apperr.Field(field, "invalid", fmt.Sprintf(msg, args...)))
	}
	if len(c.Modules) == 0 {
		return fes // per-module billing not configured: the plan ladder only
	}
	seen := map[string]bool{}
	cores := 0
	curs := c.currencies()
	for i, m := range c.Modules {
		f := fmt.Sprintf("catalog.modules[%d]", i)
		if !catalogCodeRe.MatchString(m.Code) {
			bad(f+".code", "module code %q must match %s", m.Code, catalogCodeRe)
		}
		if seen[m.Code] {
			bad(f+".code", "duplicate module code %q", m.Code)
		}
		seen[m.Code] = true
		switch m.Kind {
		case ModuleCore:
			cores++
		case ModulePaid, ModuleFree:
		default:
			bad(f+".kind", "core | paid | free")
		}
		if len(m.Modules) == 0 {
			bad(f+".modules", "module %q switches on no platform module", m.Code)
		}
		for cur, p := range m.Prices {
			if !currencyRe.MatchString(cur) {
				bad(f+".prices", "currency %q must be ISO 4217", cur)
			}
			if p < 0 || (m.Kind == ModuleFree && p != 0) {
				bad(f+".prices."+cur, "a price is ≥ 0 and a free module costs nothing")
			}
		}
		if m.Kind != ModuleFree && m.Availability != ModuleComingSoon {
			for _, cur := range curs {
				if _, ok := m.Prices[cur]; !ok {
					bad(f+".prices", "module %q has no %s price (every sold module needs every catalogue currency)", m.Code, cur)
				}
			}
		}
		if m.Availability != ModuleAvailable && m.Availability != ModuleComingSoon {
			bad(f+".availability", "available | coming_soon")
		}
		if m.Kind == ModuleCore && m.Availability == ModuleComingSoon {
			bad(f+".availability", "a core module is always available")
		}
	}
	if cores == 0 {
		bad("catalog.modules", "at least one core module (what every workspace needs) is required")
	}
	for i, m := range c.Modules {
		for _, r := range m.Requires {
			dep, ok := c.module(r)
			if !ok {
				bad(fmt.Sprintf("catalog.modules[%d].requires", i), "module %q requires unknown module %q", m.Code, r)
				continue
			}
			if dep.Availability == ModuleComingSoon && m.Availability != ModuleComingSoon {
				bad(fmt.Sprintf("catalog.modules[%d].requires", i), "module %q requires %q, which is not sold yet", m.Code, r)
			}
		}
		if c.requiresCycle(m.Code) {
			bad(fmt.Sprintf("catalog.modules[%d].requires", i), "module %q requires itself (directly or through others)", m.Code)
		}
	}
	bseen := map[string]bool{}
	for i, b := range c.Bundles {
		f := fmt.Sprintf("catalog.bundles[%d]", i)
		if !catalogCodeRe.MatchString(b.Code) || bseen[b.Code] || seen[b.Code] {
			bad(f+".code", "bundle code %q must be unique and match %s", b.Code, catalogCodeRe)
		}
		bseen[b.Code] = true
		if len(b.Modules) < 2 {
			bad(f+".modules", "a bundle has at least two modules")
		}
		for _, code := range b.Modules {
			if m, ok := c.module(code); !ok || m.Kind != ModulePaid {
				bad(f+".modules", "bundle %q lists %q, which is not a paid module", b.Code, code)
			}
		}
		for cur, p := range b.Prices {
			var sum int64
			for _, code := range b.Modules {
				m, _ := c.module(code)
				sum += m.Prices[cur]
			}
			if p <= 0 || p > sum {
				bad(f+".prices."+cur, "bundle %q costs %d %s; a bundle price is > 0 and at most its modules' sum (%d)", b.Code, p, cur, sum)
			}
		}
	}
	if c.AnnualMonths < 1 || c.AnnualMonths > 12 {
		bad("catalog.annual_months", "1..12")
	}
	if c.Pilot.DiscountBps < 0 || c.Pilot.DiscountBps > 10000 {
		bad("catalog.pilot.discount_bps", "0..10000")
	}
	if c.Status != CatalogProposal && c.Status != CatalogApproved {
		bad("catalog.status", "proposal | approved")
	}
	if c.Status == CatalogApproved && (strings.TrimSpace(c.ApprovedBy) == "" || strings.TrimSpace(c.ApprovedOn) == "") {
		bad("catalog.status", "an approved catalogue names who approved it and when (approved_by, approved_on)")
	}
	modular := 0
	for _, p := range plans {
		if p.Modular {
			modular++
			if len(p.Entitlements.Modules) > 0 {
				bad("plans", "the modular plan %q takes its modules from the catalogue: its entitlements.modules must be empty", p.Code)
			}
		}
	}
	if modular != 1 {
		bad("plans", "per-module billing needs exactly one modular plan (code %q)", PlanModules)
	}
	return fes
}

// requiresCycle reports whether code requires itself.
func (c CatalogSettings) requiresCycle(code string) bool {
	seen := map[string]bool{}
	var walk func(string) bool
	walk = func(cur string) bool {
		m, ok := c.module(cur)
		if !ok {
			return false
		}
		for _, r := range m.Requires {
			if r == code {
				return true
			}
			if !seen[r] {
				seen[r] = true
				if walk(r) {
					return true
				}
			}
		}
		return false
	}
	return walk(code)
}

// --- quotes ------------------------------------------------------------------------------------------------------------

// QuoteInput is a module selection to price.
type QuoteInput struct {
	// Modules are the catalogue codes wanted (paid; core and free codes are accepted and change nothing).
	Modules []string `json:"modules"`
	// SwitchOff lists free modules the workspace does not want (owlEDU); free modules are on unless listed here.
	SwitchOff []string `json:"switch_off,omitempty"`
	Currency  string   `json:"currency"`
	Interval  string   `json:"interval"` // month (default) | year
	// Pilot: the workspace is in the real-merchant pilot (Q-7) for the period priced.
	Pilot bool `json:"pilot,omitempty"`
	// Held are the modules the workspace already pays for, with their stored price per interval (its items): a held
	// module an operator paused (coming_soon) or removed from the catalogue, or that lost its price in the currency, is
	// still priced — at its catalogue price when there is one, else at the stored price — so renewals and changes of
	// the workspace keep working (an operator pausing sales never blocks a renewal). Never from a request.
	Held map[string]int64 `json:"-"`
}

// QuoteLine is one module of a quote.
type QuoteLine struct {
	Code   string `json:"code"`
	Name   string `json:"name"`
	NameBN string `json:"name_bn,omitempty"`
	Suite  string `json:"suite"`
	Kind   string `json:"kind"`
	// Reason: core (always included) | selected | required (added because RequiredBy needs it) | free.
	Reason     string `json:"reason"`
	RequiredBy string `json:"required_by,omitempty"`
	// ListMinor is the list price for the interval; AmountMinor what this line costs after the bundle and pilot
	// discounts (allocated so the lines add up to the total exactly).
	ListMinor   int64  `json:"list_minor"`
	AmountMinor int64  `json:"amount_minor"`
	Bundle      string `json:"bundle,omitempty"`
	// Quantity of an add-on bought in a number (extra seats, POS outlets; tier quotes); 0 or 1 otherwise.
	Quantity int `json:"quantity,omitempty"`
}

// QuoteBundle is the bundle a quote applied.
type QuoteBundle struct {
	Code        string `json:"code"`
	Name        string `json:"name"`
	ListMinor   int64  `json:"list_minor"`
	PriceMinor  int64  `json:"price_minor"`
	SavingMinor int64  `json:"saving_minor"`
}

// Quote is a priced selection (before tax figures, which the service adds: tax.go decides them per country).
type Quote struct {
	Currency string      `json:"currency"`
	Interval string      `json:"interval"`
	Lines    []QuoteLine `json:"lines"`
	// Free modules included at no cost (owlEDU), and the ones switched off.
	SwitchedOff []string     `json:"switched_off"`
	Bundle      *QuoteBundle `json:"bundle,omitempty"`
	// ListMinor = Σ list prices; BundleSavingMinor and PilotDiscountMinor are the discounts; PriceMinor is the catalogue
	// price for the interval (tax-inclusive when the currency's price basis is inclusive).
	ListMinor          int64 `json:"list_minor"`
	BundleSavingMinor  int64 `json:"bundle_saving_minor"`
	PilotDiscountMinor int64 `json:"pilot_discount_minor"`
	PriceMinor         int64 `json:"price_minor"`
	// Entitled are the platform module ids the selection switches on (sorted).
	Entitled []string `json:"entitled_modules"`
	// Limits are the selection's quotas (summed over its modules; absent = unlimited).
	Limits map[string]int64 `json:"limits"`
	// CatalogStatus: proposal (the v1 module prices, never approved by the founders: the legacy catalogue, superseded by
	// pricing v2.2) | approved.
	CatalogStatus string `json:"catalog_status"`
}

// Codes returns the quote's billed module codes (core and paid, in line order).
func (q Quote) Codes() []string {
	out := make([]string, 0, len(q.Lines))
	for _, l := range q.Lines {
		if l.Kind != ModuleFree {
			out = append(out, l.Code)
		}
	}
	return out
}

// errUnknownModule is the 422 for a code the catalogue does not have.
func errUnknownModule(code string) error {
	return apperr.Invalid("unknown module", apperr.Field("modules", "unknown", "no module "+code+" in the catalogue"))
}

// quote prices a selection (pure). Errors: 400 unknown module, 422 module_not_available (coming soon),
// 422 currency_not_offered (a sold module has no price in the currency).
func (c CatalogSettings) quote(in QuoteInput) (Quote, error) {
	cur := strings.ToUpper(strings.TrimSpace(in.Currency))
	interval := orStr(in.Interval, IntervalMonth)
	if interval != IntervalMonth && interval != IntervalYear {
		return Quote{}, apperr.Invalid("invalid interval", apperr.Field("interval", "invalid", "month | year"))
	}
	if len(c.Modules) == 0 {
		return Quote{}, apperr.Unavailable("catalog_not_configured", "per-module billing is not configured (settings catalog)")
	}
	q := Quote{Currency: cur, Interval: interval, SwitchedOff: []string{}, CatalogStatus: c.Status, Limits: map[string]int64{}}
	off := map[string]bool{}
	for _, code := range in.SwitchOff {
		code = strings.TrimSpace(code)
		m, ok := c.module(code)
		if !ok {
			return Quote{}, errUnknownModule(code)
		}
		if m.Kind != ModuleFree {
			return Quote{}, apperr.Unprocessable("module_not_optional", "only free modules can be switched off: "+code+" is "+m.Kind).
				WithMeta("module", code)
		}
		off[code] = true
	}
	type pick struct {
		m          CatalogModule
		reason, by string
	}
	var picks []pick
	have := map[string]bool{}
	var add func(code, reason, by string) error
	add = func(code, reason, by string) error {
		if have[code] {
			return nil
		}
		m, ok := c.module(code)
		_, held := in.Held[code]
		if !ok {
			if !held {
				return errUnknownModule(code)
			}
			// removed from the catalogue while the workspace holds it: kept at its stored price
			m = CatalogModule{Code: code, Name: code, Kind: ModulePaid, Modules: []string{code}, Availability: ModuleAvailable}
		}
		if m.Availability == ModuleComingSoon && !held {
			return apperr.Unprocessable("module_not_available", m.Name+" is coming soon and cannot be bought yet").WithMeta("module", code)
		}
		if m.Kind == ModuleFree && off[code] {
			return nil
		}
		have[code] = true
		switch m.Kind {
		case ModuleCore:
			reason, by = ReasonCore, ""
		case ModuleFree:
			reason, by = ReasonFree, ""
		}
		picks = append(picks, pick{m: m, reason: reason, by: by})
		for _, r := range m.Requires {
			if err := add(r, ReasonRequired, code); err != nil {
				return err
			}
		}
		return nil
	}
	for _, code := range c.coreCodes() {
		if err := add(code, ReasonCore, ""); err != nil {
			return Quote{}, err
		}
	}
	for _, code := range in.Modules {
		if err := add(strings.TrimSpace(code), ReasonSelected, ""); err != nil {
			return Quote{}, err
		}
	}
	for _, code := range c.freeCodes() {
		if !off[code] {
			if err := add(code, ReasonFree, ""); err != nil {
				return Quote{}, err
			}
		}
	}
	for code := range off {
		q.SwitchedOff = append(q.SwitchedOff, code)
	}
	slices.Sort(q.SwitchedOff)
	// stable order: catalogue order
	order := map[string]int{}
	for i, m := range c.Modules {
		order[m.Code] = i
	}
	slices.SortStableFunc(picks, func(a, b pick) int { return order[a.m.Code] - order[b.m.Code] })
	months := c.months(interval)
	entitled := map[string]bool{}
	for _, p := range picks {
		l := QuoteLine{Code: p.m.Code, Name: p.m.Name, NameBN: p.m.NameBN, Suite: p.m.Suite, Kind: p.m.Kind, Reason: p.reason, RequiredBy: p.by}
		if p.m.Kind != ModuleFree {
			price, ok := p.m.Prices[cur]
			stored, held := in.Held[p.m.Code]
			switch {
			case ok:
				l.ListMinor = price * months
			case held:
				l.ListMinor = stored // the stored price per interval of a held module the catalogue no longer prices
			default:
				return Quote{}, apperr.Unprocessable("currency_not_offered", "modules are not sold in "+orStr(cur, "this currency")).
					WithMeta("currency", cur).WithMeta("offered", c.currencies())
			}
			l.AmountMinor = l.ListMinor
		}
		q.Lines = append(q.Lines, l)
		q.ListMinor += l.ListMinor
		for _, id := range p.m.Modules {
			entitled[id] = true
		}
		for k, v := range p.m.Limits {
			q.Limits[k] += v
		}
	}
	// the bundle with the largest saving whose modules are all selected
	var best *Bundle
	var bestSaving int64
	for i := range c.Bundles {
		b := c.Bundles[i]
		bp, ok := b.Prices[cur]
		if !ok {
			continue
		}
		var sum int64
		all := true
		for _, code := range b.Modules {
			if !have[code] {
				all = false
				break
			}
			m, _ := c.module(code)
			sum += m.Prices[cur] * months
		}
		if !all {
			continue
		}
		if saving := sum - bp*months; saving > bestSaving {
			best, bestSaving = &c.Bundles[i], saving
		}
	}
	if best != nil {
		members := map[string]bool{}
		for _, code := range best.Modules {
			members[code] = true
		}
		var idx []int
		var weights []int64
		for i, l := range q.Lines {
			if members[l.Code] {
				idx = append(idx, i)
				weights = append(weights, l.ListMinor)
			}
		}
		price := best.Prices[cur] * months
		for j, a := range allocate(price, weights) {
			q.Lines[idx[j]].AmountMinor, q.Lines[idx[j]].Bundle = a, best.Code
		}
		q.Bundle = &QuoteBundle{Code: best.Code, Name: best.Name, ListMinor: price + bestSaving, PriceMinor: price, SavingMinor: bestSaving}
		q.BundleSavingMinor = bestSaving
	}
	var after int64
	for _, l := range q.Lines {
		after += l.AmountMinor
	}
	if in.Pilot {
		disc := after // not charging yet (CF-24): the pilot is free
		if c.Pilot.Charging {
			disc = roundBps(after, c.Pilot.DiscountBps)
		}
		if disc > 0 {
			var idx []int
			var weights []int64
			for i, l := range q.Lines {
				if l.AmountMinor > 0 {
					idx = append(idx, i)
					weights = append(weights, l.AmountMinor)
				}
			}
			for j, d := range allocate(disc, weights) {
				q.Lines[idx[j]].AmountMinor -= d
			}
			q.PilotDiscountMinor = disc
		}
	}
	for _, l := range q.Lines {
		q.PriceMinor += l.AmountMinor
	}
	q.Entitled = make([]string, 0, len(entitled))
	for id := range entitled {
		q.Entitled = append(q.Entitled, id)
	}
	slices.Sort(q.Entitled)
	return q, nil
}

// roundBps is amount × bps / 10000 rounded half up (amount ≥ 0).
func roundBps(amount int64, bps int) int64 {
	if amount <= 0 || bps <= 0 {
		return 0
	}
	return (amount*int64(bps) + 5000) / 10000
}

// allocate splits total across weights proportionally (floor), the rounding remainder going to the largest weight
// (first on ties), so the parts always add up to total exactly. Zero weights share equally.
func allocate(total int64, weights []int64) []int64 {
	out := make([]int64, len(weights))
	if len(weights) == 0 {
		return out
	}
	var sum int64
	for _, w := range weights {
		sum += w
	}
	if sum <= 0 {
		for i := range out {
			out[i] = total / int64(len(out))
		}
		out[0] += total - (total/int64(len(out)))*int64(len(out))
		return out
	}
	var given int64
	big := 0
	for i, w := range weights {
		out[i] = total * w / sum
		given += out[i]
		if w > weights[big] {
			big = i
		}
	}
	out[big] += total - given
	return out
}

// --- defaults (the legacy v1 PROPOSAL, kb/product/pricing.md; superseded by pricing v2.2) --------------------------------

// money3 is a price per currency (BDT paisa, USD cents, AUD cents), tax-inclusive.
func money3(bdt, usd, aud int64) map[string]any {
	return map[string]any{"BDT": bdt, "USD": usd, "AUD": aud}
}

func catModule(code, name, nameBN, suite, kind, desc string, modules []string, requires []string, prices map[string]any,
	limits map[string]any, availability string) map[string]any {
	m := map[string]any{"code": code, "name": name, "name_bn": nameBN, "suite": suite, "kind": kind, "description": desc,
		"modules": anyStrings(modules...), "availability": availability}
	if len(requires) > 0 {
		m["requires"] = anyStrings(requires...)
	}
	if prices != nil {
		m["prices"] = prices
	}
	if limits != nil {
		m["limits"] = limits
	}
	return m
}

// catalogDefaults is engineering's v1 price PROPOSAL of 2026-12-07 (P2-14: premium, attracts buyers, does not
// undersell), monthly, tax-inclusive, per currency. The founders approved v2 instead (plans and tokens, pricing v2.2,
// D-1130), so it stays a proposal: the legacy catalogue of workspaces that pay per module, and its note says so to
// operators and merchants (N-06). Research and reasoning: kb/product/pricing.md.
func catalogDefaults() map[string]any {
	return map[string]any{
		"status": CatalogProposal,
		"note": "Legacy per-module catalogue (v1, engineering's prices of 2026-12-07), superseded by the plans and tokens the " +
			"founders approved (pricing v2.2). It prices only workspaces that pay per module; new workspaces buy a plan per " +
			"product. Prices are monthly, tax-inclusive, per currency; a yearly selection costs annual_months months.",
		"annual_months":      10,
		"offer_legacy_plans": true,
		"modules": []any{
			catModule("base", "Owletly base", "Owletly বেস", "Owletly", ModuleCore,
				"What every shop needs: orders and sales, products and stock, customers, books and online payments into your own accounts; 3 seats.",
				[]string{"books", "stock", "crm", "sales", "payments"}, nil, money3(149_000, 1_900, 2_900),
				map[string]any{LimitSeats: 3}, ModuleAvailable),
			catModule("checkout", "owlKEEPER Checkout", "owlKEEPER চেকআউট", "owlKEEPER", ModulePaid,
				"Checkout pages, payment links and advance fees on your own bKash, Nagad or card account.",
				[]string{"checkout"}, nil, money3(99_000, 1_200, 1_900), nil, ModuleAvailable),
			catModule("closer", "owlKEEPER Inbox & AI agent", "owlKEEPER ইনবক্স ও এআই এজেন্ট", "owlKEEPER", ModulePaid,
				"One inbox for Messenger, Instagram and WhatsApp with an AI sales agent that answers, quotes and closes orders; 1,000 AI conversations a month.",
				[]string{"closer"}, []string{"checkout"}, money3(299_000, 3_900, 5_900),
				map[string]any{LimitAIConversations: 1_000}, ModuleAvailable),
			catModule("shield", "owlERP Shield", "owlERP শিল্ড", "owlERP", ModulePaid,
				"Cash-on-delivery risk scoring, order verification and courier booking; 1,000 checks a month.",
				[]string{"shield"}, nil, money3(199_000, 2_500, 3_900), map[string]any{LimitShieldChecks: 1_000}, ModuleAvailable),
			catModule("connect", "Owletly connect", "Owletly কানেক্ট", "Owletly", ModulePaid,
				"Sell on WooCommerce, Shopify, Daraz, Meta and more from one stock and one order list.",
				[]string{"connect"}, nil, money3(249_000, 2_900, 4_500), nil, ModuleAvailable),
			catModule("pulse", "owlERP Profit", "owlERP প্রফিট", "owlERP", ModulePaid,
				"Profit per order, product and channel, with daily insights.",
				[]string{"pulse"}, nil, money3(99_000, 1_200, 1_900), nil, ModuleAvailable),
			catModule("live", "owlLIVE", "owlLIVE", "owlLIVE", ModulePaid,
				"Live selling with comment-to-order and live codes.",
				[]string{"live"}, []string{"closer"}, money3(199_000, 2_500, 3_900), nil, ModuleAvailable),
			catModule("play", "owlKEEPER Vouchers & games", "owlKEEPER ভাউচার ও গেম", "owlKEEPER", ModulePaid,
				"Vouchers, spin-to-win and loyalty games for your customers.",
				[]string{"play"}, nil, money3(79_000, 900, 1_500), nil, ModuleAvailable),
			catModule("try", "owlXR Try-on & 3D", "owlXR ট্রাই-অন ও থ্রিডি", "owlXR", ModulePaid,
				"Virtual try-on and 3D product views on your shopper pages.",
				[]string{"try"}, nil, money3(149_000, 1_900, 2_900), nil, ModuleAvailable),
			catModule("edu", "owlEDU Academy", "owlEDU একাডেমি", "owlEDU", ModuleFree,
				"Short lessons and quizzes for you and your staff, with progress for owners. Free on every plan; switch it off if you do not need it.",
				[]string{"edu"}, nil, nil, nil, ModuleAvailable),
			// Branches and warehouses are part of Owletly base since the public beta (track B1): this module is the point
			// of sale alone (the pos module, track B3), and its copy says only what exists: the POS app sells offline
			// since track B4 (TestCatalogCopyMatchesWhatShipped).
			catModule("pos", "owlERP POS", "owlERP পিওএস", "owlERP", ModulePaid,
				"Point of sale for your shops and outlets: counter sales per branch that keep selling offline, cash sessions and returns, with counter payments recorded against your own accounts.",
				[]string{"pos"}, nil, money3(199_000, 2_500, 3_900), nil, ModuleAvailable),
		},
		"bundles": []any{
			map[string]any{"code": "social_seller", "name": "Social seller", "name_bn": "সোশ্যাল সেলার",
				"description": "Inbox & AI agent, checkout and shield: sell in chat and ship cash on delivery safely.",
				"modules":     anyStrings("checkout", "closer", "shield"), "prices": money3(479_000, 5_900, 8_900)},
			map[string]any{"code": "multichannel", "name": "Multichannel seller", "name_bn": "মাল্টিচ্যানেল সেলার",
				"description": "Connect, checkout, shield and profit: one stock across every channel.",
				"modules":     anyStrings("connect", "checkout", "shield", "pulse"), "prices": money3(499_000, 5_900, 8_900)},
			map[string]any{"code": "suite", "name": "Owletly suite", "name_bn": "Owletly স্যুট",
				"description": "Every product available today.",
				"modules":     anyStrings("checkout", "closer", "shield", "connect", "pulse", "live", "play", "try"),
				"prices":      money3(849_000, 9_900, 14_900)},
		},
		"pilot": map[string]any{"charging": false, "discount_bps": 5000, "months": 6,
			"note": "Q-7: a discounted price from day one. Interim reading of CF-24 (no live Bangladeshi billing rail, tax invoices or legal pages yet): pilot workspaces pay nothing until the founders switch charging on."},
	}
}

// catalogSchema is the JSON Schema of setting catalog.
func catalogSchema() map[string]any {
	priceMap := map[string]any{"type": "object", "propertyNames": map[string]any{"pattern": "^[A-Z]{3}$"},
		"additionalProperties": map[string]any{"type": "integer", "minimum": 0, "maximum": 100_000_000_000},
		"description":          "Monthly price per currency in minor units (paisa, cents), tax-inclusive per tax.price_basis."}
	code := map[string]any{"type": "string", "pattern": catalogCodeRe.String()}
	codes := map[string]any{"type": "array", "uniqueItems": true, "maxItems": 40, "items": code}
	return map[string]any{"type": "object", "additionalProperties": false,
		"description": "Per-module billing (B-10, NEW-7, P2-05): the legacy v1 module catalogue (superseded by the plans and tokens of pricing v2.2), bundles and the pilot terms. Prices are a proposal until status is approved.",
		"properties": map[string]any{
			"status":             map[string]any{"type": "string", "enum": []any{CatalogProposal, CatalogApproved}, "description": "proposal = engineering's v1 prices (kb/product/pricing.md; the legacy catalogue, superseded by pricing v2.2); approved = the founders approved these v1 prices (name and date required)."},
			"approved_by":        map[string]any{"type": "string", "maxLength": 200},
			"approved_on":        map[string]any{"type": "string", "pattern": "^$|^[0-9]{4}-[0-9]{2}-[0-9]{2}$"},
			"note":               map[string]any{"type": "string", "maxLength": 1000},
			"annual_months":      intRange(1, 12, "A yearly selection costs this many months (10 = two months free)."),
			"offer_legacy_plans": map[string]any{"type": "boolean", "description": "Keep the plan ladder (closer, shield, books_stock, growth, scale) on sale through the old plan endpoints. Off: only modules are sold; workspaces on a ladder plan keep it until moved."},
			"modules": map[string]any{"type": "array", "maxItems": 60, "items": map[string]any{"type": "object", "additionalProperties": false,
				"required": []any{"code", "name", "suite", "kind", "modules", "availability"},
				"properties": map[string]any{
					"code": code, "name": map[string]any{"type": "string", "minLength": 1, "maxLength": 80},
					"name_bn": map[string]any{"type": "string", "maxLength": 80}, "description": map[string]any{"type": "string", "maxLength": 500},
					"description_bn": map[string]any{"type": "string", "maxLength": 500}, "suite": map[string]any{"type": "string", "minLength": 1, "maxLength": 40},
					"kind": map[string]any{"type": "string", "enum": []any{ModuleCore, ModulePaid, ModuleFree}},
					"modules": map[string]any{"type": "array", "uniqueItems": true, "minItems": 1, "maxItems": 20,
						"items": map[string]any{"type": "string", "pattern": "^[a-z][a-z0-9]{1,30}$"}},
					"requires": codes, "prices": priceMap,
					"limits": map[string]any{"type": "object", "propertyNames": map[string]any{"pattern": "^[a-z][a-z0-9_]{1,40}$"},
						"additionalProperties": map[string]any{"type": "integer", "minimum": 0}},
					"availability": map[string]any{"type": "string", "enum": []any{ModuleAvailable, ModuleComingSoon}},
				}}},
			"bundles": map[string]any{"type": "array", "maxItems": 20, "items": map[string]any{"type": "object", "additionalProperties": false,
				"required": []any{"code", "name", "modules", "prices"},
				"properties": map[string]any{
					"code": code, "name": map[string]any{"type": "string", "minLength": 1, "maxLength": 80},
					"name_bn": map[string]any{"type": "string", "maxLength": 80}, "description": map[string]any{"type": "string", "maxLength": 500},
					"modules": codes, "prices": priceMap,
				}}},
			"pilot": map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
				"charging":     map[string]any{"type": "boolean", "description": "Invoice pilot workspaces at the discount. Off (until the founders settle CF-24): the pilot is free."},
				"discount_bps": intRange(0, 10000, "Pilot discount once charging (5000 = 50 %)."),
				"months":       intRange(0, 36, "How long a workspace keeps the pilot terms after enrolment."),
				"note":         map[string]any{"type": "string", "maxLength": 500},
			}},
		}}
}
