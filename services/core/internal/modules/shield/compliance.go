package shield

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Advance-fee rules of the workspace's country (country-locked: only a workspace whose country is BD gets the
// Bangladesh rules; other countries have none encoded yet). Source: kb/legal/bangladesh-payments-and-bkash.md §5
// (A1–A19), research of 2026-12-02, NOT reviewed by counsel: every value is operator-editable configuration with
// its source and verified_by_advisor = false. Certain primary-source bounds are validations (write time) and
// clamps (run time, so an ops write through the global layer cannot exceed them); anything uncertain is a note
// ("needs counsel"), never a hard rule.
//
//	A3  goods not ready to ship → advance ≤ advance_fee_cap_percent_not_ready (≤ 10) % of the goods value
//	                              (DCOG 2021 ৩.২.১০; P) — whether a delivery-charge advance on a COD order is an
//	                              "advance of the product price" is counsel question Q8a
//	A4  never more than the order total (৩.১.১৯; P) — override amounts validated
//	A5  hand-over within 48 h (৩.৩.১; P for full payment, partial advances Q8c) — warning when dispatch_sla_hours > 48
//	A7  refund within advance_refund_due_days (default 3 per Bangladesh Bank PSD Circular 10/2023 [S]; ≤ 10 per
//	    ৩.৫.১ [P]) of the cancellation, full amount, same channel, seller's cost
//	A8  force majeure / out of stock: refund within advance_refund_force_majeure_hours (≤ 72; ৩.৪.৪; P)
//	A10 bKash refunds only within 60 days of the payment (developer.bka.sh refund docs; P)
//	A11 late / duplicate payments are owed back (refund clock like A7)
//	A13 Bangla disclosures before payment (UI copy hooks: AdvanceView.disclosures)

const legalKB = "kb/legal/bangladesh-payments-and-bkash.md"

// dcogURL is the gazetted Digital Commerce Operation Guidelines 2021 (Bengali), [P1] in the KB, accessed 2026-12-02.
const dcogURL = "https://mincom.gov.bd/site/notices/371031ac-1c83-40b4-9db0-8a9c03f6b2e7/"

// advanceRules are the effective advance-fee rules of one workspace.
type advanceRules struct {
	Country             string
	Applies             bool  // the country has advance-payment rules encoded (BD)
	RefundDueDays       int   // A7 (clamped 1–10 in BD)
	ForceMajeureHours   int   // A8 (clamped 1–72 in BD)
	RefundWindowDays    int   // A10: bKash refund window
	CapPercentNotReady  int64 // A3 (clamped 0–10 in BD)
	GoodsReadyToShip    bool  // A2/A3: the merchant's attestation
	MaxDispatchSLAHours int   // A5 (warning only)
}

// countryOf is the workspace's country (contracts.Workspace); Bangladesh when identity is not reachable, which is
// also what a workspace without a country gets (ADR-0019, Bangladesh first).
func (s *service) countryOf(ctx context.Context, tenantID uuid.UUID) string {
	if ws, err := ports.Get[contracts.Workspace](s.d.Ports); err == nil {
		if p, err := ws.Profile(ctx, tenantID); err == nil && p.Country != "" {
			return strings.ToUpper(p.Country)
		}
	}
	return countrypack.DefaultCountry
}

// currencyOf is the workspace's operating currency (contracts.Workspace), upper-cased; the Taka when identity is not
// reachable or names none. Shield's money figures (savings_return_cost_minor and the savings estimate) are in it
// (BUG-1048).
func (s *service) currencyOf(ctx context.Context, tenantID uuid.UUID) string {
	if ws, err := ports.Get[contracts.Workspace](s.d.Ports); err == nil {
		if p, err := ws.Profile(ctx, tenantID); err == nil && strings.TrimSpace(p.Currency) != "" {
			return strings.ToUpper(strings.TrimSpace(p.Currency))
		}
	}
	return money.DefaultCurrency
}

// workspaceName is the business owner's workspace name (contracts.Workspace): the seller on the advance page when the
// shop set no merchant_name; "" when identity is not reachable.
func (s *service) workspaceName(ctx context.Context, tenantID uuid.UUID) string {
	if ws, err := ports.Get[contracts.Workspace](s.d.Ports); err == nil {
		if p, err := ws.Profile(ctx, tenantID); err == nil {
			return strings.TrimSpace(p.Name)
		}
	}
	return ""
}

func (s *service) rulesFor(ctx context.Context, tenantID uuid.UUID, cfg Settings) advanceRules {
	return rulesForCountry(s.countryOf(ctx, tenantID), cfg)
}

func clampInt(v, lo, hi int) int    { return max(lo, min(v, hi)) }
func clamp64(v, lo, hi int64) int64 { return max(lo, min(v, hi)) }

// rulesForCountry applies the country's bounds to the settings.
func rulesForCountry(country string, cfg Settings) advanceRules {
	r := advanceRules{Country: country, RefundWindowDays: cfg.AdvanceRefundWindowDays, GoodsReadyToShip: cfg.AdvanceFeeGoodsReadyToShip}
	if country != countrypack.CodeBD {
		return r
	}
	r.Applies = true
	r.RefundDueDays = clampInt(cfg.AdvanceRefundDueDays, 1, 10)
	r.ForceMajeureHours = clampInt(cfg.AdvanceRefundForceMajeureHours, 1, 72)
	r.CapPercentNotReady = clamp64(cfg.AdvanceFeeCapPercentNotReady, 0, 10)
	r.MaxDispatchSLAHours = 48
	return r
}

// capFee applies A3: when the goods are not ready to ship, the advance is at most CapPercentNotReady % of the goods
// value (order total without delivery). They are not ready when the merchant says so (the workspace attestation) or
// when the order has a pre-order line (no stock to ship yet), whatever the attestation says (BUG-0502).
func (r advanceRules) capFee(fee int64, o contracts.OrderSnapshot) int64 {
	if !r.Applies || r.readyToShip(o) {
		return fee
	}
	goods := max(o.Totals.Total.Minor-o.Totals.Delivery.Minor, 0)
	return min(fee, goods*r.CapPercentNotReady/100)
}

// readyToShip is A2/A3's ready-to-ship check of one order: the merchant's attestation, unless a line is a pre-order.
func (r advanceRules) readyToShip(o contracts.OrderSnapshot) bool {
	return r.GoodsReadyToShip && !o.HasPreOrder
}

// notReadyReason says why an order's goods count as not ready to ship (review reasons).
func notReadyReason(o contracts.OrderSnapshot) string {
	if o.HasPreOrder {
		return "the order has a pre-order line (no stock to ship yet)"
	}
	return "the goods are not ready to ship"
}

// refundWindowOpen applies A10: bKash refunds a payment only within its refund window (60 days) after it was made.
func (r advanceRules) refundWindowOpen(adv AdvancePayment, now time.Time) error {
	if adv.Provider != countrypack.ProviderBkash || adv.PaidAt == nil || r.RefundWindowDays <= 0 {
		return nil
	}
	if now.Before(adv.PaidAt.Add(time.Duration(r.RefundWindowDays) * 24 * time.Hour)) {
		return nil
	}
	return apperr.Unprocessable("refund_window_closed", fmt.Sprintf("bKash refunds a payment only within %d days; this advance was paid on %s. "+
		"Refund the shopper outside Owletly, then record that refund here (Record a refund made outside Owletly: POST "+
		"/v1/shield/advance-payments/%s/record-refund) and in Books (kb/runbooks/payments.md, advance fee refunds)", r.RefundWindowDays,
		adv.PaidAt.Format("2 Jan 2006"), adv.ID))
}

// ValidateForCountry checks the bounds a primary source states for the workspace's country (write time; run time
// clamps the same bounds). Uncertain rules are warnings (ComplianceView), never errors here.
func (s Settings) ValidateForCountry(country string) error {
	if country != countrypack.CodeBD {
		return nil
	}
	var fes []apperr.FieldError
	if s.AdvanceRefundDueDays < 1 || s.AdvanceRefundDueDays > 10 {
		fes = append(fes, apperr.Field("advance_refund_due_days", "out_of_legal_range",
			"Bangladesh: an advance must be refunded within at most 10 days (Digital Commerce Operation Guidelines 2021 ৩.৫.১); 1–10"))
	}
	if s.AdvanceRefundForceMajeureHours < 1 || s.AdvanceRefundForceMajeureHours > 72 {
		fes = append(fes, apperr.Field("advance_refund_force_majeure_hours", "out_of_legal_range",
			"Bangladesh: after force majeure the advance is refunded within 72 hours (DCOG 2021 ৩.৪.৪); 1–72"))
	}
	if s.AdvanceFeeCapPercentNotReady < 0 || s.AdvanceFeeCapPercentNotReady > 10 {
		fes = append(fes, apperr.Field("advance_fee_cap_percent_not_ready", "out_of_legal_range",
			"Bangladesh: for goods not ready to ship at most 10% of the price may be taken in advance (DCOG 2021 ৩.২.১০); 0–10"))
	}
	if len(fes) > 0 {
		return apperr.Invalid("these shield settings exceed what Bangladeshi rules allow", fes...)
	}
	return nil
}

// --- the catalogue (GET /v1/shield/compliance) -----------------------------------------------------

// ComplianceRule is one advance-fee rule as encoded for a country.
type ComplianceRule struct {
	ID                string   `json:"id"` // A1…A19 of the KB research §5
	Rule              string   `json:"rule"`
	Enforcement       string   `json:"enforcement" ts:"'clamp' | 'default' | 'invariant' | 'note' | 'ui_copy' | 'validation'"` // invariant | default | validation | clamp | ui_copy | note
	Settings          []string `json:"settings,omitempty"`
	Value             any      `json:"value,omitempty"` // the effective value for this workspace
	Source            string   `json:"source"`          // KB path and section
	Citation          string   `json:"citation"`        // the primary/secondary source as the KB cites it
	URL               string   `json:"url,omitempty"`
	AccessedOn        string   `json:"accessed_on"`
	Confidence        string   `json:"confidence" ts:"'C' | 'P' | 'S' | 'W'"` // P primary · S secondary · W weak · C conflicting (KB §0)
	NeedsCounsel      bool     `json:"needs_counsel"`
	CounselQuestion   string   `json:"counsel_question,omitempty"`
	VerifiedByAdvisor bool     `json:"verified_by_advisor"`
	Note              string   `json:"note,omitempty"`
}

// ComplianceWarning is a current setting that may conflict with a rule (never blocking).
type ComplianceWarning struct {
	RuleID  string `json:"rule_id"`
	Setting string `json:"setting"`
	Message string `json:"message"`
}

// ComplianceView is the advance-fee rule set of a workspace.
type ComplianceView struct {
	Country    string              `json:"country"`
	Applies    bool                `json:"applies"`
	Status     string              `json:"status" ts:"'research_not_reviewed_by_counsel'"` // research_not_reviewed_by_counsel
	Source     string              `json:"source"`
	Rules      []ComplianceRule    `json:"rules"`
	Warnings   []ComplianceWarning `json:"warnings"`
	Disclaimer string              `json:"disclaimer"`
}

func (s *service) compliance(ctx context.Context, tenantID uuid.UUID) (ComplianceView, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return ComplianceView{}, err
	}
	return complianceView(s.rulesFor(ctx, tenantID, cfg), cfg), nil
}

func complianceView(r advanceRules, cfg Settings) ComplianceView {
	v := ComplianceView{Country: r.Country, Applies: r.Applies, Status: "research_not_reviewed_by_counsel", Source: legalKB,
		Rules: []ComplianceRule{}, Warnings: []ComplianceWarning{},
		Disclaimer: "Not legal advice: research of 2026-12-02 by engineering, not reviewed by counsel. Verify with a Bangladeshi lawyer before relying on it."}
	if !r.Applies {
		v.Disclaimer = "No advance-fee rules are encoded for " + r.Country + " yet (country-locked: Bangladesh's rules never apply here)."
		return v
	}
	const acc = "2026-12-02"
	dcog := "Digital Commerce Operation Guidelines 2021 (Bangladesh Gazette, 4 July 2021) [P1]"
	rule := func(id, text, enf, conf, clause string, settings []string, value any) ComplianceRule {
		return ComplianceRule{ID: id, Rule: text, Enforcement: enf, Settings: settings, Value: value, Source: legalKB + " §5 " + id,
			Citation: dcog + " " + clause, URL: dcogURL, AccessedOn: acc, Confidence: conf}
	}
	a3 := rule("A3", "Goods that cannot be handed to a courier within 48 hours of full payment: no more than 10% of the price in advance (100% only through a Bangladesh Bank-approved escrow).",
		"clamp", "C", "৩.২.১০", []string{"advance_fee_goods_ready_to_ship", "advance_fee_cap_percent_not_ready"},
		map[string]any{"goods_ready_to_ship": r.GoodsReadyToShip, "cap_percent": r.CapPercentNotReady})
	a3.NeedsCounsel, a3.CounselQuestion = true, "Q8a/Q8b: is a delivery-charge advance on a COD order an advance of the product price; is the threshold 48 or 72 hours?"
	a3.Note = "Applied when the merchant says the goods are not ready to ship, and always to an order with a pre-order line; " +
		"the gazette says 48 h, several reports say 72 h (48 h used)."
	a5 := rule("A5", "After full payment, hand the parcel to the courier within 48 hours and tell the buyer.", "note", "P", "৩.৩.১",
		[]string{"dispatch_sla_hours"}, cfg.DispatchSLAHours)
	a5.NeedsCounsel, a5.CounselQuestion = true, "Q8c: does the 48-hour hand-over apply when only a partial advance is paid?"
	a7 := rule("A7", "If the seller cancels or cannot deliver, refund the full advance through the same channel within at most 10 days, at the seller's cost.",
		"validation", "P", "৩.৫.১", []string{"advance_refund_due_days", "advance_refund_on_cancel"},
		map[string]any{"due_days": r.RefundDueDays, "automatic": cfg.AdvanceRefundOnCancel})
	a7.Note = "Default 3 days follows Bangladesh Bank PSD Circular 10/2023 as reported [S4] (secondary source); the 10-day ceiling is the gazette's."
	a8 := rule("A8", "Force majeure after payment: tell the buyer within 48 hours and refund within the next 72 hours.", "validation", "P", "৩.৪.৪",
		[]string{"advance_refund_force_majeure_hours"}, r.ForceMajeureHours)
	a8.Note = "Applied to cancellations whose reason names force_majeure or out_of_stock."
	a10 := rule("A10", "bKash refunds only within 60 days of the payment, up to 10 partial refunds, paid from the merchant's collection balance.",
		"validation", "P", "", []string{"advance_refund_window_days"}, r.RefundWindowDays)
	a10.Citation, a10.URL = "bKash Developer Portal, Refund Transaction [P4]", "https://developer.bka.sh/docs/refund-transaction"
	a11 := rule("A11", "Late, duplicate or unallocated payments are refunded, never kept.", "default", "P", "৩.৫.১, ৩.১.১৯", nil, r.RefundDueDays)
	a12 := rule("A12", "Whether the merchant may keep the advance when the buyer refuses a conforming delivery is not addressed by the Guidelines.",
		"note", "P", "৩.৫.১", nil, nil)
	a12.NeedsCounsel, a12.CounselQuestion = true, "Q8d: may the merchant keep the advance on refusal if disclosed in Bangla before payment, and up to what amount?"
	a12.Note = "Shield never refunds a refused order's advance automatically and never keeps more than was disclosed; books keeps it as a liability (advance_on_refusal = refund) until the merchant decides."
	a13 := rule("A13", "Before payment, in Bangla: seller identity number, what the advance covers, delivery time, refund policy and deadline, complaint channel, data consent.",
		"ui_copy", "P", "৩.১.২, ৩.১.৭, ৩.১.১২, ৩.১.১৭, ৩.৪.১", []string{"merchant_name", "merchant_identity_type", "merchant_identity_number", "complaint_contact"}, nil)
	a16 := rule("A16", "A bKash Auth & Capture hold (capture at dispatch) instead of a charge.", "note", "P", "", nil, "payment")
	a16.Citation, a16.URL = "bKash Developer Portal, Tokenized Auth & Capture [P6]", "https://developer.bka.sh/docs/tokenized-auth-capture"
	a16.NeedsCounsel, a16.CounselQuestion = true, "Q6/Q8g: hold-expiry window; is a pre-authorisation hold an advance payment?"
	a16.Note = "Not used: the advance is captured at payment (the bKash adapter targets v1.2.0-beta without Auth & Capture)."
	v.Rules = []ComplianceRule{
		rule("A1", "The money goes to the merchant's own provider account; Owletly never holds, pools or redistributes it.", "invariant", "S", "৩.২.১০, ৩.৫.৩",
			nil, nil),
		a3,
		rule("A4", "Never more than the advertised price or the order total.", "validation", "P", "৩.১.১৯", []string{"advance_fee_cap_minor"}, nil),
		a5, a7, a8, a10, a11, a12, a13, a16,
		rule("A17", "No automatic cancellation by Owletly to keep money; no pressure to buy something else.", "default", "P", "৩.১.১১, ৩.৪.৪",
			[]string{"advance_fee_expired_action"}, cfg.AdvanceFeeExpiredAction),
	}
	v.Rules[0].Note = "Enforced by design: shield collects through contracts.Payments with the merchant's own credentials (ADR-0021 Flow B)."
	if cfg.DispatchSLAHours > r.MaxDispatchSLAHours {
		v.Warnings = append(v.Warnings, ComplianceWarning{RuleID: "A5", Setting: "dispatch_sla_hours",
			Message: fmt.Sprintf("dispatch_sla_hours is %d: after full payment the parcel must reach the courier within 48 hours (DCOG ৩.৩.১); whether this applies to a partial advance needs counsel (Q8c)", cfg.DispatchSLAHours)})
	}
	if strings.TrimSpace(cfg.MerchantIdentityNumber) == "" {
		v.Warnings = append(v.Warnings, ComplianceWarning{RuleID: "A13", Setting: "merchant_identity_number",
			Message: "no trade licence / TIN / BIN / UBID / DBID / PRA number: Bangladeshi digital-commerce sellers must display one (DCOG ৩.১.১২)"})
	}
	if strings.TrimSpace(cfg.ComplaintContact) == "" {
		v.Warnings = append(v.Warnings, ComplianceWarning{RuleID: "A13", Setting: "complaint_contact",
			Message: "no complaint channel: buyers must be told where to complain (DCOG ৩.৪.১)"})
	}
	if !cfg.AdvanceRefundOnCancel {
		v.Warnings = append(v.Warnings, ComplianceWarning{RuleID: "A7", Setting: "advance_refund_on_cancel",
			Message: fmt.Sprintf("automatic refunds on cancellation are off: refund every cancelled order's advance by hand within %d days", r.RefundDueDays)})
	}
	return v
}

// --- disclosure copy (A13; the public advance page renders it before payment) ----------------------

// Disclosure is one bilingual statement the payment page shows before the shopper pays (Bangla governs).
type Disclosure struct {
	Key          string `json:"key" ts:"'seller' | 'advance_covers' | 'delivery_time' | 'refund' | 'refusal' | 'consent' | 'complaints' | (string & {})"`
	BN           string `json:"bn"`
	EN           string `json:"en"`
	Source       string `json:"source"`
	NeedsCounsel bool   `json:"needs_counsel,omitempty"`
}

var bnDigitMap = strings.NewReplacer("0", "০", "1", "১", "2", "২", "3", "৩", "4", "৪", "5", "৫", "6", "৬", "7", "৭", "8", "৮", "9", "৯")

func bnDigits(s string) string { return bnDigitMap.Replace(s) }

var identityLabels = map[string][2]string{
	"trade_licence": {"Trade licence", "ট্রেড লাইসেন্স"}, "tin": {"TIN", "টিআইএন"}, "bin": {"BIN", "বিআইএন"},
	"vat_enlistment": {"VAT enlistment", "ভ্যাট তালিকাভুক্তি"}, "ubid": {"UBID", "ইউবিআইডি"}, "dbid": {"DBID", "ডিবিআইডি"},
	"pra": {"PRA", "পিআরএ"},
}

// providerLabels name the providers a shopper recognises (English, Bangla); a card gateway is "card" (D-606).
var providerLabels = map[string][2]string{
	countrypack.ProviderBkash: {"bKash", "বিকাশ"}, countrypack.ProviderNagad: {"Nagad", "নগদ"},
	countrypack.ProviderStripe: {"card", "কার্ড"}, countrypack.ProviderSSLCommerz: {"card", "কার্ড"},
}

func providerLabel(p string) (string, string) {
	if l, ok := providerLabels[p]; ok {
		return l[0], l[1]
	}
	return "the same payment method", "একই পেমেন্ট মাধ্যম"
}

// refundTo is where the refund statement sends the advance back: the same account of a known provider (the one paid
// with, or the only one the page offers), else, without naming one, the account the shopper paid from — never a
// provider the shopper cannot use (BUG-0589), and never "the same the same payment method".
func refundTo(provider string) (string, string) {
	if l, ok := providerLabels[provider]; ok {
		return "to the same " + l[0] + " account", "একই " + l[1] + " অ্যাকাউন্টে"
	}
	return "to the same account you paid from", "যে অ্যাকাউন্ট থেকে পেমেন্ট করেছেন সেই একই অ্যাকাউন্টে"
}

// providerButton is the pay button of a provider on the advance page (the method the shopper recognises; the card
// gateway of the Bangladesh card contingency, D-585 / D-586, is shown as the card brands it takes).
func providerButton(p string) (string, string) {
	if p == countrypack.ProviderSSLCommerz {
		return "Card (Visa / Mastercard)", "কার্ড (ভিসা / মাস্টারকার্ড)"
	}
	return providerLabel(p)
}

// providerNotes tell the shopper who they pay when the provider's page carries a gateway's brand rather than the
// shop's (D-587: the shop is the seller and is paid directly; the platform never receives the money). Shopper copy
// never names the software vendor: owletly appears to shoppers at most as the optional "Powered by owletly" footer.
var providerNotes = map[string][2]string{
	countrypack.ProviderSSLCommerz: {"You pay the shop directly on SSLCommerz's secure page. You enter your card details only there, never on this page.",
		"আপনি SSLCommerz-এর নিরাপদ পেজে সরাসরি দোকানকে পেমেন্ট করবেন। কার্ডের তথ্য শুধু সেখানেই দেবেন, এই পেজে কখনো নয়।"},
}

// disclosuresFor builds the Bangla-first disclosure block of the advance page (BD only; nil elsewhere). The
// merchant cannot remove it; its wording is UI copy, reviewed with counsel before go-live (KB §8 Q8, Q16). provider
// is the one the refund statement names: "" (or unknown) when the shopper may still choose (refundTo).
func disclosuresFor(r advanceRules, cfg Settings, amount money.Amount, provider string) []Disclosure {
	if !r.Applies {
		return nil
	}
	src := func(clause string) string { return legalKB + " §5 · DCOG 2021 " + clause }
	shop := strings.TrimSpace(cfg.MerchantName)
	shopBN := shop
	if shop == "" {
		shop, shopBN = "this shop", "এই দোকান"
	}
	idEN, idBN := "", ""
	if n := strings.TrimSpace(cfg.MerchantIdentityNumber); n != "" {
		l := identityLabels[cfg.MerchantIdentityType]
		if l[0] == "" {
			l = [2]string{"Registration", "নিবন্ধন"}
		}
		idEN, idBN = fmt.Sprintf(" (%s %s)", l[0], n), fmt.Sprintf(" (%s %s)", l[1], n)
	}
	amt := amount.Format()
	toEN, toBN := refundTo(provider)
	days := fmt.Sprint(r.RefundDueDays)
	out := []Disclosure{
		{Key: "seller", EN: "Seller: " + shop + idEN + ". The seller receives this payment directly.",
			BN: "বিক্রেতা: " + shopBN + idBN + "। এই পেমেন্ট সরাসরি বিক্রেতার কাছে যায়।", Source: src("৩.১.১২")},
		{Key: "advance_covers", EN: "The advance of " + amt + " is part of the order price and is deducted from the amount due on delivery.",
			BN: bnDigits(amt) + " অগ্রিম অর্ডারের মূল্যের অংশ; ডেলিভারির সময় বাকি টাকা থেকে বাদ যাবে।", Source: src("৩.১.২, ৩.১.১৯")},
		{Key: "delivery_time", EN: "Delivery within 5 days in the same city and 10 days elsewhere once the order is fully paid.",
			BN: "পূর্ণ মূল্য পরিশোধের পর একই শহরে ৫ দিনের মধ্যে এবং অন্য শহর বা গ্রামে ১০ দিনের মধ্যে ডেলিভারি।", Source: src("৩.৩.২"), NeedsCounsel: true},
		{Key: "refund", EN: "If the shop cancels the order or cannot deliver it, the full advance is refunded " + toEN + " within " + days +
			" days (at most 10), with no charge deducted.",
			BN: "দোকান অর্ডার বাতিল করলে বা ডেলিভারি দিতে না পারলে সম্পূর্ণ অগ্রিম " + toBN + " " + bnDigits(days) +
				" দিনের মধ্যে (সর্বোচ্চ ১০ দিন) ফেরত দেওয়া হবে; কোনো চার্জ কাটা হবে না।", Source: src("৩.৫.১, ৩.৪.৪")},
		{Key: "refusal", EN: "If you refuse a delivery that matches your order, the shop's policy decides whether the advance is kept (never more than the delivery cost).",
			BN:     "অর্ডারের সাথে মিলে যাওয়া পণ্য গ্রহণ না করলে অগ্রিম রাখা হবে কিনা তা দোকানের নীতি অনুযায়ী ঠিক হবে (ডেলিভারি খরচের বেশি নয়)।",
			Source: src("৩.৫.১") + " · counsel Q8d", NeedsCounsel: true},
		{Key: "consent", EN: "Your phone number is used only to process this order and its payment.",
			BN: "আপনার ফোন নম্বর শুধু এই অর্ডার ও পেমেন্টের জন্য ব্যবহার করা হবে।", Source: src("৩.১.৭")},
	}
	if c := strings.TrimSpace(cfg.ComplaintContact); c != "" {
		out = append(out, Disclosure{Key: "complaints", EN: "Complaints: " + c + ". The shop answers within 72 hours.",
			BN: "অভিযোগ: " + c + "। দোকান ৭২ ঘণ্টার মধ্যে উত্তর দেবে।", Source: src("৩.৪.১, ৩.৪.২")})
	}
	return out
}
