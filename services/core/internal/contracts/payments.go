// Owned by module payments. Consumers must not edit; request changes from the owner.

package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Payments is Flow B of ADR-0021: a shopper pays the MERCHANT (the merchant is the merchant of record; money
// goes straight to the merchant's own bKash merchant account or Stripe connected account; Owletly never holds it).
// Consumers: checkout (prepaid orders), sales (refunds), shield (advance fees, after it migrates off the
// wallet kind). Rails follow the tenant's country pack (contracts.Workspace → Pack): BD = bKash (cash on
// delivery stays the default and needs no payment), elsewhere = Stripe-hosted Checkout (cards, SAQ A).
//
// A payment is never accepted on a client redirect: an attempt reaches PaymentCaptured only from a verified
// provider webhook or a server-side pull (D-057). Consumers learn the outcome from the events below (or by
// polling GetAttempt), never from the shopper's return URL.

// Payment purposes.
const (
	PaymentPurposeOrderPrepayment = "order_prepayment" // the shopper prepays an order (checkout)
	PaymentPurposeAdvanceFee      = "advance_fee"      // advance delivery charge on a COD order (shield)
)

// PaymentProviderName is the provider a payment, refund, settlement or provider row of Flow B names. Nagad is one: a
// merchant's own Nagad account took shoppers' payments until the founders' decision of 2026-12-07, and those rows stay
// (BUG-1541). SSLCommerz, the dormant Bangladesh card contingency, is left out on purpose: the SDK types it apart
// (SSLCommerzProviderName, AnyProviderName where it can appear) so that exhaustive label maps keep compiling.
type PaymentProviderName = string

// Payment providers (PaymentProviderName).
const (
	PaymentProviderBkash  PaymentProviderName = "bkash"
	PaymentProviderNagad  PaymentProviderName = "nagad"
	PaymentProviderStripe PaymentProviderName = "stripe"
)

// PaymentMode is a payment provider's mode.
type PaymentMode = string

// Payment provider modes.
const (
	PaymentModeSimulator PaymentMode = "simulator" // OWLETLY_INTEGRATIONS_MODE=simulator: no provider is called
	PaymentModeTest      PaymentMode = "test"      // provider sandbox / test mode (bKash sandbox, Stripe test keys)
	PaymentModeLive      PaymentMode = "live"      // real money; gated by ADR-0021 (counsel items, sandbox runs)
)

// IntegrationMode is how the integrations run (OWLETLY_INTEGRATIONS_MODE).
type IntegrationMode = string

// Integration modes.
const (
	IntegrationsSimulator IntegrationMode = "simulator" // every provider is its simulator
	IntegrationsLive      IntegrationMode = "live"
)

// Payment attempt statuses: the ADR-0021 state machine.
//
//	created → requires_action | authorised | captured
//	requires_action → authorised | captured | failed | expired
//	authorised → captured | voided | expired
//	captured → partially_refunded | refunded | disputed;  partially_refunded → refunded
//	disputed → captured (won) | refunded (lost)
const (
	PaymentCreated           = "created"
	PaymentRequiresAction    = "requires_action" // the shopper must act on NextAction (hosted page, 3-D Secure)
	PaymentAuthorised        = "authorised"
	PaymentCaptured          = "captured"
	PaymentPartiallyRefunded = "partially_refunded"
	PaymentRefunded          = "refunded"
	PaymentDisputed          = "disputed"
	PaymentFailed            = "failed"
	PaymentExpired           = "expired"
	PaymentVoided            = "voided"
	// PaymentCancelled: the payer gave up on the hosted page, or the caller cancelled an open attempt
	// (CancelAttempt). Final. Added by payments 2026-12-01.
	PaymentCancelled = "cancelled"
)

// PaymentStatusFinal reports whether no further transition is possible.
func PaymentStatusFinal(s string) bool {
	switch s {
	case PaymentFailed, PaymentExpired, PaymentVoided, PaymentRefunded, PaymentCancelled:
		return true
	}
	return false
}

// PaymentStatusOpen reports whether the attempt still waits for the payer or a capture.
func PaymentStatusOpen(s string) bool {
	switch s {
	case PaymentCreated, PaymentRequiresAction, PaymentAuthorised:
		return true
	}
	return false
}

// PaymentStatusPaid reports whether the attempt holds captured money (possibly partly refunded or disputed).
func PaymentStatusPaid(s string) bool {
	switch s {
	case PaymentCaptured, PaymentPartiallyRefunded, PaymentDisputed:
		return true
	}
	return false
}

// PaymentNextType is one of the next action types below.
type PaymentNextType = string

// Next action types.
const (
	PaymentNextRedirect PaymentNextType = "redirect" // send the shopper to URL (provider-hosted page; Owletly never sees card data)
	PaymentNextNone     PaymentNextType = "none"     // nothing to do (e.g. already captured)
)

// Why a provider is not usable (PaymentProviderStatus.Reason).
const (
	PaymentReasonNotInPack            = "not_in_country_pack"   // the tenant's country pack does not offer it
	PaymentReasonDisabled             = "disabled_for_tenant"   // not in the tenant's providers.enabled setting
	PaymentReasonKilled               = "provider_killed"       // kill-switch flag payments.provider.<name>.enabled off
	PaymentReasonCredentialsMissing   = "credentials_missing"   // merchant credentials not configured
	PaymentReasonOnboardingIncomplete = "onboarding_incomplete" // Stripe connected account cannot take charges yet
	PaymentReasonLiveGated            = "live_mode_gated"       // live keys present but live mode is not enabled
	// PaymentReasonContingencyOff: a provider of the country pack's dormant contingency (Bangladesh: sslcommerz, the
	// card contingency of D-585 / D-586) while the operator switch payments.bd_card_contingency is off. Added by
	// payments 2026-12-03 (additive).
	PaymentReasonContingencyOff = "contingency_off"
	// PaymentReasonOperatorOverride: the country pack offers the provider, but an operator's per-workspace override
	// withholds it (ADR-0021 §3, PaymentProviderOverride). Added by payments 2026-12-18 (additive, BUG-0481).
	PaymentReasonOperatorOverride = "operator_override"
)

// PaymentProviderOverride is an operator's per-workspace override of the country pack's checkout payment providers
// (ADR-0021 §3 "ops can override per tenant"; founders' default of 2026-12-18, BUG-0481). An override only ever
// narrows the pack: the workspace keeps the providers listed in Providers that its pack offers now (a dormant
// contingency provider only while its switch is on) and the pack's other providers are Withheld (reason
// PaymentReasonOperatorOverride). It never makes a provider usable that the country does not offer. Every override
// carries a reason, is audited and is cleared back to the pack's own choice. Added by payments 2026-12-18 (additive).
type PaymentProviderOverride struct {
	// Allowed are the providers an operator may choose from now: the ones the workspace's country pack offers (its
	// contingency providers only while the contingency switch is on). Never anything else.
	Allowed []string `json:"allowed"`
	// Active reports that an override is in force; without one the pack decides and the fields below are empty.
	Active bool `json:"active"`
	// Providers are the providers the override keeps, as stored (a stored contingency provider is not offered while
	// the contingency is off). Withheld are the providers of Allowed it takes away now.
	Providers []string   `json:"providers"`
	Withheld  []string   `json:"withheld"`
	Reason    string     `json:"reason,omitempty"`
	SetBy     string     `json:"set_by,omitempty"`
	SetAt     *time.Time `json:"set_at,omitempty"`
}

// PaymentProviderOverrides is an optional extension of Payments (type-assert it): the workspace's provider override
// for the ops tenant page. Writes go through payments' ops actions (payments.set_provider_override,
// payments.clear_provider_override), which need a reason. Added by payments 2026-12-18 (additive, BUG-0481).
type PaymentProviderOverrides interface {
	ProviderOverride(ctx context.Context, tenantID uuid.UUID) (PaymentProviderOverride, error)
}

// RefundStatus is one of the payment refund statuses below.
type RefundStatus = string

// Payment refund statuses.
const (
	PaymentRefundPending   RefundStatus = "pending"
	PaymentRefundSucceeded RefundStatus = "succeeded"
	PaymentRefundFailed    RefundStatus = "failed"
)

// PaymentRefundOrigin is one of the constants below.
type PaymentRefundOrigin = string

// Payment refund origins (PaymentRefund.Origin). Added 2026-12-02 (additive).
const (
	PaymentRefundOriginOwletly  PaymentRefundOrigin = "owletly"  // sent through the provider's refund API by Owletly
	PaymentRefundOriginProvider PaymentRefundOrigin = "provider" // made outside Owletly and detected on a pull (the provider's dashboard)
	// PaymentRefundOriginManual: the provider has no refund API in Owletly (Nagad): Refund records a PENDING manual
	// refund the merchant makes in the provider's merchant panel and then confirms in Owletly with the provider's
	// reference (or cancels); only the confirmation moves money in Owletly's records (payments.payment.refunded).
	PaymentRefundOriginManual PaymentRefundOrigin = "manual"
)

// PaymentRefundMode is one of the constants below.
type PaymentRefundMode = string

// Refund modes of a provider (PaymentProviderStatus.RefundMode). Added 2026-12-02 (additive).
const (
	PaymentRefundModeAPI    PaymentRefundMode = "api"    // Refund sends the refund through the provider
	PaymentRefundModeManual PaymentRefundMode = "manual" // refunds are made in the provider's merchant panel and recorded in Owletly
)

// Event types published by payments (payloads: PaymentEvent, DisputeEvent, SettlementEvent, ProviderEvent below
// and kb/architecture/modules/payments.md §6). books posts captures and settlements from these (ADR-0021 §9);
// checkout/sales/shield move orders on them. Payloads carry ids, purpose, ref, amounts and currency — never PII.
const (
	EventPaymentCreated     = "payments.payment.created"
	EventPaymentCaptured    = "payments.payment.captured"
	EventPaymentFailed      = "payments.payment.failed"
	EventPaymentExpired     = "payments.payment.expired"
	EventPaymentCancelled   = "payments.payment.cancelled"
	EventPaymentRefunded    = "payments.payment.refunded" // full or partial (payload carries the refund)
	EventDisputeOpened      = "payments.dispute.opened"
	EventDisputeClosed      = "payments.dispute.closed"
	EventSettlementRecorded = "payments.settlement.recorded"
	EventProviderConnected  = "payments.provider.connected"
	EventProviderDisconnect = "payments.provider.disconnected"

	// Deprecated: payments publishes EventDisputeOpened; kept as an alias of it.
	EventPaymentDisputed = EventDisputeOpened
	// Deprecated: payments publishes EventPaymentCreated; kept as an alias of it.
	EventPaymentAttemptCreated = EventPaymentCreated
)

// PaymentEvent is the payload of every payments.payment.* event.
type PaymentEvent struct {
	AttemptID      uuid.UUID      `json:"attempt_id"`
	Number         int            `json:"number"` // attempt number for (purpose, ref)
	Purpose        string         `json:"purpose"`
	RefType        string         `json:"ref_type"`
	RefID          uuid.UUID      `json:"ref_id"`
	Provider       string         `json:"provider"`
	Mode           string         `json:"mode"`
	Status         string         `json:"status"`
	Amount         money.Amount   `json:"amount"`
	AmountCaptured money.Amount   `json:"amount_captured"`
	AmountRefunded money.Amount   `json:"amount_refunded"`
	Fee            *money.Amount  `json:"fee,omitempty"`        // provider fee when known
	ApplicationFee money.Amount   `json:"application_fee"`      // always 0: Owletly takes no cut of buyer payments (D-587)
	Net            *money.Amount  `json:"net,omitempty"`        // captured − fee when the fee is known
	Settlement     *Settlement    `json:"settlement,omitempty"` // provider settlement-currency view (FX, D-106)
	Refund         *PaymentRefund `json:"refund,omitempty"`     // payments.payment.refunded only
	FailureCode    string         `json:"failure_code,omitempty"`
	LateCapture    bool           `json:"late_capture,omitempty"` // captured after Owletly had closed the attempt
}

// Settlement is the provider's settlement-currency view of a capture (a foreign-currency capture keeps its
// presentment Amount and records these, ADR-0021 §9).
type Settlement struct {
	Gross        money.Amount `json:"gross"`
	Fee          money.Amount `json:"fee"`
	Net          money.Amount `json:"net"`
	ExchangeRate string       `json:"exchange_rate,omitempty"`
}

// DisputeEvent is the payload of payments.dispute.opened / closed.
type DisputeEvent struct {
	DisputeID uuid.UUID    `json:"dispute_id"`
	AttemptID uuid.UUID    `json:"attempt_id"`
	Purpose   string       `json:"purpose"`
	RefType   string       `json:"ref_type"`
	RefID     uuid.UUID    `json:"ref_id"`
	Provider  string       `json:"provider"`
	Status    string       `json:"status"`  // open | won | lost | closed
	Outcome   string       `json:"outcome"` // "" while open; won | lost | closed
	Reason    string       `json:"reason,omitempty"`
	Amount    money.Amount `json:"amount"`
}

// SettlementEvent is the payload of payments.settlement.recorded (one payout with its fees).
type SettlementEvent struct {
	SettlementID         uuid.UUID    `json:"settlement_id"`
	Provider             string       `json:"provider"`
	ProviderSettlementID string       `json:"provider_settlement_id"`
	Status               string       `json:"status"`
	Gross                money.Amount `json:"gross"`
	Fees                 money.Amount `json:"fees"`
	Net                  money.Amount `json:"net"`
	ArrivalDate          *time.Time   `json:"arrival_date,omitempty"`
	Lines                int          `json:"lines"`
}

// ProviderEvent is the payload of payments.provider.connected / disconnected.
type ProviderEvent struct {
	Provider          string `json:"provider"`
	Mode              string `json:"mode"`
	Status            string `json:"status"`
	ExternalAccountID string `json:"external_account_id,omitempty"` // e.g. Stripe acct_… (not a secret)
	Reason            string `json:"reason,omitempty"`
}

// PaymentProviderStatus is one provider as a tenant sees it. A provider can take payments only when
// Available && Enabled && Ready.
type PaymentProviderStatus struct {
	Name      PaymentProviderName `json:"name"`                          // payment-kind adapter: "bkash", "nagad", "stripe", "sslcommerz"
	Available bool                `json:"available"`                     // offered by the tenant's country pack (and not withheld by an operator override)
	Enabled   bool                `json:"enabled"`                       // enabled for the tenant and not killed
	Ready     bool                `json:"ready"`                         // credentials present / connected account can take charges
	Default   bool                `json:"default"`                       // the pack's default provider (used when PaymentRequest.Provider is "")
	Mode      PaymentMode         `json:"mode"`                          // PaymentModeSimulator | PaymentModeTest | PaymentModeLive
	Methods   []string            `json:"methods" ts:"CheckoutMethod[]"` // checkout methods it serves (countrypack.MethodCard, MethodBkash, MethodNagad)
	Reason    string              `json:"reason,omitempty" ts:"'credentials_missing' | 'disabled_for_tenant' | 'disconnected' | 'live_mode_gated' | 'not_in_country_pack' | 'onboarding_incomplete' | 'platform_not_configured' | 'provider_killed'"`
	// RefundMode is how refunds of this provider's payments are made: PaymentRefundModeAPI or
	// PaymentRefundModeManual (Nagad: in the merchant panel, then recorded in Owletly). Added 2026-12-02 (additive).
	RefundMode PaymentRefundMode `json:"refund_mode" ts:"?"`
}

// PaymentCustomer is the payer as known to the merchant (optional fields; passed to the hosted page).
type PaymentCustomer struct {
	Name  string `json:"name,omitempty"`
	Phone string `json:"phone,omitempty"` // E.164
	Email string `json:"email,omitempty"`
}

// PaymentRequest asks payments for a new attempt.
type PaymentRequest struct {
	Purpose     string          `json:"purpose"`  // PaymentPurposeOrderPrepayment | PaymentPurposeAdvanceFee
	RefType     string          `json:"ref_type"` // what is paid for, "<module>.<entity>": "sales.order"
	RefID       uuid.UUID       `json:"ref_id"`
	Amount      money.Amount    `json:"amount"` // > 0, in a currency the provider supports
	Description string          `json:"description,omitempty"`
	Customer    PaymentCustomer `json:"customer"`
	ReturnURL   string          `json:"return_url"` // where the shopper lands after paying (informational only)
	CancelURL   string          `json:"cancel_url"` // where the shopper lands after giving up
	// Provider is optional: "" = the tenant's country-pack default. A provider the pack does not offer →
	// ErrProviderUnavailable; one that is off or killed → ErrProviderDisabled.
	Provider string `json:"provider,omitempty"`
	// IdempotencyKey is required: the same key with the same request returns the same attempt (also across
	// retries after a timeout); the same key with a different request → 422 idempotency_key_reused.
	IdempotencyKey string `json:"idempotency_key"`
}

// PaymentNextAction tells the caller what the shopper must do next.
type PaymentNextAction struct {
	Type PaymentNextType `json:"type"`          // PaymentNextRedirect | PaymentNextNone
	URL  string          `json:"url,omitempty"` // provider-hosted page (or the simulator's TEST page)
}

// PaymentAttempt is one try at collecting a payment.
type PaymentAttempt struct {
	ID             uuid.UUID         `json:"id"`
	Status         string            `json:"status"`
	Provider       string            `json:"provider"`
	Mode           string            `json:"mode"`
	Purpose        string            `json:"purpose"`
	RefType        string            `json:"ref_type"`
	RefID          uuid.UUID         `json:"ref_id"`
	Amount         money.Amount      `json:"amount"`
	AmountRefunded money.Amount      `json:"amount_refunded"`
	NextAction     PaymentNextAction `json:"next_action"`
	FailureCode    string            `json:"failure_code,omitempty"`
	CreatedAt      time.Time         `json:"created_at"`
	ExpiresAt      *time.Time        `json:"expires_at,omitempty"`
	CapturedAt     *time.Time        `json:"captured_at,omitempty"`
	// Added by payments 2026-12-01 (additive).
	Number         int           `json:"number"` // attempt number for (purpose, ref): 1, 2, …
	AmountCaptured money.Amount  `json:"amount_captured"`
	Fee            *money.Amount `json:"fee,omitempty"`
	Net            *money.Amount `json:"net,omitempty"`
	FailureMessage string        `json:"failure_message,omitempty"`
	UpdatedAt      time.Time     `json:"updated_at"`
}

// PaymentRefund is a refund of (part of) a captured attempt.
type PaymentRefund struct {
	ID        uuid.UUID    `json:"id"`
	AttemptID uuid.UUID    `json:"attempt_id"`
	Amount    money.Amount `json:"amount"`
	Status    string       `json:"status"` // PaymentRefundPending | PaymentRefundSucceeded | PaymentRefundFailed
	Reason    string       `json:"reason"`
	CreatedAt time.Time    `json:"created_at"`
	// Origin says how the refund is made (PaymentRefundOrigin*): a PENDING manual refund waits for the merchant to
	// refund in the provider's panel and confirm it in Owletly. ExternalRef is the provider's reference of a confirmed
	// manual refund (e.g. the Nagad transaction id). Added 2026-12-02 (additive).
	Origin      string `json:"origin,omitempty"`
	ExternalRef string `json:"external_ref,omitempty"`
	// FailureCode says why a failed refund failed (the provider's or payments' code, e.g. refund_failed;
	// manual_refund_cancelled when the merchant withdrew a manual refund). Added 2026-12-12 (additive, BUG-0503).
	FailureCode string `json:"failure_code,omitempty"`
}

// Typed errors (match with errors.Is).
var (
	// ErrProviderUnavailable: the tenant's country pack does not offer the provider (422).
	ErrProviderUnavailable = apperr.Unprocessable("provider_unavailable", "this payment provider is not offered in the workspace's country")
	// ErrProviderDisabled: the provider is not enabled for the tenant or its kill switch is engaged (503, ADR-0021 §10).
	ErrProviderDisabled = apperr.Unavailable("provider_disabled", "this payment provider is currently disabled")
	// ErrProviderNotReady: credentials missing or onboarding incomplete (422).
	ErrProviderNotReady = apperr.Unprocessable("provider_not_ready", "this payment provider is not set up yet")
	// ErrAmountMismatch: the amount or currency disagrees with the referenced document or the provider record (422).
	ErrAmountMismatch = apperr.Unprocessable("amount_mismatch", "the amount does not match")
	// ErrCurrencyUnsupported: the provider cannot take payments in the requested currency (422).
	ErrCurrencyUnsupported = apperr.Unprocessable("currency_unsupported", "the payment provider does not support this currency")
	// ErrPaymentNotRefundable: the attempt holds no captured money (422).
	ErrPaymentNotRefundable = apperr.Unprocessable("payment_not_refundable", "only captured payments can be refunded")
	// ErrRefundExceedsCaptured: the refund is larger than what remains refundable (422).
	ErrRefundExceedsCaptured = apperr.Unprocessable("refund_exceeds_captured", "the refund exceeds the refundable amount")
	// ErrRefundInProgress: another refund of the attempt is still pending (409).
	ErrRefundInProgress = apperr.Conflict("refund_in_progress", "another refund of this payment is in progress")
	// ErrPaymentAttemptNotFound: no such attempt for the tenant (404).
	ErrPaymentAttemptNotFound = apperr.NotFound("payment attempt", nil)
	// ErrPaymentIdempotencyReused: the idempotency key was used with a different request (422). Added 2026-12-01.
	ErrPaymentIdempotencyReused = apperr.Unprocessable("idempotency_key_reused", "this idempotency key was used for a different payment request")
	// ErrPaymentRefundsDisabled: refunds are switched off (flag payments.refunds) (503). Added 2026-12-01.
	ErrPaymentRefundsDisabled = apperr.Unavailable("refunds_disabled", "refunds are temporarily disabled")
	// ErrPaymentNotCancellable: the attempt is captured or already final (409). Added 2026-12-01.
	ErrPaymentNotCancellable = apperr.Conflict("payment_not_cancellable", "only open payment attempts can be cancelled")
)

// Payments is provided by payments.
type Payments interface {
	// ListProviders returns every provider payments knows, with availability (country pack), enablement,
	// readiness and mode for the tenant; the pack default first.
	ListProviders(ctx context.Context, tenantID uuid.UUID) ([]PaymentProviderStatus, error)
	// CreatePayment opens an attempt and returns what the shopper must do next (usually a redirect to the
	// provider-hosted page). Idempotent by IdempotencyKey.
	CreatePayment(ctx context.Context, tenantID uuid.UUID, in PaymentRequest) (PaymentAttempt, error)
	// GetAttempt returns an attempt's current state (ErrPaymentAttemptNotFound when unknown).
	GetAttempt(ctx context.Context, tenantID, attemptID uuid.UUID) (PaymentAttempt, error)
	// Refund refunds amount (≤ captured − refunded) of a captured attempt through its provider. It is not
	// idempotent by itself: payments allows one pending refund per attempt (ErrRefundInProgress), so callers
	// retry after a timeout only once GetAttempt shows the refund did not happen. For a provider without a refund
	// API (RefundMode manual: Nagad) it records a PENDING refund with Origin manual instead of calling the provider:
	// the merchant refunds in the provider's panel and confirms it in Owletly; payments.payment.refunded follows the
	// confirmation (since 2026-12-02).
	Refund(ctx context.Context, tenantID, attemptID uuid.UUID, amount money.Amount, reason string) (PaymentRefund, error)
	// GetRefund returns a refund's current state (not found: apperr not_found). A refund Refund answered as pending
	// is settled later — by payments' reconcile job (sent again, or polled at the provider), or by the merchant for a
	// manual refund; only a success is published (payments.payment.refunded), so a caller that must react to a
	// failure, or to a refund handed to the merchant, reads it here. Added 2026-12-12 for shield (BUG-0503).
	GetRefund(ctx context.Context, tenantID, refundID uuid.UUID) (PaymentRefund, error)

	// AttemptsFor lists the attempts for one referenced document (e.g. "sales.order", orderID), newest first
	// (sales refunds, checkout status pages). Added by payments 2026-12-01.
	AttemptsFor(ctx context.Context, tenantID uuid.UUID, refType string, refID uuid.UUID) ([]PaymentAttempt, error)
	// CancelAttempt closes an open attempt (the shopper switched to cash on delivery, the order was cancelled):
	// the attempt becomes cancelled, then the hosted session is expired at the provider where it supports that.
	// An attempt whose money was captured (before or during the call) is returned in its paid status together
	// with ErrPaymentNotCancellable (409); a closed attempt is returned unchanged. Added 2026-12-01.
	CancelAttempt(ctx context.Context, tenantID, attemptID uuid.UUID, reason string) (PaymentAttempt, error)
}
