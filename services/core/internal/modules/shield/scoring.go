package shield

import (
	"fmt"
	"math"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// ModelVersion is the binding SRS-2 model version string (fraud-scoring.md).
const ModelVersion = "srs-2"

// ModelVersionDevice is SRS-2 with the DEVICE_REUSE adjustment (beta D6, ADR-0031, fraud-scoring §3.8): the version
// of every assessment of a workspace with shield.device_reuse on. Every srs-2 vector scores the same under it.
const ModelVersionDevice = "srs-2.1"

// modelVersion is the model an assessment was scored with.
func modelVersion(deviceReuse bool) string {
	if deviceReuse {
		return ModelVersionDevice
	}
	return ModelVersion
}

// Decision bases (fraud-scoring §5).
const (
	BasisScore             = "score"
	BasisPrepaid           = "prepaid"
	BasisNewCustomerPolicy = "new_customer_policy"
	BasisBlacklistRule     = "blacklist_rule"
)

// DegradedProvider is a courier whose history lookup failed (TELEMETRY_DEGRADED).
type DegradedProvider struct {
	Provider string `json:"provider"`
	Detail   string `json:"detail"`
}

// ScoreInputs are the SRS-2 inputs of fraud-scoring §5 (already gathered:
// network aggregates after exclusion/k-threshold/recency, courier counts,
// merchant-local counts, blacklist, velocity, order features).
type ScoreInputs struct {
	DnetW, RnetW float64 // recency-weighted network outcomes (other merchants, k-threshold applied)
	Dc, Rc       int     // courier telemetry (unweighted)
	Dl, Rl       int     // merchant-local history (unweighted)
	B            int     // distinct merchants with verified, unexpired blacklist reports
	V            int     // network velocity (orders in the window, excluding this one)
	AmountMinor  int64   // amount due on delivery
	Currency     string
	Prepaid      bool
	Q            float64 // address quality [0, 1]
	Degraded     []DegradedProvider
	// DeviceReuse scores DEVICE_REUSE (srs-2.1, shield.device_reuse on); DevicePhones is the number of distinct other
	// phone numbers the order's device placed orders with in the window (own orders, and other merchants' under the
	// k-threshold; fraud-scoring §3.8).
	DeviceReuse  bool
	DevicePhones int
}

// ScoreResult is the pure scoring output (no ids, no I/O).
type ScoreResult struct {
	Score         int                `json:"score"`
	Decision      contracts.Decision `json:"decision"`
	DecisionBasis string             `json:"decision_basis"`
	Probability   float64            `json:"probability"`
	Confidence    float64            `json:"confidence"`
	Reasons       []contracts.Reason `json:"reasons"`
	D             float64            `json:"D"`
	R             float64            `json:"R"`
	Alpha         float64            `json:"alpha"`
	Beta          float64            `json:"beta"`
	Base          float64            `json:"base"`
	Raw           float64            `json:"raw"`
	NewCustomer   bool               `json:"new_customer"`
}

// RecencyWeight is the network recency weight of fraud-scoring §3.1: w = 0.5^(age/half_life).
// The production computation runs in SQL (shield.net_signals); this mirror documents and tests it.
func RecencyWeight(ageDays, halfLifeDays float64) float64 {
	return math.Pow(0.5, math.Max(0, ageDays)/halfLifeDays)
}

// strictness orders decisions: auto_approve < voice_confirm < advance_fee.
func strictness(d contracts.Decision) int {
	switch d {
	case contracts.DecisionVoiceConfirm:
		return 1
	case contracts.DecisionAdvanceFee:
		return 2
	}
	return 0
}

// roundHalfAway rounds half away from zero (Go math.Round semantics).
func roundHalfAway(x float64) float64 { return math.Round(x) }

// round6 removes float noise: half away from zero at 6 decimals.
func round6(x float64) float64 { return math.Round(x*1e6) / 1e6 }

// Score implements SRS-2 exactly as fraud-scoring.md §5 (pure function).
func Score(in ScoreInputs, cfg Settings) ScoreResult {
	// 1. evidence
	D := in.DnetW + float64(in.Dc) + cfg.LocalWeight*float64(in.Dl)
	R := in.RnetW + float64(in.Rc) + cfg.LocalWeight*float64(in.Rl)
	// 2. Beta-Binomial posterior mean
	alpha := cfg.PriorRefusalRate * cfg.PriorStrength
	beta := (1 - cfg.PriorRefusalRate) * cfg.PriorStrength
	p := (R + alpha) / (D + R + alpha + beta)
	base := 100 * p
	confidence := (D + R) / (D + R + cfg.PriorStrength)
	isNew := (D + R) < cfg.NewCustomerEvidence
	res := ScoreResult{Probability: p, Confidence: confidence, D: D, R: R, Alpha: alpha, Beta: beta, Base: base, NewCustomer: isNew}

	// 3. prepaid short-circuit
	if in.Prepaid {
		res.Score, res.Decision, res.DecisionBasis = 0, contracts.DecisionAutoApprove, BasisPrepaid
		res.Reasons = []contracts.Reason{{Code: contracts.ReasonPrepaid, Points: 0, Detail: "fully prepaid"}}
		return res
	}

	// 4. reason-coded adjustments, fixed order
	reasons := []contracts.Reason{}
	if in.B > 0 {
		pts := min(cfg.BlacklistPointsCap, cfg.BlacklistPointsPerReport*in.B)
		reasons = append(reasons, contracts.Reason{Code: contracts.ReasonBlacklisted, Points: pts,
			Detail: fmt.Sprintf("verified reports from %d merchant%s", in.B, plural(in.B))})
	}
	if in.V > cfg.VelocityFreeOrders {
		pts := min(cfg.VelocityPointsCap, cfg.VelocityPointsPerOrder*(in.V-cfg.VelocityFreeOrders))
		reasons = append(reasons, contracts.Reason{Code: contracts.ReasonVelocity, Points: pts,
			Detail: fmt.Sprintf("%d orders across the network in %d h (%d free)", in.V, cfg.VelocityWindowHours, cfg.VelocityFreeOrders)})
	}
	if in.DeviceReuse && in.DevicePhones >= cfg.DeviceReuseMinPhones {
		pts := min(cfg.DeviceReusePointsCap, cfg.DeviceReusePointsPerPhone*(in.DevicePhones-cfg.DeviceReuseMinPhones+1))
		reasons = append(reasons, contracts.Reason{Code: contracts.ReasonDeviceReuse, Points: pts,
			Detail: fmt.Sprintf("this device placed orders with %d other phone number%s in %s", in.DevicePhones, plural(in.DevicePhones),
				windowWords(cfg.DeviceReuseWindowHours))})
	}
	if isNew && in.AmountMinor > cfg.HighValueThresholdMinor {
		cur := in.Currency
		if cur == "" {
			cur = "BDT"
		}
		reasons = append(reasons, contracts.Reason{Code: contracts.ReasonHighValueNew, Points: cfg.HighValueNewPoints,
			Detail: fmt.Sprintf("new customer; %s due > %s", money.New(in.AmountMinor, cur).Format(), money.New(cfg.HighValueThresholdMinor, cur).Format())})
	}
	if in.Q < cfg.PoorAddressThreshold {
		reasons = append(reasons, contracts.Reason{Code: contracts.ReasonPoorAddress, Points: cfg.PoorAddressPoints, Detail: poorAddressDetail})
	}
	if in.Dl >= cfg.LoyalMinDelivered && in.Rl == 0 {
		reasons = append(reasons, contracts.Reason{Code: contracts.ReasonLoyalCustomer, Points: cfg.LoyalPoints,
			Detail: fmt.Sprintf("%d delivered, 0 refused with you", in.Dl)})
	}
	if isNew {
		reasons = append(reasons, contracts.Reason{Code: contracts.ReasonNewCustomer, Points: 0, Detail: newCustomerDetail(D + R)})
	}
	for _, dp := range in.Degraded {
		reasons = append(reasons, contracts.Reason{Code: contracts.ReasonTelemetryDegraded, Points: 0,
			Detail: fmt.Sprintf("%s: %s", dp.Provider, dp.Detail)})
	}

	// 5. score
	sum := 0
	for _, r := range reasons {
		sum += r.Points
	}
	raw := base + float64(sum)
	score := int(roundHalfAway(round6(raw)))
	score = max(0, min(100, score))
	res.Raw, res.Score, res.Reasons = raw, score, reasons

	// 6. bands
	switch {
	case score < cfg.LowThreshold:
		res.Decision = contracts.DecisionAutoApprove
	case score < cfg.HighThreshold:
		res.Decision = contracts.DecisionVoiceConfirm
	default:
		res.Decision = contracts.DecisionAdvanceFee
	}
	res.DecisionBasis = BasisScore

	// 7. new-customer policy is a floor
	if isNew {
		floor := contracts.DecisionAutoApprove
		switch cfg.NewCustomerPolicy {
		case PolicyVoice:
			floor = contracts.DecisionVoiceConfirm
		case PolicyAdvance:
			floor = contracts.DecisionAdvanceFee
		}
		if strictness(floor) > strictness(res.Decision) {
			res.Decision, res.DecisionBasis = floor, BasisNewCustomerPolicy
		}
	}

	// 8. blacklist hard rule
	if in.B >= cfg.BlacklistHardRuleReports && res.Decision != contracts.DecisionAdvanceFee {
		res.Decision, res.DecisionBasis = contracts.DecisionAdvanceFee, BasisBlacklistRule
	}
	return res
}

// DueUnknown is the amount due of an input that does not know it (a what-if or an assess call without an amount,
// the seed's rebuilt history): AdvanceFeeMinor then applies no amount-due cap. An order snapshot's Totals.Due is
// always known: 0 there means nothing is left to collect (BUG-0198).
const DueUnknown int64 = -1

// dueOrUnknown reads an amount due given by such an input: 0 or less means "not given".
func dueOrUnknown(m int64) int64 {
	if m > 0 {
		return m
	}
	return DueUnknown
}

// AdvanceFeeMinor computes the advance fee of fraud-scoring §11 in integer
// arithmetic. deliveryChargeMinor and totalMinor are the order's; dueMinor is what the customer still owes
// (Totals.Due) and caps the fee, since a partially prepaid order was asked for more than it owed (BUG-0198): 0
// gives no fee, DueUnknown no due cap. The base is not reduced by earlier payments (in delivery_charge mode a
// delivery charge paid upfront is still asked again): that is a product policy, not changed here.
func AdvanceFeeMinor(cfg Settings, deliveryChargeMinor, totalMinor, dueMinor int64) int64 {
	step := cfg.AdvanceFeeRoundToMinor
	if step < 1 {
		step = 1
	}
	var fee int64
	if cfg.AdvanceFeeMode == FeeModePercent {
		fee = ceilDiv(max(totalMinor, 0)*cfg.AdvanceFeePercent, 100*step) * step
	} else {
		base := deliveryChargeMinor
		if base <= 0 {
			base = cfg.DefaultDeliveryChargeMinor
		}
		fee = ceilDiv(base, step) * step
	}
	if totalMinor > 0 {
		fee = min(fee, totalMinor)
	}
	if dueMinor >= 0 {
		fee = min(fee, dueMinor)
	}
	if cfg.AdvanceFeeCapMinor > 0 {
		fee = min(fee, cfg.AdvanceFeeCapMinor)
	}
	return fee
}

// ceilDiv is ⌈a/b⌉ for a ≥ 0, b > 0.
func ceilDiv(a, b int64) int64 {
	if a <= 0 {
		return 0
	}
	return (a + b - 1) / b
}

// windowWords names a window of hours in plain words ("7 days", "36 h").
func windowWords(hours int) string {
	if hours >= 48 && hours%24 == 0 {
		return fmt.Sprintf("%d days", hours/24)
	}
	return fmt.Sprintf("%d h", hours)
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// Reason details are shown to merchants next to the summary (the order's risk card, the assessments list), so they are
// plain words, never the scoring's internals (BUG-1020: "D+R = 0.7929 < 2", "address quality 0.43 < 0.50"). The
// weighted evidence D, R and the address quality q stay in the assessment's inputs for ops (derived.D / derived.R,
// order.address_quality).

// poorAddressDetail is POOR_ADDRESS's detail: q below the threshold means the district, the upazila / thana or the
// street-level detail was not found (bd-v1, fraud-scoring §3.6).
const poorAddressDetail = "address looks incomplete (district, area or road missing)"

// newCustomerDetail is NEW_CUSTOMER's detail for the evidence D+R, in whole parcels and with the threshold of the
// summary (Assessment.Summary: under half a weighted parcel is no history).
func newCustomerDetail(dr float64) string {
	if dr < 0.5 {
		return "no delivery history yet"
	}
	total, n := wholeParcels(dr)
	return fmt.Sprintf("little delivery history (%s parcel%s delivered or refused)", total, plural(n))
}
