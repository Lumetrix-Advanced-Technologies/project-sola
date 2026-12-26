package pulse

import (
	"fmt"
	"math"
	"math/big"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// This file is the pure domain of pulse: no I/O, fully table-tested (domain_test.go).
//
// Net Realised Profit (NRP) — the number the merchant actually keeps:
//
//	NRP = Σ revenue ex VAT (delivered)        what customers paid for parcels that reached them
//	    − Σ cost of goods   (delivered)       goods that left the business
//	    − Σ ad spend                          every taka Meta billed, attributed or not
//	    − Σ forward courier fee (dispatched)  paid whether or not the parcel is accepted
//	    − Σ return courier fee (refused/returned)
//	    − Σ COD fee (delivered)               cod_fee_bps of the cash the courier collected
//	    − Σ gateway fee                       the providers' fees of online payments (payments.*), else
//	                                          gateway_fee_bps of wallet / advance money received
//	    − Σ packaging (dispatched)
//
// Refused and returned parcels therefore earn nothing but still cost shipping, return shipping, packaging
// and the ad spend that produced them: that is the "RTO cost" every COD seller feels and pulse makes visible.

// Order stages in the funnel (order_economics.stage).
const (
	StageCart       = 0 // draft / cart
	StagePlaced     = 1 // customer confirmed (pending_verification, voice_confirming, advance_required)
	StageVerified   = 2 // approved for dispatch
	StageDispatched = 3 // parcel handed to the courier (also the furthest stage of refused / returned orders)
	StageDelivered  = 4
)

// StageOf maps a sales order status to its funnel stage. ok is false for statuses that carry no stage
// information (cancelled can happen at any stage; unknown statuses).
func StageOf(status string) (stage int, ok bool) {
	switch status {
	case "draft":
		return StageCart, true
	case "pending_verification", "voice_confirming", "advance_required":
		return StagePlaced, true
	case "ready_for_dispatch":
		return StageVerified, true
	case "dispatched", "refused", "returned":
		return StageDispatched, true
	case "delivered":
		return StageDelivered, true
	}
	return 0, false
}

// AttributionModel is one of the constants below.
type AttributionModel = string

// Attribution models (attributions.model).
const (
	ModelRefCode    AttributionModel = "ref_code"
	ModelLastTouch  AttributionModel = "last_touch"
	ModelFirstTouch AttributionModel = "first_touch"
)

// ShippingSource is one of the constants below.
type ShippingSource = string

// Shipping cost sources (order_economics.shipping_source), weakest to strongest.
const (
	ShipNone      ShippingSource = "none"
	ShipEstimate  ShippingSource = "estimate"
	ShipBooked    ShippingSource = "booked"
	ShipDelivered ShippingSource = "delivered"
	ShipSettled   ShippingSource = "settled"
)

// CogsSource is one of the constants below.
type CogsSource = string

// COGS sources (order_economics.cogs_source).
const (
	CogsNone       CogsSource = "none"
	CogsStock      CogsSource = "stock"       // stock.move.completed (outgoing minus returns): the authoritative figure
	CogsOrderLines CogsSource = "order_lines" // unit cost snapshotted on the sales order lines
	CogsCatalog    CogsSource = "catalog"     // current moving-average cost from the catalog (fallback)
)

// shipSourceOf maps order_costs.forward_fee_rank to a source label.
func shipSourceOf(rank int) string {
	switch rank {
	case 1:
		return ShipBooked
	case 2:
		return ShipDelivered
	case 3:
		return ShipSettled
	}
	return ShipEstimate
}

// EconInput is everything computeEconomics needs about one order.
type EconInput struct {
	Status     string
	Dispatched bool // a parcel left (dispatched_at set, or delivered / refused / returned)
	Delivered  bool
	Failed     bool // refused or returned

	TotalMinor, TaxMinor int64
	PrepaidMinor         int64 // paid before delivery according to sales
	AdvancePaidMinor     int64 // net advance fees paid according to shield (paid − refunded)
	// Online payments (payments.* events, ADR-0021): money still held, the providers' actual fees and the captured
	// money those fees cover. Known fees replace the gateway_fee_bps estimate for the money they cover.
	OnlineNetMinor        int64
	OnlineFeeMinor        int64
	OnlineFeeCoveredMinor int64
	CODCollectedMinor     *int64
	Zone                  string

	LinesCostMinor    int64
	LinesCostComplete bool
	HasLines          bool
	StockCostMinor    *int64 // Σ outgoing − Σ return stock moves; nil when stock reported nothing
	CatalogCostMinor  *int64 // best-effort fallback, may be nil

	ForwardFeeMinor *int64 // courier-reported (booked / delivered / settled)
	ForwardFeeRank  int
	ReturnFeeMinor  *int64
	CODFeeMinor     *int64 // courier COD charge from a settlement

	AdAllocatedMinor int64
}

// Econ is the derived economics of one order (all in the order currency's minor unit).
type Econ struct {
	RevenueExVAT   int64
	COGS           int64
	ForwardFee     int64
	ReturnFee      int64
	CODFee         int64
	GatewayFee     int64
	Packaging      int64
	AdAllocated    int64
	NetProfit      int64
	COGSSource     string
	ShippingSource string
}

// ComputeEconomics derives one order's economics from its inputs and the tenant's settings. It never fails:
// unknown facts are estimated from settings and labelled by COGSSource / ShippingSource.
func ComputeEconomics(in EconInput, cfg Settings) Econ {
	e := Econ{COGSSource: CogsNone, ShippingSource: ShipNone, AdAllocated: in.AdAllocatedMinor}
	if in.Delivered {
		e.RevenueExVAT = in.TotalMinor - in.TaxMinor
		// a stock move valued at zero (goods received without a cost) is not a real cost when the order lines
		// or the catalog know one (UI review 2026-12-01: ৳1,050 of hoodie cost became ৳0 and inflated profit)
		otherCost := in.LinesCostMinor > 0 || (in.CatalogCostMinor != nil && *in.CatalogCostMinor > 0)
		switch {
		case in.StockCostMinor != nil && (*in.StockCostMinor > 0 || !otherCost):
			e.COGS, e.COGSSource = max(*in.StockCostMinor, 0), CogsStock
		case in.HasLines && in.LinesCostComplete:
			e.COGS, e.COGSSource = in.LinesCostMinor, CogsOrderLines
		case in.CatalogCostMinor != nil:
			e.COGS, e.COGSSource = *in.CatalogCostMinor, CogsCatalog
		case in.LinesCostMinor > 0:
			e.COGS, e.COGSSource = in.LinesCostMinor, CogsOrderLines // partial: better than nothing, flagged by the source
		}
		collected := in.TotalMinor - max(in.PrepaidMinor, in.AdvancePaidMinor)
		if in.CODCollectedMinor != nil {
			collected = *in.CODCollectedMinor
		}
		switch {
		case in.CODFeeMinor != nil:
			e.CODFee = *in.CODFeeMinor
		case collected > 0:
			e.CODFee = bpOf(collected, cfg.CODFeeBPS)
		}
	}
	if in.Dispatched {
		e.Packaging = cfg.PackagingCostMinor
		if in.ForwardFeeMinor != nil {
			e.ForwardFee, e.ShippingSource = *in.ForwardFeeMinor, shipSourceOf(in.ForwardFeeRank)
		} else {
			e.ForwardFee, e.ShippingSource = ShippingEstimate(in.Zone, cfg), ShipEstimate
		}
	}
	if in.Failed {
		if in.ReturnFeeMinor != nil {
			e.ReturnFee = *in.ReturnFeeMinor
		} else {
			e.ReturnFee = bpOf(e.ForwardFee, cfg.ReturnShippingRatioBP)
		}
	}
	// gateway fee: the providers' actual fees of online payments (kept by the provider even when the money is
	// refunded), plus gateway_fee_bps of the paid money no reported fee covers (wallet advances, prepayments
	// recorded by staff, online payments whose fee is not known yet)
	paid := max(in.PrepaidMinor, in.AdvancePaidMinor, in.OnlineNetMinor)
	e.GatewayFee = in.OnlineFeeMinor
	if rest := paid - in.OnlineFeeCoveredMinor; rest > 0 {
		e.GatewayFee += bpOf(rest, cfg.GatewayFeeBPS)
	}
	e.NetProfit = e.RevenueExVAT - e.COGS - e.ForwardFee - e.ReturnFee - e.CODFee - e.GatewayFee - e.Packaging - e.AdAllocated
	return e
}

// ShippingEstimate is the forward courier fee assumed when the courier reported none. The estimates are Bangladesh's
// courier zones: a pickup order (collected, no courier) and an order of the merchant's own shipping outside Bangladesh
// (sales zone "shipping", BUG-0490: its cost is not known to the platform, and never a taka figure) assume none.
func ShippingEstimate(zone string, cfg Settings) int64 {
	switch zone {
	case "inside_dhaka":
		return cfg.ShippingCostInsideDhakaMinor
	case "pickup", "shipping":
		return 0
	}
	return cfg.ShippingCostOutsideDhakaMinor
}

// bpOf returns amount × bps / 10000 rounded half to even (money.Percent semantics); negative or zero in → 0.
func bpOf(amount, bps int64) int64 {
	if amount <= 0 || bps <= 0 {
		return 0
	}
	a, err := money.New(amount, "BDT").Percent(bps)
	if err != nil {
		return 0
	}
	return a.Minor
}

// AllocateEven splits total across n orders as evenly as possible (largest remainder, earlier orders get the
// extra paisa). The parts always sum to total. This is the documented ad-cost allocation: the spend of one
// campaign on one day ÷ the orders attributed to that campaign that day.
func AllocateEven(total int64, n int) []int64 {
	if n <= 0 {
		return nil
	}
	out := make([]int64, n)
	if total <= 0 {
		return out
	}
	w := make([]int64, n)
	for i := range w {
		w[i] = 1
	}
	parts, err := money.New(total, "BDT").Allocate(w...)
	if err != nil {
		return out
	}
	for i, p := range parts {
		out[i] = p.Minor
	}
	return out
}

// --- attribution ---------------------------------------------------------------------------------

// Touch is one moment a customer reached us through an ad.
type Touch struct {
	ConversationID uuid.UUID
	ContactID      *uuid.UUID
	AdRef          string
	CampaignRef    string
	At             time.Time
}

// OrderRef is what attribution knows about an order.
type OrderRef struct {
	OrderID        uuid.UUID
	ConversationID *uuid.UUID
	ContactID      *uuid.UUID
	AdRef          string // carried by the order itself (closer / checkout set it)
	CampaignRef    string
	CreatedAt      time.Time
}

// Choice is the attribution picked for an order.
type Choice struct {
	Model          string
	AdRef          string
	CampaignRef    string
	ConversationID *uuid.UUID
	TouchedAt      time.Time
}

// touchGrace lets a touch that is recorded a moment after the order (clock skew, event reordering) still count.
const touchGrace = time.Hour

// ChooseAttribution picks the ad an order is credited to.
//
//  1. If the order itself carries an ad / campaign reference (ref_code) that wins: it is the strongest evidence
//     because closer or the checkout link copied it from the very conversation that produced the order.
//  2. Otherwise the touches of the order's conversation — or, without one, of the same contact — inside the
//     attribution window (window before the order, up to touchGrace after) are candidates. last_touch takes the
//     most recent one, first_touch the earliest (ties break on ad then campaign reference for determinism).
//
// ok is false when nothing qualifies (organic order).
func ChooseAttribution(o OrderRef, touches []Touch, model string, window time.Duration) (Choice, bool) {
	if o.AdRef != "" || o.CampaignRef != "" {
		c := Choice{Model: ModelRefCode, AdRef: o.AdRef, CampaignRef: o.CampaignRef, ConversationID: o.ConversationID, TouchedAt: o.CreatedAt}
		var best *time.Time // prefer the real touch time when we saw the matching touch
		for _, t := range touches {
			match := t.AdRef == o.AdRef
			if o.AdRef == "" {
				match = t.CampaignRef == o.CampaignRef
			}
			if match && !t.At.After(o.CreatedAt) && (best == nil || t.At.After(*best)) {
				at := t.At
				best = &at
			}
		}
		if best != nil {
			c.TouchedAt = *best
		}
		return c, true
	}
	lo, hi := o.CreatedAt.Add(-window), o.CreatedAt.Add(touchGrace)
	var own, other []Touch
	for _, t := range touches {
		if t.AdRef == "" && t.CampaignRef == "" || t.At.Before(lo) || t.At.After(hi) {
			continue
		}
		switch {
		case o.ConversationID != nil && t.ConversationID == *o.ConversationID:
			own = append(own, t)
		case o.ContactID != nil && t.ContactID != nil && *t.ContactID == *o.ContactID:
			other = append(other, t)
		}
	}
	cands := own
	if len(cands) == 0 {
		cands = other
	}
	if len(cands) == 0 {
		return Choice{}, false
	}
	sort.SliceStable(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		if !a.At.Equal(b.At) {
			return a.At.Before(b.At)
		}
		if a.AdRef != b.AdRef {
			return a.AdRef < b.AdRef
		}
		return a.CampaignRef < b.CampaignRef
	})
	pick, m := cands[len(cands)-1], ModelLastTouch
	if model == ModelFirstTouch {
		pick, m = cands[0], ModelFirstTouch
	}
	cid := pick.ConversationID
	return Choice{Model: m, AdRef: pick.AdRef, CampaignRef: pick.CampaignRef, ConversationID: &cid, TouchedAt: pick.At}, true
}

// --- foreign exchange ----------------------------------------------------------------------------

// ConvertToBase converts an amount in minor units of `from` into minor units of `base` using fx_rates (the
// price of one major unit of `from` in major units of `base`, e.g. {"USD": "122.5"} → 1 USD = ৳122.50).
func ConvertToBase(minor int64, from, base string, rates map[string]string) (int64, error) {
	from, base = strings.ToUpper(from), strings.ToUpper(base)
	if from == base || minor == 0 {
		return minor, nil
	}
	raw, ok := rates[from]
	if !ok {
		return 0, apperr.Unprocessable("fx_rate_missing", fmt.Sprintf("no %s→%s rate in the pulse fx_rates setting", from, base))
	}
	rate, ok := new(big.Rat).SetString(strings.TrimSpace(raw))
	if !ok || rate.Sign() <= 0 {
		return 0, apperr.Unprocessable("fx_rate_invalid", fmt.Sprintf("fx_rates[%s] = %q is not a positive decimal", from, raw))
	}
	r := new(big.Rat).SetInt64(minor)
	r.Mul(r, rate)
	// minor(from) → major(from): /10^e_from ; major(base) → minor(base): ×10^e_base
	scale := new(big.Rat).SetFrac(
		new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(money.Exponent(base))), nil),
		new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(money.Exponent(from))), nil))
	r.Mul(r, scale)
	num, den := r.Num(), r.Denom()
	q, rem := new(big.Int).QuoRem(num, den, new(big.Int))
	twice := new(big.Int).Abs(rem)
	twice.Lsh(twice, 1)
	if c := twice.Cmp(den); c > 0 || (c == 0 && q.Bit(0) == 1) {
		if num.Sign() < 0 {
			q.Sub(q, big.NewInt(1))
		} else {
			q.Add(q, big.NewInt(1))
		}
	}
	if !q.IsInt64() {
		return 0, apperr.Unprocessable("fx_overflow", "converted amount is too large")
	}
	return q.Int64(), nil
}

// --- ratios and dates ----------------------------------------------------------------------------

// Ratio returns num/den rounded to 4 decimals, or 0 when den is 0 (dashboards show "—" for 0 with no base).
func Ratio(num, den int64) float64 {
	if den == 0 {
		return 0
	}
	return math.Round(float64(num)/float64(den)*10000) / 10000
}

// BP returns num/den in basis points (rounded half away from zero), 0 when den is 0.
func BP(num, den int64) int64 {
	if den == 0 {
		return 0
	}
	return int64(math.Round(float64(num) / float64(den) * 10000))
}

// DateRange is an inclusive range of the workspace's calendar days (its own zone, BUG-1043; Asia/Dhaka for a
// Bangladeshi workspace).
type DateRange struct{ From, To time.Time } // both midnights in the workspace's zone

// MaxRangeDays bounds report ranges.
const MaxRangeDays = 366

// ParseRange parses ?from=YYYY-MM-DD&to=YYYY-MM-DD (both inclusive, days in loc: the workspace's zone). Defaults: the
// last 30 days ending today. Invalid or reversed ranges and ranges over MaxRangeDays are validation errors.
func ParseRange(from, to string, now time.Time, loc *time.Location) (DateRange, error) {
	today := clock.StartOfDayIn(now, loc)
	r := DateRange{From: today.AddDate(0, 0, -29), To: today}
	var fes []apperr.FieldError
	if strings.TrimSpace(to) != "" {
		t, err := clock.ParseDateIn(strings.TrimSpace(to), loc)
		if err != nil {
			fes = append(fes, apperr.Field("to", "invalid", "use YYYY-MM-DD"))
		} else {
			r.To = t
			if strings.TrimSpace(from) == "" {
				r.From = t.AddDate(0, 0, -29)
			}
		}
	}
	if strings.TrimSpace(from) != "" {
		f, err := clock.ParseDateIn(strings.TrimSpace(from), loc)
		if err != nil {
			fes = append(fes, apperr.Field("from", "invalid", "use YYYY-MM-DD"))
		} else {
			r.From = f
		}
	}
	if len(fes) == 0 {
		switch {
		case r.From.After(r.To):
			fes = append(fes, apperr.Field("from", "invalid", "from must not be after to"))
		case r.Days() > MaxRangeDays:
			fes = append(fes, apperr.Field("from", "too_long", fmt.Sprintf("at most %d days", MaxRangeDays)))
		}
	}
	if len(fes) > 0 {
		return DateRange{}, apperr.Invalid("invalid date range", fes...)
	}
	return r, nil
}

// Days is the number of calendar days in the range.
func (r DateRange) Days() int {
	return int(math.Round(r.To.Sub(r.From).Hours()/24)) + 1
}

// FromDate and ToDate render the bounds as YYYY-MM-DD.
func (r DateRange) FromDate() string { return r.From.Format("2006-01-02") }
func (r DateRange) ToDate() string   { return r.To.Format("2006-01-02") }

// Previous is the equally long range immediately before r.
func (r DateRange) Previous() DateRange {
	n := r.Days()
	return DateRange{From: r.From.AddDate(0, 0, -n), To: r.From.AddDate(0, 0, -1)}
}

// Dates lists every day of the range as YYYY-MM-DD.
func (r DateRange) Dates() []string {
	out := make([]string, 0, r.Days())
	for d := r.From; !d.After(r.To); d = d.AddDate(0, 0, 1) {
		out = append(out, d.Format("2006-01-02"))
	}
	return out
}

// chunkDays splits [from, to] (inclusive days) into ranges of at most n days.
func chunkDays(from, to time.Time, n int) []DateRange {
	var out []DateRange
	for s := from; !s.After(to); {
		e := s.AddDate(0, 0, n-1)
		if e.After(to) {
			e = to
		}
		out = append(out, DateRange{From: s, To: e})
		s = e.AddDate(0, 0, 1)
	}
	return out
}

// dayIn converts an instant to its calendar day in loc (midnight); nil stays nil.
func dayIn(loc *time.Location, t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	d := clock.StartOfDayIn(*t, loc)
	return &d
}
