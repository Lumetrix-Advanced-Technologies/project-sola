package shield

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// ModuleID is the module id (schema, URLs, events).
const ModuleID = "shield"

// pepperVersion is the version of OWLETLY_PII_PEPPER network keys are derived
// with (ADR-0010 rotation re-derives with a new version). Platform config has
// a single pepper today, so this is 1 (same as sales' order events).
const pepperVersion = 1

// Permissions.
const (
	PermRead         = "shield.read"
	PermOverride     = "shield.override"
	PermDispatch     = "shield.dispatch.manage"
	PermBlacklist    = "shield.blacklist.manage"
	PermSettings     = "shield.settings.manage"
	PermVerification = "shield.verification.manage"
)

// Flags.
const (
	FlagVoice          = "shield.voice_enabled"
	FlagAdvanceFee     = "shield.advance_fee_enabled"
	FlagNetworkSharing = "shield.network_sharing"
	FlagAutoDispatch   = "shield.auto_dispatch"
	// FlagDeviceReuse scores DEVICE_REUSE (srs-2.1, beta D6, fraud-scoring §3.8). Off by default: the workspace scores
	// with srs-2, its checkout pages collect no device code (checkout reads contracts.FlagShieldDeviceReuse) and shield
	// neither reads nor records its orders' device pseudonyms.
	FlagDeviceReuse = contracts.FlagShieldDeviceReuse
)

// Actions.
const (
	ActReassess        = "shield.reassess_order"
	ActOverride        = "shield.override_decision"
	ActSimulate        = "shield.simulate_score"
	ActFlushCache      = "shield.flush_courier_cache"
	ActBackfill        = "shield.backfill_network_from_orders"
	ActVerifyReport    = "shield.verify_blacklist_report"
	ActRejectReport    = "shield.reject_blacklist_report"
	ActPurgeNetwork    = "shield.purge_network"
	ActEraseNetworkPhn = "shield.erase_network_phone"
	// ActMigrateAdvances is the one-off ops action of ADR-0021 step 4: report (dry run) or move the advance fees
	// still on the deprecated wallet kind onto the payments integration. Added 2026-12-02.
	ActMigrateAdvances = "shield.migrate_advance_payments"
	// ActExpireAdvances applies advance_fee_expired_action to unpaid advances past their deadline now (dev/test:
	// as_of moves "now"; refused in production except on a disposable copy, config.Disposable) — what the job shield.advance_expire does at each deadline.
	ActExpireAdvances = "shield.expire_advances"
	// ActCalibrate computes the calibration snapshots now (beta D6, fraud-scoring §9) — what the daily job
	// shield.calibration_snapshot does.
	ActCalibrate = "shield.calibration_snapshot"
)

// Published events (event-catalog §3.8; shield.parcel.delivered is an additive extension).
const (
	EvAssessmentCompleted   = "shield.assessment.completed"
	EvVoiceCallScheduled    = "shield.voice_call.scheduled"
	EvVoiceCallCompleted    = "shield.voice_call.completed"
	EvReviewRequested       = "shield.verification.review_requested"
	EvVerificationOverriden = "shield.verification.overridden"
	EvAdvanceRequested      = "shield.advance_fee.requested"
	EvAdvancePaid           = "shield.advance_fee.paid"
	EvAdvanceExpired        = "shield.advance_fee.expired"
	EvAdvanceRefunded       = "shield.advance_fee.refunded"
	// EvAdvanceAllocated: a late, duplicate or mismatching advance shield held to refund was reinstated (override):
	// the money now pays the order. Additive, 2026-12-18 (BUG-1009).
	EvAdvanceAllocated = "shield.advance_fee.allocated"
	// EvAdvanceRefundDue: an advance must go back to the shopper by due_at (order cancelled after paying, a late or
	// duplicate payment; DCOG 2021 ৩.৫.১). Additive, 2026-12-02.
	EvAdvanceRefundDue = "shield.advance_fee.refund_due"
	// EvAdvanceRefundOverdue: due_at passed and money is still held (ops / pulse alert). Additive, 2026-12-02.
	EvAdvanceRefundOverdue = "shield.advance_fee.refund_overdue"
	EvDispatchSLABreached  = "shield.dispatch_sla.breached"
	EvParcelBooked         = "shield.parcel.booked"
	EvParcelStatusChanged  = "shield.parcel.status_changed"
	EvParcelDelivered      = "shield.parcel.delivered"
	EvParcelReturned       = "shield.parcel.returned"
	EvParcelSettled        = "shield.parcel.settled"
	EvBlacklistReported    = "shield.blacklist.reported"
	EvBlacklistVerified    = "shield.blacklist.verified"
	EvBlacklistRejected    = "shield.blacklist.rejected"
	EvBlacklistWithdrawn   = "shield.blacklist.withdrawn"
	// EvCalibrationComputed: a workspace's calibration snapshot of the day was computed (aggregates only). Beta D6.
	EvCalibrationComputed = "shield.calibration.snapshot_computed"
)

// Consumed events.
const (
	EvOrderPendingVerification = "sales.order.pending_verification"
	EvOrderAmended             = "sales.order.amended"
	EvOrderReadyForDispatch    = "sales.order.ready_for_dispatch"
	EvOrderDelivered           = "sales.order.delivered"
	EvOrderRefused             = "sales.order.refused"
	EvOrderReturned            = "sales.order.returned"
	EvOrderCancelled           = "sales.order.cancelled"
	EvContactMerged            = "crm.contact.merged"
	EvContactArchived          = "crm.contact.archived"
	// EvOpsSettingUpdated: the operator changed a settings layer in the ops console (key names, never values): a
	// tighter not-ready cap re-checks the open advances (BUG-1014). Consumed since 2026-12-19.
	EvOpsSettingUpdated = "ops.setting.updated"
)

// payments.* events shield consumes for the advance fees it collects through contracts.Payments (ADR-0021 step 4).
var paymentEvents = []string{contracts.EventPaymentCaptured, contracts.EventPaymentFailed, contracts.EventPaymentExpired,
	contracts.EventPaymentCancelled, contracts.EventPaymentRefunded}

// Job kinds.
const (
	JobVoiceCall      = "shield.voice_call"
	JobVoicePoll      = "shield.voice_poll"
	JobAdvanceRequest = "shield.advance_request"
	JobAdvanceExpire  = "shield.advance_expire"
	JobAdvanceRemind  = "shield.advance_remind"
	JobDispatchSLA    = "shield.dispatch_sla"
	JobBookParcel     = "shield.book_parcel"
	JobTrackParcel    = "shield.track_parcel"
	JobPurgeNetwork   = "shield.purge_network"
	// Added 2026-12-02 (advance fee on payments).
	JobAdvanceRefund        = "shield.advance_refund"         // refund a paid advance in full (order cancelled; setting advance_refund_on_cancel)
	JobAdvanceRefundOverdue = "shield.advance_refund_overdue" // at refund_due_at: alert when money is still held
	JobAdvanceCloseAttempts = "shield.advance_close_attempts" // cancel the open payments attempts of a closed advance
	// JobAdvanceRefundCheck follows a refund payments answered as pending until it settles: a failure, or a refund
	// handed to the merchant (manual), is told to the owners through refund_due. Added 2026-12-12 (BUG-0503).
	JobAdvanceRefundCheck = "shield.advance_refund_check"
	// JobAdvanceRecheck re-checks the tenant's open advances after the merchant tightened the not-ready cap
	// (advance_fee_goods_ready_to_ship off, a lower advance_fee_cap_percent_not_ready). Added 2026-12-18 (BUG-1014).
	JobAdvanceRecheck = "shield.advance_recheck"
	// JobCalibration computes every workspace's calibration snapshot of the day (daily; beta D6, fraud-scoring §9).
	JobCalibration = "shield.calibration_snapshot"
)

// VerificationState is one of the verification states (fraud-scoring §10) below.
type VerificationState = string

// Verification states (fraud-scoring §10).
const (
	StAssessing       VerificationState = "assessing"
	StVoicePending    VerificationState = "voice_pending"
	StCalling         VerificationState = "calling"
	StRetryWait       VerificationState = "retry_wait"
	StExhausted       VerificationState = "exhausted"
	StAdvancePending  VerificationState = "advance_pending"
	StAwaitingPayment VerificationState = "awaiting_payment"
	StPaid            VerificationState = "paid"
	StExpired         VerificationState = "expired"
	StManualReview    VerificationState = "manual_review"
	StApproved        VerificationState = "approved"
	StRejected        VerificationState = "rejected"
)

// openStates are verification states that still wait for something.
var openStates = map[string]bool{StAssessing: true, StVoicePending: true, StCalling: true, StRetryWait: true,
	StExhausted: true, StAdvancePending: true, StAwaitingPayment: true, StExpired: true, StManualReview: true}

// CallStatus is one of the constants below.
type CallStatus = string

// Voice call statuses (shield.voice_calls.status).
const (
	CallQueued    CallStatus = "queued"
	CallRinging   CallStatus = "ringing"
	CallAnswered  CallStatus = "answered" // answered but inconclusive
	CallConfirmed CallStatus = "confirmed"
	CallDeclined  CallStatus = "declined"
	CallNoAnswer  CallStatus = "no_answer"
	CallFailed    CallStatus = "failed"
)

// AdvanceRail is one of the advance payment rails below.
type AdvanceRail = string

// Advance payment rails.
const (
	// RailPayments: the advance is collected through contracts.Payments (ADR-0021 step 4; every attempt created
	// from 2026-12-02).
	RailPayments AdvanceRail = "payments"
	// RailWallet is DEPRECATED: attempts created through the wallet kind before 2026-12-02. They finish on the legacy
	// path (wallet callbacks, IPN, expiry pull, wallet refunds); no new attempt uses it. shield.migrate_advance_payments
	// moves stragglers onto payments.
	RailWallet AdvanceRail = "wallet"
)

// AdvanceStatus is one of the advance payment statuses below.
type AdvanceStatus = string

// Advance payment statuses.
const (
	PayInitiated AdvanceStatus = "initiated"
	PayPaid      AdvanceStatus = "paid"
	PayFailed    AdvanceStatus = "failed"
	PayExpired   AdvanceStatus = "expired"
	PayCancelled AdvanceStatus = "cancelled"
	PayRefunded  AdvanceStatus = "refunded"
)

// ShipmentStatus is one of the shipment statuses below.
type ShipmentStatus = string

// Shipment statuses.
const (
	ShipBooked    ShipmentStatus = "booked"
	ShipInTransit ShipmentStatus = "in_transit"
	ShipDelivered ShipmentStatus = "delivered"
	ShipReturned  ShipmentStatus = "returned"
	ShipCancelled ShipmentStatus = "cancelled"
)

// Outcomes (local and network ledgers).
const (
	OutcomeDelivered = "delivered"
	OutcomeRefused   = "refused"
	OutcomeReturned  = "returned"
)

// Blacklist reason codes.
var blacklistReasons = []string{"refused_delivery", "fake_order", "repeated_returns", "abusive", "payment_fraud", "other"}

// Assessment is a stored assessment (API shape).
type Assessment struct {
	ID               uuid.UUID          `json:"id"`
	OrderID          uuid.UUID          `json:"order_id"`
	ContactID        *uuid.UUID         `json:"contact_id"`
	Trigger          string             `json:"trigger" ts:"AssessmentTrigger"`
	ModelVersion     string             `json:"model_version"`
	Score            int                `json:"score"`
	Decision         contracts.Decision `json:"decision"`
	DecisionBasis    string             `json:"decision_basis" ts:"DecisionBasis"`
	Probability      float64            `json:"probability"`
	Confidence       float64            `json:"confidence"`
	Reasons          []contracts.Reason `json:"reasons"`
	AdvanceFeeMinor  *int64             `json:"advance_fee_minor"`
	AmountMinor      int64              `json:"amount_minor"`
	Currency         string             `json:"currency"`
	Inputs           json.RawMessage    `json:"inputs" ts:"AssessmentInputs"`
	SettingsHash     string             `json:"settings_hash"`
	OverriddenBy     *string            `json:"overridden_by"`
	OverrideDecision *string            `json:"override_decision" ts:"'advance_fee' | 'auto_approve' | 'cancel' | 'voice_confirm' | null"`
	OverrideReason   *string            `json:"override_reason"`
	OverriddenAt     *time.Time         `json:"overridden_at"`
	CreatedAt        time.Time          `json:"created_at"`

	phoneHMAC   string
	placedAt    time.Time
	branchID    *uuid.UUID // the order's branch (BUG-1460; nil: no order, or not labelled yet; never in the API)
	deviceHMAC  string     // the order's device pseudonym (srs-2.1; "" none, never in the API)
	deviceSince time.Time  // when checkout's consent recorded it (the 30 days run from here; never in the API)
}

// MarshalJSON adds "summary": one merchant-facing sentence explaining the decision. The reasons list only the
// SRS-2 adjustments (fraud-scoring §5), so a decision driven by delivery history alone has no reasons; the
// summary always says what drove it. Reason details stored before 2026-12-19 as engineering notes are reworded the
// way Score words them now (plainReasons, BUG-1020).
func (a Assessment) MarshalJSON() ([]byte, error) {
	type plain Assessment
	p := plain(a)
	p.Reasons = a.plainReasons()
	return json.Marshal(struct {
		plain
		Summary string `json:"summary"`
	}{p, a.Summary()})
}

// plainReasons is the assessment's reasons with the details older assessments stored as scoring formulas ("D+R =
// 0.7929 < 2", "address quality 0.43 < 0.50") in Score's plain words, the new customer's evidence taken from the
// stored inputs (derived.D, derived.R). Codes and points are never changed (details are not binding, fraud-scoring
// §5); the stored row keeps what it recorded.
func (a Assessment) plainReasons() []contracts.Reason {
	var out []contracts.Reason
	for i, r := range a.Reasons {
		detail := r.Detail
		switch {
		case r.Code == contracts.ReasonNewCustomer && strings.HasPrefix(detail, "D+R = "):
			var in struct {
				Derived struct {
					D float64 `json:"D"`
					R float64 `json:"R"`
				} `json:"derived"`
			}
			_ = json.Unmarshal(a.Inputs, &in)
			detail = newCustomerDetail(in.Derived.D + in.Derived.R)
		case r.Code == contracts.ReasonPoorAddress && strings.HasPrefix(detail, "address quality "):
			detail = poorAddressDetail
		default:
			continue
		}
		if out == nil {
			out = slices.Clone(a.Reasons)
		}
		out[i].Detail = detail
	}
	if out == nil {
		return a.Reasons
	}
	return out
}

// Summary explains the assessment in one or two sentences (merchant wording, English).
func (a Assessment) Summary() string {
	if a.DecisionBasis == BasisPrepaid {
		return "Fully prepaid: nothing is collected on delivery, so there is no COD risk."
	}
	var in struct {
		Derived struct {
			D float64 `json:"D"`
			R float64 `json:"R"`
		} `json:"derived"`
		Blacklist int `json:"blacklist_reports"`
	}
	_ = json.Unmarshal(a.Inputs, &in)
	d, r := in.Derived.D, in.Derived.R
	var sb strings.Builder
	if d+r < 0.5 {
		sb.WriteString("No delivery history for this customer yet")
	} else {
		// the counts are weighted (older parcels and other shops' count less): whole parcels, "about" where rounded
		total, n := wholeParcels(d + r)
		refused, _ := wholeParcels(r)
		fmt.Fprintf(&sb, "Delivery history: %s refused or returned out of %s parcel%s with an outcome", refused, total, plural(n))
	}
	fmt.Fprintf(&sb, "; estimated refusal risk %d%%.", int(math.Round(a.Probability*100)))
	var adj []string
	for _, rs := range a.Reasons {
		if rs.Points != 0 {
			adj = append(adj, fmt.Sprintf("%s (%+d)", strings.ToLower(strings.ReplaceAll(rs.Code, "_", " ")), rs.Points))
		}
	}
	if len(adj) > 0 {
		sb.WriteString(" Adjusted for " + strings.Join(adj, ", ") + ".")
	}
	switch a.DecisionBasis {
	case BasisNewCustomerPolicy:
		sb.WriteString(" Your new-customer policy sets the minimum check.")
	case BasisBlacklistRule:
		fmt.Fprintf(&sb, " Reported by %d other shop%s: an advance is always required.", in.Blacklist, plural(in.Blacklist))
	}
	return sb.String()
}

// wholeParcels prints a weighted parcel count in whole parcels, "about N" when rounded and "less than 1" for a trace
// (BUG-0299: the summary used to say "out of 40.7929 parcels"), with the whole number for the plural.
func wholeParcels(x float64) (string, int) {
	n := math.Round(x)
	switch {
	case math.Abs(x-n) < 0.05:
		return fmt.Sprintf("%.0f", n), int(n)
	case n == 0:
		return "less than 1", 1
	}
	return fmt.Sprintf("about %.0f", n), int(n)
}

// Contract converts to the port DTO, its reason details worded as the API words them (plainReasons, BUG-1020).
func (a Assessment) Contract() contracts.Assessment {
	out := contracts.Assessment{AssessmentID: a.ID, OrderID: a.OrderID, ModelVersion: a.ModelVersion, Score: a.Score,
		Decision: a.Decision, DecisionBasis: a.DecisionBasis, Probability: a.Probability, Confidence: a.Confidence,
		Reasons: a.plainReasons(), Inputs: a.Inputs}
	if a.Decision == contracts.DecisionAdvanceFee && a.AdvanceFeeMinor != nil {
		out.AdvanceFee = &contracts.AdvanceFee{AmountMinor: *a.AdvanceFeeMinor, Currency: a.Currency, Mode: a.feeMode()}
	}
	return out
}

func (a Assessment) feeMode() string {
	var in struct {
		AdvanceFee struct {
			Mode string `json:"mode"`
		} `json:"advance_fee"`
	}
	_ = json.Unmarshal(a.Inputs, &in)
	if in.AdvanceFee.Mode == "" {
		return FeeModeDeliveryCharge
	}
	return in.AdvanceFee.Mode
}

// Verification is the per-order verification state machine row.
type Verification struct {
	ID               uuid.UUID          `json:"id"`
	OrderID          uuid.UUID          `json:"order_id"`
	ContactID        *uuid.UUID         `json:"contact_id"`
	AssessmentID     uuid.UUID          `json:"assessment_id"`
	Decision         contracts.Decision `json:"decision"`
	State            VerificationState  `json:"state"`
	VoiceAttempts    int                `json:"voice_attempts"`
	VoiceAttemptBase int                `json:"voice_attempt_base"`
	NextAttemptAt    *time.Time         `json:"next_attempt_at"`
	ReviewReason     *string            `json:"review_reason"`
	AdvanceDueAt     *time.Time         `json:"advance_due_at"`
	AdvancePaidAt    *time.Time         `json:"advance_paid_at"`
	OutcomeReason    *string            `json:"outcome_reason"`
	LastVoiceResult  *string            `json:"last_voice_outcome" ts:"'confirmed' | 'declined' | 'failed' | 'no_answer' | 'unclear' | null"`
	Version          int                `json:"version"`
	CreatedAt        time.Time          `json:"created_at"`
	UpdatedAt        time.Time          `json:"updated_at"`

	branchID *uuid.UUID // the order's branch (BUG-1460; nil until labelled; never in the API)
}

// VoiceCall is one call attempt.
type VoiceCall struct {
	ID             uuid.UUID       `json:"id"`
	VerificationID uuid.UUID       `json:"verification_id"`
	OrderID        uuid.UUID       `json:"order_id"`
	Attempt        int             `json:"attempt"`
	Provider       string          `json:"provider"`
	ProviderCallID *string         `json:"provider_call_id"`
	Status         CallStatus      `json:"status"`
	Outcome        *string         `json:"outcome"`
	Script         json.RawMessage `json:"script" ts:"{ turns?: string[]; ssml?: string; language?: string }"`
	DTMF           *string         `json:"dtmf"`
	Transcript     *string         `json:"transcript"`
	NewAddress     *string         `json:"new_address"`
	DurationS      *int            `json:"duration_s"`
	Polls          int             `json:"polls"`
	StartedAt      *time.Time      `json:"started_at"`
	EndedAt        *time.Time      `json:"ended_at"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
}

// AdvancePayment is one attempt at collecting an advance fee (rail payments: through contracts.Payments; rail wallet:
// the deprecated wallet kind).
type AdvancePayment struct {
	ID             uuid.UUID `json:"id"`
	VerificationID uuid.UUID `json:"verification_id"`
	OrderID        uuid.UUID `json:"order_id"`
	Attempt        int       `json:"attempt"`
	// Rail is RailPayments or RailWallet (deprecated). Added 2026-12-02.
	Rail AdvanceRail `json:"rail" ts:"?"`
	// Provider is the payment provider (payments rail: the one the shopper chose, "" until then) or the wallet.
	Provider string `json:"provider" ts:"AdvanceProvider | ''"`
	// PaymentAttemptID is the contracts.Payments attempt that holds (or last tried to collect) the money. Added 2026-12-02.
	PaymentAttemptID *uuid.UUID `json:"payment_attempt_id" ts:"?"`
	// RefundDueAt / RefundDueReason: the refund clock when the advance must go back to the shopper (DCOG 2021 ৩.৫.১;
	// kb/legal/bangladesh-payments-and-bkash.md §5 A7–A11). Added 2026-12-02.
	RefundDueAt       *time.Time    `json:"refund_due_at" ts:"?"`
	RefundDueReason   *string       `json:"refund_due_reason" ts:"?"`
	AmountMinor       int64         `json:"amount_minor"`
	Currency          string        `json:"currency"`
	Mode              AdvanceMode   `json:"mode"`
	ProviderPaymentID *string       `json:"provider_payment_id"`
	PaymentURL        *string       `json:"payment_url"`
	LinkURL           *string       `json:"link_url"`
	LinkJTI           *uuid.UUID    `json:"link_jti"`
	Status            AdvanceStatus `json:"status"`
	TrxID             *string       `json:"trx_id"`
	FailureCode       *string       `json:"failure_code"`
	PaidAmountMinor   *int64        `json:"paid_amount_minor"`
	Unallocated       bool          `json:"unallocated"`
	ExpiresAt         time.Time     `json:"expires_at"`
	PaidAt            *time.Time    `json:"paid_at"`
	RefundedAt        *time.Time    `json:"refunded_at"`
	RefundRef         *string       `json:"refund_ref"`
	NotifiedAt        *time.Time    `json:"notified_at"`
	RemindedAt        *time.Time    `json:"reminded_at"`
	ReturnURL         *string       `json:"-"`
	RefundStartedAt   *time.Time    `json:"-"`
	// RefundedAmountMinor is what was refunded to the wallet (a refund may be partial).
	RefundedAmountMinor *int64    `json:"refunded_amount_minor" ts:"?"`
	CreatedAt           time.Time `json:"created_at"`
	UpdatedAt           time.Time `json:"updated_at"`
	// RefundMode is how this advance goes back to the shopper (rail payments, provider known): "api" (bKash: Owletly
	// sends the refund) or "manual" (Nagad: the merchant refunds in the Nagad merchant panel, then confirms the pending
	// manual refund under Payments with Nagad's reference). Response-only (not stored). Added 2026-12-02.
	RefundMode string `json:"refund_mode,omitempty" ts:"-"`
	// ManualRefundID is the payments refund waiting for the merchant, on the answer of a refund request in manual
	// mode (POST /v1/payments/refunds/{id}/confirm settles it). Response-only. Added 2026-12-02.
	ManualRefundID *uuid.UUID `json:"manual_refund_id,omitempty" ts:"-"`
	// RefundOutside says why the money still held can only go back to the shopper outside Owletly (RefundOutside*:
	// no_online_payment, refund_window_closed, wallet_rest, no_refund_api): refund it from the provider's merchant panel,
	// then record it (POST …/record-refund). Empty when Owletly refunds it or nothing is held. Response-only. Added
	// 2026-12-18 (BUG-1021); on the wallet rail also Nagad and bKash past its window since 2026-12-19.
	RefundOutside RefundOutside `json:"refund_outside,omitempty"`
}

// ShipmentEvent is one status step of a shipment.
type ShipmentEvent struct {
	Status        ShipmentStatus `json:"status"`
	CourierStatus string         `json:"courier_status"`
	At            time.Time      `json:"at"`
	Note          string         `json:"note,omitempty"`
	Source        string         `json:"source" ts:"'booking' | 'manual' | 'poll' | 'seed' | 'webhook'"` // booking | webhook | poll | manual | seed
}

// Shipment is a courier parcel for an order.
type Shipment struct {
	ID                uuid.UUID       `json:"id"`
	OrderID           uuid.UUID       `json:"order_id"`
	Attempt           int             `json:"attempt"`
	Courier           string          `json:"courier" ts:"CourierProvider"`
	MerchantRef       string          `json:"merchant_ref"`
	ConsignmentID     *string         `json:"consignment_id"`
	TrackingCode      *string         `json:"tracking_code"`
	Status            ShipmentStatus  `json:"status"`
	CourierStatus     *string         `json:"courier_status"`
	CODAmountMinor    int64           `json:"cod_amount_minor"`
	DeliveryFeeMinor  int64           `json:"delivery_fee_minor"`
	ReturnFeeMinor    int64           `json:"return_fee_minor"`
	CODCollectedMinor *int64          `json:"cod_collected_minor"`
	CODFeeMinor       *int64          `json:"cod_fee_minor"`
	Currency          string          `json:"currency"`
	Events            []ShipmentEvent `json:"events"`
	ReturnReason      *string         `json:"return_reason" ts:"'refused' | 'undeliverable' | null"`
	SettlementID      *string         `json:"settlement_id"`
	SettledAt         *time.Time      `json:"settled_at"`
	Source            string          `json:"source" ts:"'auto' | 'manual' | 'seed'"`
	BookedBy          *string         `json:"booked_by"`
	TrackFailures     int             `json:"track_failures"`
	NeedsAttention    bool            `json:"needs_attention"`
	LastTrackedAt     *time.Time      `json:"last_tracked_at"`
	BookedAt          time.Time       `json:"booked_at"`
	PickedUpAt        *time.Time      `json:"picked_up_at"`
	DeliveredAt       *time.Time      `json:"delivered_at"`
	ReturnedAt        *time.Time      `json:"returned_at"`
	CancelledAt       *time.Time      `json:"cancelled_at"`
	CreatedAt         time.Time       `json:"created_at"`
	UpdatedAt         time.Time       `json:"updated_at"`
}

// BlacklistReport is what this merchant reported (tenant-local view).
type BlacklistReport struct {
	ID          uuid.UUID  `json:"id"`
	OrderID     *uuid.UUID `json:"order_id"`
	ContactID   *uuid.UUID `json:"contact_id"`
	ReasonCode  string     `json:"reason_code" ts:"BlacklistReasonCode"`
	Note        *string    `json:"note"`
	Status      string     `json:"status" ts:"ReportStatus"` // active | withdrawn | rejected | expired
	Verified    bool       `json:"verified"`
	VerifiedAt  *time.Time `json:"verified_at"`
	VerifiedBy  *string    `json:"verified_by"`
	CreatedBy   *string    `json:"created_by"`
	ExpiresAt   time.Time  `json:"expires_at"`
	WithdrawnAt *time.Time `json:"withdrawn_at"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

var errVerificationNotFound = apperr.NotFound("verification", nil)

// callStatusFor maps a telephony transport status + outcome to a voice call status.
func callStatusFor(status, outcome string) string {
	switch status {
	case "queued":
		return CallQueued
	case "ringing":
		return CallRinging
	case "completed":
		switch outcome {
		case "confirmed", "address_changed":
			return CallConfirmed
		case "declined":
			return CallDeclined
		}
		return CallAnswered
	case "no_answer", "busy":
		return CallNoAnswer
	}
	return CallFailed
}

// callFinal reports whether a voice call status is final.
func callFinal(s string) bool { return s != CallQueued && s != CallRinging }

// catalogOutcome maps a call status to the event-catalog outcome enum.
func catalogOutcome(s string) string {
	switch s {
	case CallConfirmed:
		return "confirmed"
	case CallDeclined:
		return "declined"
	case CallNoAnswer:
		return "no_answer"
	case CallAnswered:
		return "unclear"
	}
	return "failed"
}

// shipStatusFor maps a normalised courier status to a shipment status.
func shipStatusFor(courierStatus string) string {
	switch courierStatus {
	case "pending", "hold":
		return ShipBooked
	case "picked_up", "in_transit":
		return ShipInTransit
	case "delivered", "partial_delivered":
		return ShipDelivered
	case "returned":
		return ShipReturned
	case "cancelled":
		return ShipCancelled
	}
	return ShipBooked
}

// shipRank orders shipment statuses so updates never go backwards.
func shipRank(s string) int {
	switch s {
	case ShipBooked:
		return 0
	case ShipInTransit:
		return 1
	}
	return 2 // delivered | returned | cancelled are terminal
}
