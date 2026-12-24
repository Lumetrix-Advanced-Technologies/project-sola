package stock

import (
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Pricing engine (pure; no I/O). QuotePrice precedence (kb/architecture/modules/stock.md §3):
//
//  1. Season state at `at` (month in the tenant pricing time zone):
//     not seasonal → list price, rule "base"; in season → list price, rule "season";
//     off season → behaviour: hide (Available=false), off_season_price (off-season price, else list),
//     pre_order (list price, PreOrder=true).
//  2. The best ACTIVE price event matching the product overlays the price: highest priority, then most
//     specific scope (the product itself > its template > its category > parent categories > all),
//     then the latest start. Rule "event:<code>".
//     Store-wide ("all") events never resurrect an off-season "hide" product; product/category events do
//     (explicit targeting, e.g. an early-bird winter sale in October).
//  3. Percent-off event prices are rounded half away from zero to event_price_rounding_minor (৳1 by default).
//
// Branches (public beta B7, computeBranchQuote): a quote for a branch takes the branch's price as the regular (list)
// price, and only the events that apply there: workspace-wide ones (no branch_ids) and those limited to that branch;
// a quote without a branch (online channels) never sees a branch-limited event. Between two events of the same
// priority and scope specificity, the branch-limited one wins at its branches (it is the more specific).

// pricingProduct is the slice of a product the engine needs.
type pricingProduct struct {
	ID                  uuid.UUID
	ParentID            *uuid.UUID
	CategoryPath        []uuid.UUID // own category first, then ancestors
	ListPriceMinor      int64
	OffSeasonPriceMinor *int64
	Currency            string
	IsSeasonal          bool
	ActiveMonths        []int
	OffSeasonBehavior   string
	Archived            bool
	BranchPrice         bool // ListPriceMinor is the branch's price (B7)
}

// seasonState is step 1 of the precedence.
type seasonState struct {
	BaseMinor int64
	Available bool
	PreOrder  bool
	Rule      string
	Detail    string
	Hidden    bool
}

func inSeason(months []int, m time.Month) bool {
	for _, x := range months {
		if x == int(m) {
			return true
		}
	}
	return false
}

// seasonal reports whether the product's season actually restricts anything.
func (p pricingProduct) seasonal() bool {
	return p.IsSeasonal && len(p.ActiveMonths) > 0 && len(p.ActiveMonths) < 12
}

func evalSeason(p pricingProduct, at time.Time, loc *time.Location) seasonState {
	if !p.seasonal() {
		detail := "regular price"
		if p.BranchPrice {
			detail = "branch price"
		}
		return seasonState{BaseMinor: p.ListPriceMinor, Available: true, Rule: contracts.RuleBase, Detail: detail}
	}
	months := formatMonths(p.ActiveMonths)
	if inSeason(p.ActiveMonths, at.In(loc).Month()) {
		return seasonState{BaseMinor: p.ListPriceMinor, Available: true, Rule: contracts.RuleSeason,
			Detail: "in season (" + months + ")"}
	}
	switch p.OffSeasonBehavior {
	case contracts.OffSeasonHide:
		next := ""
		if s, ok := nextSeasonStart(p.ActiveMonths, at, loc); ok {
			next = " until " + s.Format("Jan 2006")
		}
		return seasonState{BaseMinor: p.ListPriceMinor, Available: false, Hidden: true, Rule: contracts.RuleOffSeason,
			Detail: "off season (in season " + months + "): not sold" + next}
	case contracts.OffSeasonPreOrder:
		next := ""
		if s, ok := nextSeasonStart(p.ActiveMonths, at, loc); ok {
			next = ", ships from " + s.Format("Jan 2006")
		}
		return seasonState{BaseMinor: p.ListPriceMinor, Available: true, PreOrder: true, Rule: contracts.RulePreOrder,
			Detail: "pre-order (in season " + months + ")" + next}
	default: // off_season_price
		base := p.ListPriceMinor
		if p.OffSeasonPriceMinor != nil {
			base = *p.OffSeasonPriceMinor
		}
		return seasonState{BaseMinor: base, Available: true, Rule: contracts.RuleOffSeason,
			Detail: "off season (in season " + months + "): off-season price"}
	}
}

// eventSpecificity ranks how precisely an event targets the product (0 = not applicable).
func eventSpecificity(e PriceEvent, p pricingProduct) int {
	switch e.Scope {
	case ScopeProduct:
		if e.ProductID == nil {
			return 0
		}
		if *e.ProductID == p.ID {
			return 100
		}
		if p.ParentID != nil && *e.ProductID == *p.ParentID {
			return 90
		}
	case ScopeCategory:
		if e.CategoryID == nil {
			return 0
		}
		for depth, c := range p.CategoryPath {
			if c == *e.CategoryID {
				return 50 - min(depth, 30)
			}
		}
	case ScopeAll:
		return 10
	}
	return 0
}

func eventActive(e PriceEvent, at time.Time) bool {
	return e.ArchivedAt == nil && !at.Before(e.StartsAt) && at.Before(e.EndsAt)
}

// bestEvent picks the winning active event for p at `at` (nil when none applies).
func bestEvent(p pricingProduct, events []PriceEvent, at time.Time) *PriceEvent {
	var best *PriceEvent
	bestSpec := 0
	for i := range events {
		e := &events[i]
		if !eventActive(*e, at) {
			continue
		}
		spec := eventSpecificity(*e, p)
		if spec == 0 {
			continue
		}
		if e.PriceMinor != nil && !strings.EqualFold(e.Currency, p.Currency) {
			continue // a fixed price in another currency cannot apply
		}
		if best == nil || better(e, spec, best, bestSpec) {
			best, bestSpec = e, spec
		}
	}
	return best
}

func better(a *PriceEvent, aSpec int, b *PriceEvent, bSpec int) bool {
	if a.Priority != b.Priority {
		return a.Priority > b.Priority
	}
	if aSpec != bSpec {
		return aSpec > bSpec
	}
	// events reaching the engine apply to the quote's branch, so a branch-limited one targets it (B7)
	if ab, bb := len(a.BranchIDs) > 0, len(b.BranchIDs) > 0; ab != bb {
		return ab
	}
	if !a.StartsAt.Equal(b.StartsAt) {
		return a.StartsAt.After(b.StartsAt)
	}
	return a.ID.String() > b.ID.String()
}

// roundToStep rounds num/den to the nearest multiple of step, half away from zero (D-035).
func roundToStep(num, den *big.Int, step int64) int64 {
	if step < 1 {
		step = 1
	}
	d := new(big.Int).Mul(den, big.NewInt(step))
	q, r := new(big.Int).QuoRem(num, d, new(big.Int))
	// |2r| >= |d| → round away from zero
	twice := new(big.Int).Abs(new(big.Int).Mul(r, big.NewInt(2)))
	if twice.Cmp(new(big.Int).Abs(d)) >= 0 {
		if num.Sign()*d.Sign() >= 0 {
			q.Add(q, big.NewInt(1))
		} else {
			q.Sub(q, big.NewInt(1))
		}
	}
	return q.Int64() * step
}

// applyEvent returns the event price over base.
func applyEvent(e PriceEvent, base int64, step int64) int64 {
	if e.PriceMinor != nil {
		return *e.PriceMinor
	}
	pct := int64(deref(e.PercentOffBPS, 0))
	num := new(big.Int).Mul(big.NewInt(base), big.NewInt(10000-pct))
	out := roundToStep(num, big.NewInt(10000), step)
	if out < 0 {
		return 0
	}
	return out
}

func eventDetail(e PriceEvent) string {
	if e.PercentOffBPS != nil {
		return fmt.Sprintf("%s: %s off", e.Name, formatBPS(*e.PercentOffBPS))
	}
	return e.Name + ": special price"
}

func formatBPS(bps int) string {
	if bps%100 == 0 {
		return fmt.Sprintf("%d%%", bps/100)
	}
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%d.%02d", bps/100, bps%100), "0"), ".") + "%"
}

// computeQuote is the whole precedence for one product at one instant.
func computeQuote(p pricingProduct, events []PriceEvent, at time.Time, loc *time.Location, step int64) contracts.Quote {
	cur := p.Currency
	if cur == "" {
		cur = money.DefaultCurrency
	}
	st := evalSeason(p, at, loc)
	q := contracts.Quote{
		ProductID: p.ID, At: at, Rule: st.Rule, Detail: st.Detail,
		Available: st.Available, PreOrder: st.PreOrder,
		Price:     money.New(st.BaseMinor, cur),
		ListPrice: money.New(p.ListPriceMinor, cur),
	}
	var applied *PriceEvent
	if ev := bestEvent(p, events, at); ev != nil {
		// store-wide events never un-hide an off-season product; targeted ones do
		if !(st.Hidden && ev.Scope == ScopeAll) {
			base := st.BaseMinor
			if st.Hidden {
				base = p.ListPriceMinor
				q.Available = true
			}
			q.Price = money.New(applyEvent(*ev, base, step), cur)
			q.Rule = contracts.RuleEventPfx + ev.Code
			q.EventName = ev.Name
			q.Detail = eventDetail(*ev)
			applied = ev
		}
	}
	if p.Archived {
		q.Available = false
		q.PreOrder = false
		q.Detail = "archived"
	}
	q.ValidUntil = validUntil(p, events, at, loc, applied, st.Hidden)
	return q
}

// eventsAtBranch keeps the events that may apply to a quote for branch (nil = no branch: the online channels): every
// workspace-wide event, and the branch-limited ones only when branch is among their branches.
func eventsAtBranch(events []PriceEvent, branch *uuid.UUID) []PriceEvent {
	out := make([]PriceEvent, 0, len(events))
	for _, e := range events {
		if len(e.BranchIDs) == 0 || (branch != nil && slices.Contains(e.BranchIDs, *branch)) {
			out = append(out, e)
		}
	}
	return out
}

// computeBranchQuote is computeQuote for a branch (B7): the branch's price, when it has one, is the product's regular
// price there, and only the events that apply at the branch are considered. branch nil = the workspace's quote (no
// branch price, no branch-limited event).
func computeBranchQuote(p pricingProduct, branch *uuid.UUID, branchPrice *int64, events []PriceEvent, at time.Time,
	loc *time.Location, step int64) contracts.Quote {
	if branch != nil && branchPrice != nil {
		p.ListPriceMinor, p.BranchPrice = *branchPrice, true
	}
	q := computeQuote(p, eventsAtBranch(events, branch), at, loc, step)
	if branch != nil {
		id := *branch
		q.BranchID = &id
	}
	return q
}

// validUntil is the earliest instant after `at` when the quote may change: the applied event ends,
// another matching event starts, or the season flips.
//
// While the product is hidden off-season, store-wide events cannot change the quote (they never un-hide a
// product), so their boundaries are skipped (UI review 2026-12-01: valid_until pointed at a store-wide sale
// that changes nothing for a hidden product); the season flip still bounds the quote.
func validUntil(p pricingProduct, events []PriceEvent, at time.Time, loc *time.Location, applied *PriceEvent, hidden bool) *time.Time {
	var out time.Time
	consider := func(t time.Time) {
		if t.After(at) && (out.IsZero() || t.Before(out)) {
			out = t
		}
	}
	if applied != nil {
		consider(applied.EndsAt)
	}
	for _, e := range events {
		if e.ArchivedAt != nil || eventSpecificity(e, p) == 0 || (hidden && e.Scope == ScopeAll) {
			continue
		}
		if e.StartsAt.After(at) {
			consider(e.StartsAt)
		}
		if eventActive(e, at) {
			consider(e.EndsAt) // a lower-ranked active event ending can matter once the winner ends
		}
	}
	if p.seasonal() {
		if t, ok := nextSeasonChange(p.ActiveMonths, at, loc); ok {
			consider(t)
		}
	}
	if out.IsZero() {
		return nil
	}
	out = out.UTC()
	return &out
}

func monthStart(year int, m time.Month, loc *time.Location) time.Time {
	return time.Date(year, m, 1, 0, 0, 0, 0, loc)
}

// nextSeasonChange returns the start of the first month after at's month whose season membership
// differs from the current month's.
func nextSeasonChange(months []int, at time.Time, loc *time.Location) (time.Time, bool) {
	local := at.In(loc)
	cur := inSeason(months, local.Month())
	first := monthStart(local.Year(), local.Month(), loc)
	for i := 1; i <= 12; i++ {
		t := first.AddDate(0, i, 0)
		if inSeason(months, t.Month()) != cur {
			return t, true
		}
	}
	return time.Time{}, false
}

// nextSeasonStart returns the first day (00:00 local) of the next season block that starts on or after
// the start of at's local day: a month in season whose previous month is not.
func nextSeasonStart(months []int, at time.Time, loc *time.Location) (time.Time, bool) {
	if len(months) == 0 || len(months) >= 12 {
		return time.Time{}, false
	}
	local := at.In(loc)
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	first := monthStart(local.Year(), local.Month(), loc)
	for i := 0; i <= 13; i++ {
		t := first.AddDate(0, i, 0)
		prev := t.AddDate(0, -1, 0)
		if inSeason(months, t.Month()) && !inSeason(months, prev.Month()) && !t.Before(day) {
			return t, true
		}
	}
	return time.Time{}, false
}

// seasonEndFrom returns the last day (local) of the season block starting at start.
func seasonEndFrom(months []int, start time.Time) time.Time {
	t := start
	for i := 0; i < 12; i++ {
		next := t.AddDate(0, 1, 0)
		if !inSeason(months, next.Month()) {
			return next.AddDate(0, 0, -1)
		}
		t = next
	}
	return t
}

var monthAbbr = [...]string{"", "Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"}

// formatMonths renders a month set as wrap-aware ranges: {11,12,1,2} → "Nov–Feb"; {4,10} → "Apr, Oct".
func formatMonths(months []int) string {
	if len(months) == 0 {
		return ""
	}
	if len(months) >= 12 {
		return "all year"
	}
	set := map[int]bool{}
	for _, m := range months {
		set[m] = true
	}
	var starts []int
	for m := 1; m <= 12; m++ {
		prev := (m+10)%12 + 1
		if set[m] && !set[prev] {
			starts = append(starts, m)
		}
	}
	var parts []string
	for _, s := range starts {
		e := s
		for set[e%12+1] && e%12+1 != s {
			e = e%12 + 1
		}
		if e == s {
			parts = append(parts, monthAbbr[s])
		} else {
			parts = append(parts, monthAbbr[s]+"–"+monthAbbr[e])
		}
	}
	return strings.Join(parts, ", ")
}
