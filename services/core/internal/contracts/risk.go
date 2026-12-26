// Owned by module shield. Consumers must not edit; request changes from the owner.

package contracts

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
)

// Decision is shield's verdict for a COD order (kb/architecture/fraud-scoring.md).
type Decision string

// Decisions, in increasing strictness.
const (
	DecisionAutoApprove  Decision = "auto_approve"  // → ready_for_dispatch
	DecisionVoiceConfirm Decision = "voice_confirm" // → voice_confirming
	DecisionAdvanceFee   Decision = "advance_fee"   // → advance_required
)

// ReasonCode is one of the reason codes (binding, fraud-scoring §5) below.
type ReasonCode = string

// Reason codes (binding, fraud-scoring §5).
const (
	ReasonBlacklisted       ReasonCode = "BLACKLISTED"
	ReasonVelocity          ReasonCode = "VELOCITY"
	ReasonHighValueNew      ReasonCode = "HIGH_VALUE_NEW"
	ReasonPoorAddress       ReasonCode = "POOR_ADDRESS"
	ReasonLoyalCustomer     ReasonCode = "LOYAL_CUSTOMER"
	ReasonNewCustomer       ReasonCode = "NEW_CUSTOMER"
	ReasonTelemetryDegraded ReasonCode = "TELEMETRY_DEGRADED"
	ReasonPrepaid           ReasonCode = "PREPAID"
	// ReasonDeviceReuse (srs-2.1, beta D6, fraud-scoring §3.8): the order's device placed orders with other phone
	// numbers in the window. Scored only where shield.device_reuse is on.
	ReasonDeviceReuse ReasonCode = "DEVICE_REUSE"
)

// FlagShieldDeviceReuse is shield's flag for DEVICE_REUSE (srs-2.1, beta D6; off by default). Added 2026-12-26 by
// shield for checkout: the device code is collected only where it is used, so the checkout page makes and sends its
// device code, and checkout records the pseudonym, only for a workspace that has this flag on.
const FlagShieldDeviceReuse = "shield.device_reuse"

// AssessInput is what shield needs to score an order.
type AssessInput struct {
	OrderID     uuid.UUID  `json:"order_id"`
	ContactID   *uuid.UUID `json:"contact_id,omitempty"`
	Phone       string     `json:"phone"`        // E.164; shield hashes it (PhoneHMAC) for network data
	AmountMinor int64      `json:"amount_minor"` // amount due on delivery
	Currency    string     `json:"currency"`
	Channel     Channel    `json:"channel"`
	Address     Address    `json:"address"`
	IsPrepaid   bool       `json:"is_prepaid"`
}

// Reason explains a score adjustment.
type Reason struct {
	Code   ReasonCode `json:"code"`
	Points int        `json:"points"`
	Detail string     `json:"detail"`
}

// AdvanceFee is set when Decision = advance_fee.
type AdvanceFee struct {
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
	Mode        string `json:"mode" ts:"AdvanceMode"` // "delivery_charge" | "percent"
}

// Assessment is shield's result (fraud-scoring §6).
type Assessment struct {
	AssessmentID  uuid.UUID       `json:"assessment_id"`
	OrderID       uuid.UUID       `json:"order_id"`
	ModelVersion  string          `json:"model_version"` // "srs-2"; "srs-2.1" with DEVICE_REUSE (shield.device_reuse)
	Score         int             `json:"score"`         // 0–100
	Decision      Decision        `json:"decision"`
	DecisionBasis string          `json:"decision_basis" ts:"DecisionBasis"` // score | prepaid | new_customer_policy | blacklist_rule
	Probability   float64         `json:"probability"`                       // posterior refusal probability
	Confidence    float64         `json:"confidence"`
	Reasons       []Reason        `json:"reasons"`
	AdvanceFee    *AdvanceFee     `json:"advance_fee,omitempty"`
	Inputs        json.RawMessage `json:"inputs,omitempty" ts:"AssessmentInputs"` // snapshot (no raw phone)
}

// CustomerRisk is shield's summary of one customer phone for a merchant (badges in
// crm / closer). It never reveals other merchants' identities or raw network rows.
type CustomerRisk struct {
	Score            int      `json:"score"`       // SRS-2 score of a typical COD order (no order-specific adjustments)
	Decision         Decision `json:"decision"`    // what shield would decide for such an order
	Probability      float64  `json:"probability"` // posterior refusal probability
	Confidence       float64  `json:"confidence"`
	NewCustomer      bool     `json:"new_customer"`
	DeliveredWithYou int      `json:"delivered_with_you"` // merchant-local history
	RefusedWithYou   int      `json:"refused_with_you"`
	BlacklistReports int      `json:"blacklist_reports"` // distinct merchants with a verified report
	Reasons          []Reason `json:"reasons"`
}

// Risk is provided by shield.
type Risk interface {
	// Assess scores an order with SRS-2, stores the assessment and publishes
	// shield.assessment.completed. It does not move the order (shield's own
	// verification flow reacts to sales.order.pending_verification).
	Assess(ctx context.Context, tenantID uuid.UUID, in AssessInput) (Assessment, error)

	// Added by shield 2026-11-20 (additive; fakes should embed Risk).

	// LatestAssessment returns the most recent assessment of an order
	// (not-found error when the order was never assessed).
	LatestAssessment(ctx context.Context, tenantID, orderID uuid.UUID) (Assessment, error)
	// Simulate scores a hypothetical order without storing or publishing
	// anything (what-if; in.OrderID may be uuid.Nil).
	Simulate(ctx context.Context, tenantID uuid.UUID, in AssessInput) (Assessment, error)
	// CustomerRisk summarises the customer behind phone (any format) for this merchant.
	CustomerRisk(ctx context.Context, tenantID uuid.UUID, phone string) (CustomerRisk, error)
}
