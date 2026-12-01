package shield

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/sola/core/internal/contracts"
	"github.com/patihash/sola/core/internal/platform/apperr"
)

// ModuleID is the module id (schema, URLs, events).
const ModuleID = "shield"

// pepperVersion is the version of SOLA_PII_PEPPER network keys are derived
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
	EvDispatchSLABreached   = "shield.dispatch_sla.breached"
	EvParcelBooked          = "shield.parcel.booked"
	EvParcelStatusChanged   = "shield.parcel.status_changed"
	EvParcelDelivered       = "shield.parcel.delivered"
	EvParcelReturned        = "shield.parcel.returned"
	EvParcelSettled         = "shield.parcel.settled"
	EvBlacklistReported     = "shield.blacklist.reported"
	EvBlacklistVerified     = "shield.blacklist.verified"
	EvBlacklistRejected     = "shield.blacklist.rejected"
	EvBlacklistWithdrawn    = "shield.blacklist.withdrawn"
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
)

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
)

// Verification states (fraud-scoring §10).
const (
	StAssessing       = "assessing"
	StVoicePending    = "voice_pending"
	StCalling         = "calling"
	StRetryWait       = "retry_wait"
	StExhausted       = "exhausted"
	StAdvancePending  = "advance_pending"
	StAwaitingPayment = "awaiting_payment"
	StPaid            = "paid"
	StExpired         = "expired"
	StManualReview    = "manual_review"
	StApproved        = "approved"
	StRejected        = "rejected"
)

// openStates are verification states that still wait for something.
var openStates = map[string]bool{StAssessing: true, StVoicePending: true, StCalling: true, StRetryWait: true,
	StExhausted: true, StAdvancePending: true, StAwaitingPayment: true, StExpired: true, StManualReview: true}

// Voice call statuses (shield.voice_calls.status).
const (
	CallQueued    = "queued"
	CallRinging   = "ringing"
	CallAnswered  = "answered" // answered but inconclusive
	CallConfirmed = "confirmed"
	CallDeclined  = "declined"
	CallNoAnswer  = "no_answer"
	CallFailed    = "failed"
)

// Advance payment statuses.
const (
	PayInitiated = "initiated"
	PayPaid      = "paid"
	PayFailed    = "failed"
	PayExpired   = "expired"
	PayCancelled = "cancelled"
	PayRefunded  = "refunded"
)

// Shipment statuses.
const (
	ShipBooked    = "booked"
	ShipInTransit = "in_transit"
	ShipDelivered = "delivered"
	ShipReturned  = "returned"
	ShipCancelled = "cancelled"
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
	Trigger          string             `json:"trigger"`
	ModelVersion     string             `json:"model_version"`
	Score            int                `json:"score"`
	Decision         contracts.Decision `json:"decision"`
	DecisionBasis    string             `json:"decision_basis"`
	Probability      float64            `json:"probability"`
	Confidence       float64            `json:"confidence"`
	Reasons          []contracts.Reason `json:"reasons"`
	AdvanceFeeMinor  *int64             `json:"advance_fee_minor"`
	AmountMinor      int64              `json:"amount_minor"`
	Currency         string             `json:"currency"`
	Inputs           json.RawMessage    `json:"inputs"`
	SettingsHash     string             `json:"settings_hash"`
	OverriddenBy     *string            `json:"overridden_by"`
	OverrideDecision *string            `json:"override_decision"`
	OverrideReason   *string            `json:"override_reason"`
	OverriddenAt     *time.Time         `json:"overridden_at"`
	CreatedAt        time.Time          `json:"created_at"`

	phoneHMAC string
	placedAt  time.Time
}

// MarshalJSON adds "summary": one merchant-facing sentence explaining the decision. The reasons list only the
// SRS-2 adjustments (fraud-scoring §5), so a decision driven by delivery history alone has no reasons; the
// summary always says what drove it.
func (a Assessment) MarshalJSON() ([]byte, error) {
	type plain Assessment
	return json.Marshal(struct {
		plain
		Summary string `json:"summary"`
	}{plain(a), a.Summary()})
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
		fmt.Fprintf(&sb, "Delivery history: %s refused or returned out of %s parcels with an outcome", trimFloat(r), trimFloat(d+r))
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

// Contract converts to the port DTO.
func (a Assessment) Contract() contracts.Assessment {
	out := contracts.Assessment{AssessmentID: a.ID, OrderID: a.OrderID, ModelVersion: a.ModelVersion, Score: a.Score,
		Decision: a.Decision, DecisionBasis: a.DecisionBasis, Probability: a.Probability, Confidence: a.Confidence,
		Reasons: a.Reasons, Inputs: a.Inputs}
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
	State            string             `json:"state"`
	VoiceAttempts    int                `json:"voice_attempts"`
	VoiceAttemptBase int                `json:"voice_attempt_base"`
	NextAttemptAt    *time.Time         `json:"next_attempt_at"`
	ReviewReason     *string            `json:"review_reason"`
	AdvanceDueAt     *time.Time         `json:"advance_due_at"`
	AdvancePaidAt    *time.Time         `json:"advance_paid_at"`
	OutcomeReason    *string            `json:"outcome_reason"`
	LastVoiceResult  *string            `json:"last_voice_outcome"`
	Version          int                `json:"version"`
	CreatedAt        time.Time          `json:"created_at"`
	UpdatedAt        time.Time          `json:"updated_at"`
}

// VoiceCall is one call attempt.
type VoiceCall struct {
	ID             uuid.UUID       `json:"id"`
	VerificationID uuid.UUID       `json:"verification_id"`
	OrderID        uuid.UUID       `json:"order_id"`
	Attempt        int             `json:"attempt"`
	Provider       string          `json:"provider"`
	ProviderCallID *string         `json:"provider_call_id"`
	Status         string          `json:"status"`
	Outcome        *string         `json:"outcome"`
	Script         json.RawMessage `json:"script"`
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

// AdvancePayment is one wallet payment attempt for an advance fee.
type AdvancePayment struct {
	ID                uuid.UUID  `json:"id"`
	VerificationID    uuid.UUID  `json:"verification_id"`
	OrderID           uuid.UUID  `json:"order_id"`
	Attempt           int        `json:"attempt"`
	Provider          string     `json:"provider"`
	AmountMinor       int64      `json:"amount_minor"`
	Currency          string     `json:"currency"`
	Mode              string     `json:"mode"`
	ProviderPaymentID *string    `json:"provider_payment_id"`
	PaymentURL        *string    `json:"payment_url"`
	LinkURL           *string    `json:"link_url"`
	LinkJTI           *uuid.UUID `json:"link_jti"`
	Status            string     `json:"status"`
	TrxID             *string    `json:"trx_id"`
	FailureCode       *string    `json:"failure_code"`
	PaidAmountMinor   *int64     `json:"paid_amount_minor"`
	Unallocated       bool       `json:"unallocated"`
	ExpiresAt         time.Time  `json:"expires_at"`
	PaidAt            *time.Time `json:"paid_at"`
	RefundedAt        *time.Time `json:"refunded_at"`
	RefundRef         *string    `json:"refund_ref"`
	NotifiedAt        *time.Time `json:"notified_at"`
	RemindedAt        *time.Time `json:"reminded_at"`
	ReturnURL         *string    `json:"-"`
	RefundStartedAt   *time.Time `json:"-"`
	// RefundedAmountMinor is what was refunded to the wallet (a refund may be partial).
	RefundedAmountMinor *int64    `json:"refunded_amount_minor"`
	CreatedAt           time.Time `json:"created_at"`
	UpdatedAt           time.Time `json:"updated_at"`
}

// ShipmentEvent is one status step of a shipment.
type ShipmentEvent struct {
	Status        string    `json:"status"`
	CourierStatus string    `json:"courier_status"`
	At            time.Time `json:"at"`
	Note          string    `json:"note,omitempty"`
	Source        string    `json:"source"` // booking | webhook | poll | manual | seed
}

// Shipment is a courier parcel for an order.
type Shipment struct {
	ID                uuid.UUID       `json:"id"`
	OrderID           uuid.UUID       `json:"order_id"`
	Attempt           int             `json:"attempt"`
	Courier           string          `json:"courier"`
	MerchantRef       string          `json:"merchant_ref"`
	ConsignmentID     *string         `json:"consignment_id"`
	TrackingCode      *string         `json:"tracking_code"`
	Status            string          `json:"status"`
	CourierStatus     *string         `json:"courier_status"`
	CODAmountMinor    int64           `json:"cod_amount_minor"`
	DeliveryFeeMinor  int64           `json:"delivery_fee_minor"`
	ReturnFeeMinor    int64           `json:"return_fee_minor"`
	CODCollectedMinor *int64          `json:"cod_collected_minor"`
	CODFeeMinor       *int64          `json:"cod_fee_minor"`
	Currency          string          `json:"currency"`
	Events            []ShipmentEvent `json:"events"`
	ReturnReason      *string         `json:"return_reason"`
	SettlementID      *string         `json:"settlement_id"`
	SettledAt         *time.Time      `json:"settled_at"`
	Source            string          `json:"source"`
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
	ReasonCode  string     `json:"reason_code"`
	Note        *string    `json:"note"`
	Status      string     `json:"status"` // active | withdrawn | rejected | expired
	Verified    bool       `json:"verified"`
	VerifiedAt  *time.Time `json:"verified_at"`
	VerifiedBy  *string    `json:"verified_by"`
	CreatedBy   *string    `json:"created_by"`
	ExpiresAt   time.Time  `json:"expires_at"`
	WithdrawnAt *time.Time `json:"withdrawn_at"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

// Errors.
var (
	errVerificationNotFound = apperr.NotFound("verification", nil)
	errNoRisk               = apperr.Unprocessable("phone_required", "the order has no valid customer phone to assess")
)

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
