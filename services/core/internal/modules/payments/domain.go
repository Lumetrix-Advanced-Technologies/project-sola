package payments

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Permissions.
const (
	PermRead   = "payments.read"   // viewer and up
	PermManage = "payments.manage" // providers, settings, payment links, cancel
	PermRefund = "payments.refund" // refunds (money leaves the merchant's account)
)

// Flags.
const (
	FlagProviderPrefix = "payments.provider." // + <name> + ".enabled": per-provider kill switch (ADR-0021 §10)
	FlagRefunds        = "payments.refunds"
	FlagLiveMode       = "payments.live_mode"
	// FlagBDCardContingency is the operator switch of the Bangladesh card contingency (D-585 / D-586, founders
	// 2026-12-03): while on (globally or for one workspace), Bangladeshi workspaces are offered SSLCommerz on the
	// merchant's own store (card method, countrypack.Pack.WithCheckoutContingency). Default OFF: nothing changes for
	// anyone until an operator switches it on. Live use stays gated on counsel (payments.live_mode).
	FlagBDCardContingency = "payments.bd_card_contingency"
)

func providerFlag(name string) string { return FlagProviderPrefix + name + ".enabled" }

// Actions.
const (
	ActionReconcile       = "payments.reconcile_provider"
	ActionReplayWebhook   = "payments.replay_webhook"
	ActionExpireAttempts  = "payments.expire_attempts"
	ActionSyncConnect     = "payments.sync_connect_account"
	ActionSyncSettlements = "payments.sync_settlements"
	// payments.seal_credentials is a JOB only (JobSealCredentials): the ops action of that name sealed the platform Stripe
	// keys into the global layer and went with D-1676 / CRED-2 (no platform secret is stored any more).
	// ActionSetProviderOverride / ActionClearProviderOverride: an operator's per-workspace override of the country
	// pack's payment providers, within what the pack offers (ADR-0021 §3, BUG-0481; override.go). Added 2026-12-18.
	ActionSetProviderOverride   = "payments.set_provider_override"
	ActionClearProviderOverride = "payments.clear_provider_override"
	// ActionResolveReview closes an attempt held for review (failure_code amount_mismatch) once an operator has settled
	// the other amount with the merchant (resolveReview, review.go; BUG-1006 review). Added 2026-12-19.
	ActionResolveReview = "payments.resolve_review"
)

// Jobs.
const (
	JobExpire          = "payments.expire_attempts"
	JobReconcile       = "payments.reconcile_pending"
	JobSettlements     = "payments.sync_settlements"
	JobConnectRefresh  = "payments.refresh_connect"
	JobProcessWebhook  = "payments.process_webhook"
	JobSealCredentials = "payments.seal_credentials"
)

// PaymentStatus is one of the constants below.
type PaymentStatus = string

// Attempt statuses (contracts.Payment*).
const (
	stCreated           PaymentStatus = contracts.PaymentCreated
	stRequiresAction    PaymentStatus = contracts.PaymentRequiresAction
	stAuthorised        PaymentStatus = contracts.PaymentAuthorised
	stCaptured          PaymentStatus = contracts.PaymentCaptured
	stPartiallyRefunded PaymentStatus = contracts.PaymentPartiallyRefunded
	stRefunded          PaymentStatus = contracts.PaymentRefunded
	stDisputed          PaymentStatus = contracts.PaymentDisputed
	stFailed            PaymentStatus = contracts.PaymentFailed
	stExpired           PaymentStatus = contracts.PaymentExpired
	stVoided            PaymentStatus = contracts.PaymentVoided
	stCancelled         PaymentStatus = contracts.PaymentCancelled
)

// failureAmountMismatch is the failure_code of an open attempt held for review because the provider's record of it says
// money was taken for another amount or currency, or without its amount (holdForReview, BUG-1006: the expire and
// reconcile jobs skip it). The attempt stays open until a record that agrees ends the hold, the provider refunds the
// money in full or no longer reports it taken, or an operator closes it (payments.resolve_review). A closed attempt
// keeps the code when the review closed it (failed: refunded in full, or closed by the operator).
const failureAmountMismatch = "amount_mismatch"

// ProviderAccountStatus is one of the provider account statuses below.
type ProviderAccountStatus = string

// Provider account statuses.
const (
	acctPending    ProviderAccountStatus = "pending"
	acctActive     ProviderAccountStatus = "active"
	acctRestricted ProviderAccountStatus = "restricted"
	acctDisabled   ProviderAccountStatus = "disabled"
)

// Reasons (contracts.PaymentReason*).
const (
	reasonNotInPack    = contracts.PaymentReasonNotInPack
	reasonDisabled     = contracts.PaymentReasonDisabled
	reasonKilled       = contracts.PaymentReasonKilled
	reasonCredsMissing = contracts.PaymentReasonCredentialsMissing
	reasonOnboarding   = contracts.PaymentReasonOnboardingIncomplete
	reasonLiveGated    = contracts.PaymentReasonLiveGated
	reasonPlatformMiss = "platform_not_configured" // the team's platform Stripe account has no keys yet
	reasonDisconnected = "disconnected"
	reasonContingency  = contracts.PaymentReasonContingencyOff   // a gated provider while its contingency switch is off
	reasonOverride     = contracts.PaymentReasonOperatorOverride // offered by the pack, withheld by an operator override (BUG-0481)
	// reasonReconnect: the Stripe connected account is not the merchant's own full Stripe account (a legacy Express
	// test account, whose losses the platform would carry): Owletly never charges on it; connecting again creates the
	// merchant's own account (D-587, BUG-0565). Added 2026-12-03.
	reasonReconnect = "reconnect_required"
)

// errNotMerchantOwned is the last_error of a connected account Owletly refuses to charge on (reasonReconnect).
const errNotMerchantOwned = "account_not_merchant_owned"

var (
	errProviderUnavailable = contracts.ErrProviderUnavailable
	errProviderDisabled    = contracts.ErrProviderDisabled
	errProviderNotReady    = contracts.ErrProviderNotReady
)

func paidStatus(s string) bool { return contracts.PaymentStatusPaid(s) }
func openStatus(s string) bool { return contracts.PaymentStatusOpen(s) }

// Attempt is one payment attempt (the API view; the merchant's console and ops read it).
type Attempt struct {
	ID                uuid.UUID                   `json:"id"`
	Number            int                         `json:"number"`
	Purpose           string                      `json:"purpose"`
	RefType           string                      `json:"ref_type"`
	RefID             uuid.UUID                   `json:"ref_id"`
	Provider          string                      `json:"provider"`
	Mode              string                      `json:"mode"`
	ProviderRef       string                      `json:"provider_ref,omitempty"`
	ProviderPaymentID string                      `json:"provider_payment_id,omitempty"`
	ProviderChargeID  string                      `json:"provider_charge_id,omitempty"`
	Status            string                      `json:"status"`
	Amount            money.Amount                `json:"amount"`
	AmountCaptured    money.Amount                `json:"amount_captured"`
	AmountRefunded    money.Amount                `json:"amount_refunded"`
	AmountDisputeLost money.Amount                `json:"amount_dispute_lost"`
	AmountRefundable  money.Amount                `json:"amount_refundable"`
	Fee               *money.Amount               `json:"fee,omitempty"`
	ApplicationFee    money.Amount                `json:"application_fee"` // always 0 (D-587: no cut of buyer payments); kept for compatibility
	Net               *money.Amount               `json:"net,omitempty"`
	Settlement        *contracts.Settlement       `json:"settlement,omitempty"`
	NextAction        contracts.PaymentNextAction `json:"next_action"`
	PaymentMethod     *payment.PaymentMethod      `json:"payment_method,omitempty"`
	Description       string                      `json:"description"`
	ReturnURL         string                      `json:"return_url"`
	CancelURL         string                      `json:"cancel_url,omitempty"`
	FailureCode       string                      `json:"failure_code,omitempty"`
	FailureMessage    string                      `json:"failure_message,omitempty"`
	ExpiresAt         *time.Time                  `json:"expires_at,omitempty"`
	AuthorisedAt      *time.Time                  `json:"authorised_at,omitempty"`
	CapturedAt        *time.Time                  `json:"captured_at,omitempty"`
	FinishedAt        *time.Time                  `json:"finished_at,omitempty"`
	LastSyncedAt      *time.Time                  `json:"last_synced_at,omitempty"`
	LateCapture       bool                        `json:"late_capture"`
	CreatedBy         string                      `json:"created_by,omitempty"`
	CreatedAt         time.Time                   `json:"created_at"`
	UpdatedAt         time.Time                   `json:"updated_at"`
	Version           int                         `json:"version"`

	idemKey         string
	requestHash     string
	providerIdemKey string
	syncFailures    int
	// providerAPI is the provider API the attempt was created on (bKash: payment.BkashAPIV1 | BkashAPIV2; "" = the
	// provider's only or default API). Owners build its client with it, never with today's setting (BUG-0501 review).
	providerAPI string
}

func (a *Attempt) recompute() {
	cur := a.Amount.Currency
	a.AmountRefundable = money.New(max(0, a.AmountCaptured.Minor-a.AmountRefunded.Minor-a.AmountDisputeLost.Minor), cur)
	if a.Fee != nil && a.AmountCaptured.Minor > 0 && a.Fee.Currency == cur {
		n := money.New(a.AmountCaptured.Minor-a.Fee.Minor, cur)
		a.Net = &n
	}
}

// toContract renders the port DTO.
func (a Attempt) toContract() contracts.PaymentAttempt {
	return contracts.PaymentAttempt{ID: a.ID, Status: a.Status, Provider: a.Provider, Mode: a.Mode, Purpose: a.Purpose,
		RefType: a.RefType, RefID: a.RefID, Amount: a.Amount, AmountRefunded: a.AmountRefunded, NextAction: a.NextAction,
		FailureCode: a.FailureCode, CreatedAt: a.CreatedAt, ExpiresAt: a.ExpiresAt, CapturedAt: a.CapturedAt,
		Number: a.Number, AmountCaptured: a.AmountCaptured, Fee: a.Fee, Net: a.Net, FailureMessage: a.FailureMessage,
		UpdatedAt: a.UpdatedAt}
}

// event renders the event payload (no PII: ids, purpose, ref, amounts, currency).
func (a Attempt) event() contracts.PaymentEvent {
	return contracts.PaymentEvent{AttemptID: a.ID, Number: a.Number, Purpose: a.Purpose, RefType: a.RefType, RefID: a.RefID,
		Provider: a.Provider, Mode: a.Mode, Status: a.Status, Amount: a.Amount, AmountCaptured: a.AmountCaptured,
		AmountRefunded: a.AmountRefunded, Fee: a.Fee, ApplicationFee: a.ApplicationFee, Net: a.Net, Settlement: a.Settlement,
		FailureCode: a.FailureCode, LateCapture: a.LateCapture}
}

// Refund is a refund of (part of) a captured attempt.
type Refund struct {
	ID               uuid.UUID                     `json:"id"`
	AttemptID        uuid.UUID                     `json:"attempt_id"`
	Seq              int                           `json:"seq"`
	ProviderRefundID string                        `json:"provider_refund_id,omitempty"`
	ExternalRef      string                        `json:"external_ref,omitempty"` // manual only: the provider's reference (externalRef, BUG-0539)
	Amount           money.Amount                  `json:"amount"`
	Status           contracts.RefundStatus        `json:"status"`
	Origin           contracts.PaymentRefundOrigin `json:"origin"` // owletly | provider (made in the provider's dashboard) | manual (no refund API)
	Reason           string                        `json:"reason"`
	FailureCode      string                        `json:"failure_code,omitempty"`
	RequestedBy      string                        `json:"requested_by,omitempty"`
	CreatedAt        time.Time                     `json:"created_at"`
	UpdatedAt        time.Time                     `json:"updated_at"`
	CompletedAt      *time.Time                    `json:"completed_at,omitempty"`
}

// Refund origins (contracts.PaymentRefundOrigin*).
const (
	originOwletly  = contracts.PaymentRefundOriginOwletly
	originProvider = contracts.PaymentRefundOriginProvider
	originManual   = contracts.PaymentRefundOriginManual
)

func (r Refund) toContract() contracts.PaymentRefund {
	c := contracts.PaymentRefund{ID: r.ID, AttemptID: r.AttemptID, Amount: r.Amount, Status: r.Status, Reason: r.Reason, CreatedAt: r.CreatedAt,
		Origin: r.Origin, FailureCode: r.FailureCode, ExternalRef: r.externalRef()}
	return c
}

// externalRef is the provider's reference of a confirmed manual refund, as the SDK documents it (external_ref) and
// payments.payment.refunded carries it: the refund's ProviderRefundID when its origin is manual, else "". Never stored
// apart: scanRefund fills Refund.ExternalRef from it, and toContract derives it from the current ProviderRefundID
// (finishRefund has just set it); provider_refund_id stays in the API for compatibility (BUG-0539).
func (r Refund) externalRef() string {
	if r.Origin == originManual {
		return r.ProviderRefundID
	}
	return ""
}

// refundModeOf is how a provider's payments are refunded (contracts.PaymentRefundMode*).
func refundModeOf(caps payment.Capabilities) string {
	if caps.ManualRefunds {
		return contracts.PaymentRefundModeManual
	}
	return contracts.PaymentRefundModeAPI
}

// Dispute is a chargeback on a captured attempt.
type Dispute struct {
	ID                uuid.UUID                     `json:"id"`
	AttemptID         uuid.UUID                     `json:"attempt_id"`
	Provider          contracts.PaymentProviderName `json:"provider"`
	ProviderDisputeID string                        `json:"provider_dispute_id"`
	Status            string                        `json:"status" ts:"DisputeStatus"` // open | won | lost | closed
	ProviderStatus    string                        `json:"provider_status"`
	Reason            string                        `json:"reason"`
	Amount            money.Amount                  `json:"amount"`
	OpenedAt          time.Time                     `json:"opened_at"`
	ClosedAt          *time.Time                    `json:"closed_at,omitempty"`
	UpdatedAt         time.Time                     `json:"updated_at"`
}

// Settlement is a payout with its fees.
type Settlement struct {
	ID                   uuid.UUID                     `json:"id"`
	Provider             contracts.PaymentProviderName `json:"provider"`
	ProviderSettlementID string                        `json:"provider_settlement_id"`
	Status               string                        `json:"status"`
	Gross                money.Amount                  `json:"gross"`
	Fees                 money.Amount                  `json:"fees"`
	Net                  money.Amount                  `json:"net"`
	ArrivalDate          *time.Time                    `json:"arrival_date,omitempty"`
	ProviderCreatedAt    *time.Time                    `json:"provider_created_at,omitempty"`
	LineCount            int                           `json:"line_count"`
	RecordedAt           time.Time                     `json:"recorded_at"`
	Lines                []SettlementLine              `json:"lines,omitempty"`
}

// SettlementLine is one balance movement of a payout.
type SettlementLine struct {
	LineNo     int              `json:"line_no"`
	Type       payment.LineType `json:"type"`
	AttemptID  *uuid.UUID       `json:"attempt_id,omitempty"`
	PaymentRef string           `json:"payment_ref,omitempty"`
	SourceRef  string           `json:"source_ref,omitempty"`
	Gross      money.Amount     `json:"gross"`
	Fee        money.Amount     `json:"fee"`
	Net        money.Amount     `json:"net"`
}

// WebhookEvent is a received provider webhook (digest only; never the raw body).
type WebhookEvent struct {
	ID            uuid.UUID  `json:"id"`
	Provider      string     `json:"provider"`
	EventID       string     `json:"event_id"`
	Type          string     `json:"type"`
	ProviderType  string     `json:"provider_type"`
	Verified      bool       `json:"verified"`
	Account       string     `json:"account,omitempty"`
	ObjectRef     string     `json:"object_ref,omitempty"`
	AttemptID     *uuid.UUID `json:"attempt_id,omitempty"`
	PayloadDigest string     `json:"payload_digest"`
	Status        string     `json:"status" ts:"WebhookStatus"`
	Error         string     `json:"error,omitempty"`
	ProcessCount  int        `json:"process_count"`
	ReceivedAt    time.Time  `json:"received_at"`
	ProcessedAt   *time.Time `json:"processed_at,omitempty"`
}

// ProviderAccount is the merchant's account on one rail.
type ProviderAccount struct {
	ID                uuid.UUID                     `json:"id"`
	Provider          contracts.PaymentProviderName `json:"provider"`
	Mode              contracts.PaymentMode         `json:"mode"`
	Status            ProviderAccountStatus         `json:"status"`
	ExternalAccountID string                        `json:"external_account_id,omitempty"`
	ChargesEnabled    bool                          `json:"charges_enabled"`
	PayoutsEnabled    bool                          `json:"payouts_enabled"`
	DetailsSubmitted  bool                          `json:"details_submitted"`
	Capabilities      json.RawMessage               `json:"capabilities" ts:"Partial<ProviderCapabilities>"`
	Requirements      []string                      `json:"requirements"`
	Country           string                        `json:"country,omitempty"`
	DefaultCurrency   string                        `json:"default_currency,omitempty"`
	ConnectedAt       *time.Time                    `json:"connected_at,omitempty"`
	DisconnectedAt    *time.Time                    `json:"disconnected_at,omitempty"`
	LastSyncedAt      *time.Time                    `json:"last_synced_at,omitempty"`
	LastError         string                        `json:"last_error,omitempty"`
	CreatedAt         time.Time                     `json:"created_at"`
	UpdatedAt         time.Time                     `json:"updated_at"`
	Version           int                           `json:"version"`
}

// ProviderView is one provider as the merchant sees it: pack availability, enablement, readiness, mode badge.
type ProviderView struct {
	contracts.PaymentProviderStatus
	Killed bool `json:"killed"`
	// Contingency: a provider of the country pack's dormant contingency (Bangladesh: sslcommerz), offered only while
	// the operator switch payments.bd_card_contingency is on. Added 2026-12-03.
	Contingency  bool                  `json:"contingency" ts:"?"`
	Capabilities *payment.Capabilities `json:"capabilities,omitempty"`
	Account      *ProviderAccount      `json:"account,omitempty"`
	Test         bool                  `json:"test"` // simulator or test mode: no real money moves
	// Relationship says who the shopper pays and who holds the account (D-587). Added 2026-12-03.
	Relationship Relationship `json:"relationship" ts:"?"`
}

// Relationship is the merchant-facing statement of Owletly's role on a rail (founders' rule D-587, 2026-12-03): the
// business owner holds its own provider account under its own agreement with the provider, is the seller and
// merchant of record, and receives every shopper's payment directly; Owletly provides the software only and takes no
// cut. The console shows Notice as is.
type Relationship struct {
	AccountHolder   string `json:"account_holder" ts:"'merchant'"` // always "merchant": the business owner's own account
	Seller          string `json:"seller" ts:"'merchant'"`         // always "merchant": shoppers buy from, and pay, the business owner
	OwletlyTakesCut bool   `json:"owletly_takes_cut" ts:"false"`   // always false (no application fee, no split, no commission)
	// Dashboard is where the merchant manages payments, refunds and disputes: "stripe_full" (its own full Stripe
	// Dashboard), or "provider_panel" (the provider's merchant panel: bKash, Nagad, SSLCommerz).
	Dashboard    string `json:"dashboard" ts:"'provider_panel' | 'stripe_full'"`
	DashboardURL string `json:"dashboard_url,omitempty"`
	Notice       string `json:"notice"`
}

// StripeDashboardURL is where a merchant signs in to its own Stripe account.
const StripeDashboardURL = "https://dashboard.stripe.com/"

// relationshipOf is the merchant-facing relationship of one rail.
func relationshipOf(provider string) Relationship {
	r := Relationship{AccountHolder: "merchant", Seller: "merchant", Dashboard: "provider_panel"}
	switch provider {
	case countrypack.ProviderStripe:
		r.Dashboard, r.DashboardURL = "stripe_full", StripeDashboardURL
		r.Notice = "You hold your own full Stripe account and you are the seller: shoppers pay your business directly, the money " +
			"goes to your Stripe balance and bank account, and you handle refunds and disputes in your own Stripe Dashboard. " +
			"Stripe's fees are yours; Owletly provides the software only and takes no cut."
	case countrypack.ProviderBkash:
		r.Notice = "Shoppers pay your own bKash merchant account and you are the seller. Owletly provides the software only and takes no cut."
	case countrypack.ProviderNagad:
		r.Notice = "Shoppers pay your own Nagad merchant account and you are the seller. Owletly provides the software only and takes no cut."
	case countrypack.ProviderSSLCommerz:
		r.Notice = "Shoppers pay your own SSLCommerz store, which settles to your bank account under your own agreement with " +
			"SSLCommerz, and you are the seller. Owletly provides the software only and takes no cut."
	default:
		r.Notice = "Shoppers pay your own provider account and you are the seller. Owletly provides the software only and takes no cut."
	}
	return r
}
