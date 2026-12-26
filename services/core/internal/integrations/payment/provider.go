// Package payment is the payment-provider integration kind (contract §8, ADR-0021): one port, Provider, for
// wallets and cards, used by both money flows:
//
//   - Flow B (module payments): a shopper pays the MERCHANT through the merchant's own account (bKash merchant
//     account in Bangladesh; Stripe Connect connected account elsewhere). The merchant is the merchant of
//     record; Owletly never holds the money.
//   - Flow A (module billing): a merchant pays Owletly its subscription through the team's platform accounts
//     (bKash pay link per cycle in Bangladesh; Stripe Billing elsewhere).
//
// Owned by module payments (billing is the second consumer). Consumers must not edit; request changes from the
// owner. Rails follow the tenant's country pack (internal/platform/countrypack); callers ask the pack for a
// provider name and degrade on Capabilities, never branch on provider names.
//
// Adapters (registered in init(), resolved by integrations.Hub.Payment):
//
//   - simulator: the default in dev and test (OWLETLY_INTEGRATIONS_MODE=simulator; every name resolves to it). The
//     hosted page is the checkout app's clearly-labelled TEST page; outcomes are chosen there (Complete) and
//     delivered as signed webhooks to POST /hooks/<owner>/simulator.
//   - bkash: tokenized checkout, wrapping the wallet kind's client (no HTTP code is duplicated). Callbacks are
//     unsigned: ParseWebhook returns a hint and the owner pulls (Capture = bKash execute, Retrieve = query; D-057).
//     The credential api_version picks bKash's API: v1.2.0-beta (default) or v2 (Auth & Capture, Void, Refund Status;
//     BUG-0501, not yet run against bKash's sandbox). bKash's IPN (AWS SNS, signed) is verified when ipn_topic_arn is
//     set, and still pulled.
//   - stripe: raw HTTPS against Stripe's API (form encoding, Bearer secret key, Idempotency-Key, Stripe-Account
//     for Connect direct charges, pinned Stripe-Version), hosted Checkout only (SAQ A: Owletly never sees card data),
//     Stripe-Signature webhook verification before anything is parsed.
//   - nagad: Nagad check-out wrapping the wallet kind's client; unsigned callbacks, pull-to-verify, manual refunds.
//   - sslcommerz: the Bangladesh CARD CONTINGENCY (D-585 / D-586, dormant until the operator switch
//     payments.bd_card_contingency is on): raw HTTPS form calls on the merchant's own SSLCommerz store, hosted page
//     only, IPN verify_sign checked as a filter but always pulled (query by tran_id + Order Validation API), refunds
//     pending until RefundStatus (RefundQuerier) reports them done.
//
// Rules every caller follows (security.md §4, ADR-0021):
//
//  1. Never accept a payment on a client redirect: an attempt is paid only after a verified webhook or a
//     server-side pull (Retrieve / Capture) shows it, with amount and currency matching.
//  2. Every mutating call carries an idempotency key "owletly:<tenant>:<purpose>:<ref>:<attempt>[:<op>]"
//     (IdempotencyKey builds one); adapters reject calls without a well-formed key.
//  3. Webhook bodies are verified BEFORE parsing; forged, expired or replayed bodies return 401 errors and change
//     nothing. Event.ID is the provider's event id: persist it under a unique constraint (dedupe).
//  4. Live money is gated: live credentials are refused unless the credential live_enabled is "true" (set only
//     after the ADR-0021 counsel items and the sandbox run for that rail are closed).
//  5. Credentials are never logged: Credentials masks itself in fmt and slog; use Masked for display.
package payment

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Live adapter names.
const (
	NameBkash  = "bkash"
	NameStripe = "stripe"
)

// ProviderMode is one of the constants below.
type ProviderMode = string

// Modes (Provider.Mode).
const (
	ModeSimulator ProviderMode = "simulator"
	ModeTest      ProviderMode = "test" // provider sandbox / test mode
	ModeLive      ProviderMode = "live" // real money (gated)
)

// Purposes: the <purpose> segment of idempotency keys and the owletly_purpose metadata.
const (
	PurposeOrderPrepayment = "order_prepayment" // Flow B: a shopper prepays an order
	PurposeAdvanceFee      = "advance_fee"      // Flow B: advance delivery charge
	PurposeSubscription    = "subscription"     // Flow A: subscription checkout (recurring providers)
	PurposeInvoice         = "invoice"          // Flow A: one billing-cycle invoice paid by link (bKash rail)
	PurposeCustomer        = "customer"         // Flow A: provider-held customer records
	PurposeAccount         = "account"          // Flow B: connected-account onboarding (Stripe Connect)
)

// Owner is one of the constants below.
type Owner = string

// Owners: the module that receives a session's simulator webhooks (POST /hooks/<owner>/simulator) and whose
// id is stored in owletly_owner metadata.
const (
	OwnerPayments Owner = "payments"
	OwnerBilling  Owner = "billing"
)

// Attempt statuses: the ADR-0021 state machine (same strings as contracts.Payment*).
const (
	StatusCreated           = "created"
	StatusRequiresAction    = "requires_action"
	StatusAuthorised        = "authorised"
	StatusCaptured          = "captured"
	StatusPartiallyRefunded = "partially_refunded"
	StatusRefunded          = "refunded"
	StatusDisputed          = "disputed"
	StatusFailed            = "failed"
	StatusExpired           = "expired"
	StatusVoided            = "voided"
)

// Next action types.
const (
	NextActionRedirect = "redirect" // send the payer to URL (provider-hosted page)
	NextActionNone     = "none"
)

// Capture methods.
const (
	CaptureAutomatic = "automatic" // capture on approval (default)
	CaptureManual    = "manual"    // authorise only; Capture later (Capabilities.AuthCapture)
)

// Refund statuses.
const (
	RefundPending   = "pending"
	RefundSucceeded = "succeeded"
	RefundFailed    = "failed"
)

// Subscription statuses (normalised).
const (
	SubscriptionIncomplete = "incomplete" // first payment not completed yet
	SubscriptionTrialing   = "trialing"
	SubscriptionActive     = "active"
	SubscriptionPastDue    = "past_due"
	SubscriptionUnpaid     = "unpaid" // retries exhausted, still open
	SubscriptionCanceled   = "canceled"
)

// Intervals.
const (
	IntervalMonth = "month"
	IntervalYear  = "year"
)

// Metadata keys every adapter writes on provider objects it creates, so webhooks can be routed. They are
// routing HINTS: owners resolve tenants from their own provider-id records and, for Stripe Connect, check
// Event.Account against the tenant's connected account (a merchant can edit metadata on its own objects).
const (
	MetaTenant    = "owletly_tenant"
	MetaOwner     = "owletly_owner"
	MetaPurpose   = "owletly_purpose"
	MetaReference = "owletly_ref"
)

// Capabilities let callers degrade instead of branching on provider names.
type Capabilities struct {
	AuthCapture     bool `json:"auth_capture"`     // separate authorise and capture (CaptureManual, partial capture)
	ConfirmRequired bool `json:"confirm_required"` // the server must call Capture after the payer approves (bKash execute)
	Void            bool `json:"void"`             // cancel an authorisation or open session
	Recurring       bool `json:"recurring"`        // customers + subscription checkout + portal (Flow A)
	ThreeDS         bool `json:"three_ds"`         // 3-D Secure handled on the hosted page
	RefundPartial   bool `json:"refund_partial"`
	// ManualRefunds: the provider has no refund API in this adapter — refunds are made by the merchant in the
	// provider's own merchant panel and recorded in Owletly (payments' manual refund record), never sent through Refund
	// (which answers ErrNotSupported). Nagad (2026-12-02). Zero value = refunds through the API.
	ManualRefunds bool `json:"manual_refunds" ts:"-"`
	// RefundIdempotent: a refund sent again with the same RefundRequest.IdempotencyKey never refunds twice (Stripe's
	// Idempotency-Key, SSLCommerz's refund_trans_id, the simulator's keys), so a refund call whose answer was never
	// recorded (a crash, a failed write) may simply be sent again. Zero value = not idempotent (bKash takes no key and
	// allows up to 10 partial refunds per payment): such a refund goes to a person, who looks in the provider's panel,
	// instead of being sent again (payments and billing, BUG-1002).
	RefundIdempotent bool `json:"refund_idempotent" ts:"-"`
	Settlements      bool `json:"settlements"`        // ListSettlements returns payout reports with fees
	SignedWebhooks   bool `json:"signed_webhooks"`    // false: webhooks are hints, always pull (D-057)
	Connect          bool `json:"connected_accounts"` // implements Accounts (merchant onboarding)
	HostedCheckout   bool `json:"hosted_checkout"`    // NextAction is a provider-hosted page (SAQ A)
	// Methods are the payer methods the provider serves (countrypack.MethodCard, MethodBkash).
	Methods []string `json:"methods" ts:"CheckoutMethod[]"`
	// Currencies the provider accepts (ISO 4217); empty = any.
	Currencies []string `json:"currencies" ts:"null"`
	// Exponents overrides ISO 4217 minor-unit exponents where the provider differs (empty = money.Exponent).
	Exponents map[string]int `json:"exponents,omitempty" ts:"-"`
}

// CapabilitiesOf returns the static capabilities of a registered adapter by name (bkash, nagad, stripe, sslcommerz) without
// building it (no credentials needed): what the live adapter and its simulator stand-in both declare. ok is false
// for an unknown name. Added 2026-12-02 (provider listings show the refund mode without a client).
func CapabilitiesOf(name string) (Capabilities, bool) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case NameBkash:
		return bkashCapabilities(), true
	case NameNagad:
		return nagadCapabilities(), true
	case NameStripe:
		return stripeCapabilities(), true
	case NameSSLCommerz:
		return sslcommerzCapabilities(), true
	}
	return Capabilities{}, false
}

// SupportsCurrency reports whether the provider accepts currency.
func (c Capabilities) SupportsCurrency(currency string) bool {
	cur := strings.ToUpper(strings.TrimSpace(currency))
	return len(cur) == 3 && (len(c.Currencies) == 0 || slices.Contains(c.Currencies, cur))
}

// Exponent is the provider's minor-unit exponent for currency.
func (c Capabilities) Exponent(currency string) int {
	if e, ok := c.Exponents[strings.ToUpper(currency)]; ok {
		return e
	}
	return money.Exponent(currency)
}

// Payer is who pays, as known to the merchant (prefills the hosted page; all optional).
type Payer struct {
	Name  string `json:"name,omitempty"`
	Email string `json:"email,omitempty"`
	Phone string `json:"phone,omitempty"` // E.164
}

// LineItem is one line shown on the hosted page.
type LineItem struct {
	Name       string       `json:"name"`
	Quantity   int64        `json:"quantity"`
	UnitAmount money.Amount `json:"unit_amount"`
}

// PaymentRequest creates a one-off payment (a hosted checkout session).
type PaymentRequest struct {
	IdempotencyKey string       `json:"idempotency_key"` // required (IdempotencyKey)
	TenantID       uuid.UUID    `json:"tenant_id"`       // owletly_tenant metadata; simulator routing
	Owner          string       `json:"owner"`           // OwnerPayments | OwnerBilling
	Purpose        string       `json:"purpose"`         // Purpose*
	Reference      string       `json:"reference"`       // Owletly's id for the attempt, echoed back (client_reference_id)
	Amount         money.Amount `json:"amount"`          // > 0
	Description    string       `json:"description,omitempty"`
	LineItems      []LineItem   `json:"line_items,omitempty"` // optional; must sum to Amount (default: one line)
	Payer          Payer        `json:"payer"`
	CustomerID     string       `json:"customer_id,omitempty"` // provider customer (Flow A), optional
	// ReturnURL is where the payer lands after paying. bKash calls it with ?paymentID=&status= (its only
	// callback); hosted card pages redirect there. CancelURL is where the payer lands after giving up.
	ReturnURL     string `json:"return_url"`
	CancelURL     string `json:"cancel_url,omitempty"`
	CaptureMethod string `json:"capture_method,omitempty"` // CaptureAutomatic (default) | CaptureManual
	// There is deliberately no application-fee field (removed 2026-12-03, D-587): Owletly takes no cut of a buyer's
	// payment, so no adapter can ever send one (Stripe: payment_intent_data[application_fee_amount] is never set).
	ExpiresAt time.Time         `json:"expires_at"` // optional hosted-session expiry (zero = provider default)
	Metadata  map[string]string `json:"metadata,omitempty"`
}

// NextAction tells the caller what the payer must do.
type NextAction struct {
	Type string `json:"type" ts:"'redirect' | 'none'"` // NextActionRedirect | NextActionNone
	URL  string `json:"url,omitempty"`
}

// PaymentMethod is display data of the method used (never a card number: brand, last four, expiry only).
type PaymentMethod struct {
	Type     string `json:"type"`            // card | bkash
	Brand    string `json:"brand,omitempty"` // visa | mastercard | ...
	Last4    string `json:"last4,omitempty"`
	ExpMonth int    `json:"exp_month,omitempty"`
	ExpYear  int    `json:"exp_year,omitempty"`
}

// Attempt is the provider's view of one payment attempt (a hosted session and the payment behind it).
// AmountRefunded counts refunds made through the provider only, like Stripe's charge.amount_refunded: money lost to a
// chargeback is reported by the dispute events (dispute.closed "lost"), never as a refund (BUG-0442).
type Attempt struct {
	Provider string `json:"provider"`
	Mode     string `json:"mode"`
	// ID is the attempt's provider id: Stripe Checkout Session (cs_...), bKash paymentID, simulator simpay_...
	// Pass it back to Retrieve / Capture / Void / Refund.
	ID             string            `json:"id"`
	PaymentID      string            `json:"payment_id,omitempty"` // Stripe PaymentIntent (pi_...); = ID for bKash
	ChargeID       string            `json:"charge_id,omitempty"`  // Stripe charge (ch_...), bKash trxID
	Reference      string            `json:"reference,omitempty"`
	Status         string            `json:"status"`
	Amount         money.Amount      `json:"amount"`               // requested
	AmountCaptured money.Amount      `json:"amount_captured"`      // 0 until captured
	AmountRefunded money.Amount      `json:"amount_refunded"`      // refunds only, never lost disputes (BUG-0442)
	Fee            *money.Amount     `json:"fee,omitempty"`        // provider fee when known
	Settlement     *SettlementInfo   `json:"settlement,omitempty"` // settlement-currency view of the capture (FX)
	NextAction     NextAction        `json:"next_action"`
	PaymentMethod  *PaymentMethod    `json:"payment_method,omitempty"`
	CustomerID     string            `json:"customer_id,omitempty"`
	SubscriptionID string            `json:"subscription_id,omitempty"` // subscription checkout, once completed
	FailureCode    string            `json:"failure_code,omitempty"`
	FailureMessage string            `json:"failure_message,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
	CreatedAt      time.Time         `json:"created_at"`
	ExpiresAt      *time.Time        `json:"expires_at,omitempty"`
	CapturedAt     *time.Time        `json:"captured_at,omitempty"`
	// NothingCharged: the provider says the payment completed with nothing to charge (a Stripe Checkout Session with
	// payment_status no_payment_required, amount_total 0). A paid record with no amount that does not say so (a wallet
	// query answering Completed without a usable amount) may have taken money: owners never close over it (payments
	// holds such an attempt for review, BUG-1006). Added 2026-12-19.
	NothingCharged bool `json:"nothing_charged,omitempty"`
}

// SettlementInfo is the provider's settlement-currency view of a capture (ADR-0021 §9: a foreign-currency
// capture keeps its presentment Amount and records the provider-reported settlement amounts and rate).
type SettlementInfo struct {
	Gross        money.Amount `json:"gross"`
	Fee          money.Amount `json:"fee"`
	Net          money.Amount `json:"net"`
	ExchangeRate string       `json:"exchange_rate,omitempty"` // decimal string exactly as reported; "" = same currency
}

// CaptureRequest captures an authorised attempt (or, with ConfirmRequired, completes an approved one).
type CaptureRequest struct {
	ID             string        `json:"id"`
	Amount         *money.Amount `json:"amount,omitempty"` // nil = full; partial needs AuthCapture
	IdempotencyKey string        `json:"idempotency_key"`
	// ConfirmOnly completes the payer's approval and stops there (ConfirmRequired providers: bKash execute): a sale is
	// captured by it, an authorisation (CaptureManual) only becomes a hold, and a hold that already exists is returned
	// as it is, NEVER captured. Owners set it on the approval path (a callback hint, the payer's return) so a repeated
	// or concurrent approval cannot take money the merchant has not released (bKash v2 Auth & Capture, where the same
	// Capture call both executes an approved authorisation and captures a hold). Added 2026-12-18 (BUG-0501).
	ConfirmOnly bool `json:"confirm_only,omitempty"`
}

// VoidRequest cancels an authorisation or an open hosted session.
type VoidRequest struct {
	ID             string `json:"id"`
	Reason         string `json:"reason,omitempty"`
	IdempotencyKey string `json:"idempotency_key"`
}

// RefundRequest refunds (part of) a captured attempt.
type RefundRequest struct {
	PaymentID      string            `json:"payment_id"` // the Attempt ID (or Stripe pi_)
	Amount         money.Amount      `json:"amount"`
	Reason         string            `json:"reason,omitempty"` // free text; Stripe reasons pass through
	IdempotencyKey string            `json:"idempotency_key"`
	Metadata       map[string]string `json:"metadata,omitempty"`
}

// Refund is a provider refund.
type Refund struct {
	ID          string       `json:"id"`
	PaymentID   string       `json:"payment_id"`
	Amount      money.Amount `json:"amount"`
	Status      string       `json:"status"` // RefundPending | RefundSucceeded | RefundFailed
	Reason      string       `json:"reason,omitempty"`
	FailureCode string       `json:"failure_code,omitempty"`
	CreatedAt   time.Time    `json:"created_at"`
}

// SettlementQuery selects payouts by creation time.
type SettlementQuery struct {
	From, To time.Time
	TenantID uuid.UUID // simulator only (live credentials are already per tenant)
	Limit    int       // 0 = 100
}

// LineType is one of the settlement line types below.
type LineType = string

// Settlement line types.
const (
	LineCharge     LineType = "charge"
	LineRefund     LineType = "refund"
	LineDispute    LineType = "dispute"
	LineFee        LineType = "fee"
	LineAdjustment LineType = "adjustment"
)

// SettlementLine is one balance movement inside a payout.
type SettlementLine struct {
	Type      string       `json:"type"`
	PaymentID string       `json:"payment_id,omitempty"` // pi_ / attempt id
	SourceID  string       `json:"source_id,omitempty"`  // ch_ / re_ / dp_
	Gross     money.Amount `json:"gross"`
	Fee       money.Amount `json:"fee"`
	Net       money.Amount `json:"net"`
}

// Settlement is a payout to the account holder's bank with its fees (posted by books via events, ADR-0021 §9).
type Settlement struct {
	ID          string           `json:"id"`
	Status      string           `json:"status"` // paid | pending | in_transit | failed | canceled
	Gross       money.Amount     `json:"gross"`
	Fees        money.Amount     `json:"fees"`
	Net         money.Amount     `json:"net"` // = the payout amount
	ArrivalDate time.Time        `json:"arrival_date"`
	CreatedAt   time.Time        `json:"created_at"`
	Lines       []SettlementLine `json:"lines"`
}

// CustomerRequest creates a provider-held customer (Flow A).
type CustomerRequest struct {
	IdempotencyKey string            `json:"idempotency_key"`
	TenantID       uuid.UUID         `json:"tenant_id"`
	Reference      string            `json:"reference"`
	Name           string            `json:"name,omitempty"`
	Email          string            `json:"email,omitempty"`
	Phone          string            `json:"phone,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
	// InvoiceFooter is printed at the foot of every invoice the provider issues to this customer (Stripe:
	// invoice_settings.footer): the seller's legal line, "Owletly is a business name of <legal name>, ABN …"
	// (billing's legalFooter; beta E15). "" leaves the provider's default.
	InvoiceFooter string `json:"invoice_footer,omitempty"`
}

// UpdateCustomerRequest changes what the provider keeps about a customer after CreateCustomer: today only the invoice
// footer, the one field that changes after the customer exists (an operator records the ABN or the full legal name
// in ops; beta E15). The update is idempotent by content, so it carries no idempotency key.
type UpdateCustomerRequest struct {
	CustomerID string `json:"customer_id"` // required
	// InvoiceFooter replaces the footer printed on every invoice the provider issues to this customer from now on
	// (Stripe: invoice_settings.footer; invoices already finalised keep theirs). "" clears it.
	InvoiceFooter string `json:"invoice_footer"`
}

// Customer is a provider-held customer.
type Customer struct {
	ID        string    `json:"id"`
	Name      string    `json:"name,omitempty"`
	Email     string    `json:"email,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	// InvoiceFooter is the footer the provider holds for this customer's invoices (CustomerRequest.InvoiceFooter as
	// created, UpdateCustomerRequest.InvoiceFooter after an update); "" when the provider keeps none.
	InvoiceFooter string `json:"invoice_footer,omitempty"`
}

// Price is a plan price.
type Price struct {
	Code            string       `json:"code"` // Owletly plan code
	Name            string       `json:"name"`
	Amount          money.Amount `json:"amount"`
	Interval        string       `json:"interval" ts:"'month' | 'year'"` // IntervalMonth | IntervalYear
	IntervalCount   int          `json:"interval_count"`                 // 0 = 1
	ProviderPriceID string       `json:"provider_price_id,omitempty" ts:"-"`
}

// SubscriptionCheckoutRequest starts a hosted subscription checkout (Flow A, Capabilities.Recurring).
type SubscriptionCheckoutRequest struct {
	IdempotencyKey string            `json:"idempotency_key"`
	TenantID       uuid.UUID         `json:"tenant_id"`
	Owner          string            `json:"owner"`
	Reference      string            `json:"reference"`
	CustomerID     string            `json:"customer_id"` // required (CreateCustomer)
	Price          Price             `json:"price"`
	TrialDays      int               `json:"trial_days,omitempty"`
	SuccessURL     string            `json:"success_url"`
	CancelURL      string            `json:"cancel_url"`
	Metadata       map[string]string `json:"metadata,omitempty"`
	// TaxRateIDs are provider tax rates (TaxRates.EnsureTaxRate) applied to the subscription's line: the provider
	// charges them on every renewal and reports them on its invoices (Event.InvoiceTax).
	TaxRateIDs []string `json:"tax_rate_ids,omitempty"`
	// BillingAddressRequired asks the hosted page to collect the payer's billing address (Stripe
	// billing_address_collection=required): the customer-country evidence billing keeps for the Bangladesh card
	// contingency (D-586, Lumetrix invoicing a Bangladeshi business). Added 2026-12-03 (additive).
	BillingAddressRequired bool `json:"billing_address_required,omitempty"`
}

// Subscription is a provider-managed subscription.
type Subscription struct {
	ID                 string            `json:"id"`
	CustomerID         string            `json:"customer_id"`
	Status             string            `json:"status"` // Subscription*
	Price              *Price            `json:"price,omitempty"`
	CurrentPeriodStart *time.Time        `json:"current_period_start,omitempty"`
	CurrentPeriodEnd   *time.Time        `json:"current_period_end,omitempty"`
	TrialEnd           *time.Time        `json:"trial_end,omitempty"`
	CancelAtPeriodEnd  bool              `json:"cancel_at_period_end"`
	CanceledAt         *time.Time        `json:"canceled_at,omitempty"`
	LatestInvoiceID    string            `json:"latest_invoice_id,omitempty"`
	Metadata           map[string]string `json:"metadata,omitempty"`
}

// CancelSubscriptionRequest cancels now or at the period end.
type CancelSubscriptionRequest struct {
	ID             string `json:"id"`
	AtPeriodEnd    bool   `json:"at_period_end"`
	IdempotencyKey string `json:"idempotency_key"`
}

// PortalRequest opens the provider's customer portal (payment method, invoices).
type PortalRequest struct {
	CustomerID string `json:"customer_id"`
	ReturnURL  string `json:"return_url"`
}

// PortalSession is a short-lived portal URL.
type PortalSession struct {
	URL string `json:"url"`
}

// WebhookInput is an inbound provider request exactly as received.
type WebhookInput struct {
	Body   []byte      // raw body (signatures cover these exact bytes); read with a size limit
	Header http.Header // e.g. Stripe-Signature, X-Owletly-Signature
	Query  url.Values  // redirect callbacks (bKash: paymentID, status)
}

// Next steps an owner takes to verify an event.
const (
	NextStepNone     = ""         // verified: act on it (still idempotently)
	NextStepRetrieve = "retrieve" // hint: Retrieve the attempt and act on the pulled state (D-057)
	NextStepCapture  = "capture"  // hint: the payer approved; call Capture (bKash execute) and act on its result
)

// Normalised event types.
const (
	EventCheckoutCompleted    = "checkout.completed" // hosted checkout finished (payment or subscription)
	EventPaymentAuthorised    = "payment.authorised"
	EventPaymentSucceeded     = "payment.succeeded" // captured
	EventPaymentFailed        = "payment.failed"
	EventPaymentExpired       = "payment.expired"
	EventPaymentVoided        = "payment.voided"
	EventPaymentRefunded      = "payment.refunded" // Amount = cumulative refunded amount
	EventDisputeOpened        = "dispute.opened"
	EventDisputeClosed        = "dispute.closed" // Status won | lost | warning_closed
	EventAccountUpdated       = "account.updated"
	EventInvoicePaid          = "invoice.paid"
	EventInvoicePaymentFailed = "invoice.payment_failed"
	// EventInvoiceActionRequired: a provider-collected (off-session) renewal needs the customer to act — the card
	// issuer asks for authentication (3-D Secure); HostedURL is the provider's page where the customer confirms it
	// (Stripe: invoice.payment_action_required, sent together with invoice.payment_failed). Added 2026-12-03.
	EventInvoiceActionRequired = "invoice.payment_action_required"
	EventSubscriptionCreated   = "subscription.created"
	EventSubscriptionUpdated   = "subscription.updated"
	EventSubscriptionDeleted   = "subscription.deleted"
	EventPayoutPaid            = "payout.paid"
	EventIgnored               = "ignored" // verified but not mapped: acknowledge and drop
	// EventWebhookSubscription: a verified request to confirm a notification subscription (bKash's IPN is delivered by
	// AWS SNS, whose first message asks the listener to confirm): HostedURL is the confirmation URL; the owner passes the
	// event to the adapter's WebhookSubscriber. Added 2026-12-18 (BUG-0501).
	EventWebhookSubscription = "webhook.subscription"
)

// Event is a parsed, verified (or explicitly unverified) provider webhook.
type Event struct {
	ID           string    `json:"id"`            // provider event id (dedupe key); "" for unsigned hints
	Type         string    `json:"type"`          // Event*
	ProviderType string    `json:"provider_type"` // raw type, e.g. "checkout.session.completed"
	Provider     string    `json:"provider"`
	Mode         string    `json:"mode"`
	Verified     bool      `json:"verified"`            // signature verified; false = hint (see NextStep)
	NextStep     string    `json:"next_step,omitempty"` // NextStep*
	CreatedAt    time.Time `json:"created_at"`

	Account   string    `json:"account,omitempty"`   // Stripe connected account the event belongs to (Connect)
	TenantID  uuid.UUID `json:"tenant_id"`           // from owletly_tenant metadata: a routing HINT only
	Owner     string    `json:"owner,omitempty"`     // from owletly_owner metadata
	Reference string    `json:"reference,omitempty"` // client_reference_id / owletly_ref / merchantInvoiceNumber

	AttemptID      string `json:"attempt_id,omitempty"`
	PaymentID      string `json:"payment_id,omitempty"`
	ChargeID       string `json:"charge_id,omitempty"`
	RefundID       string `json:"refund_id,omitempty"`
	DisputeID      string `json:"dispute_id,omitempty"`
	CustomerID     string `json:"customer_id,omitempty"`
	SubscriptionID string `json:"subscription_id,omitempty"`
	InvoiceID      string `json:"invoice_id,omitempty"`
	PayoutID       string `json:"payout_id,omitempty"`

	Status       string            `json:"status,omitempty"` // the object's normalised status
	Amount       *money.Amount     `json:"amount,omitempty"`
	FailureCode  string            `json:"failure_code,omitempty"`
	PeriodEnd    *time.Time        `json:"period_end,omitempty"`  // invoices: the period paid for
	InvoiceTax   *InvoiceTax       `json:"invoice_tax,omitempty"` // invoices: the tax the provider charged (nil = none reported)
	HostedURL    string            `json:"hosted_url,omitempty"`  // invoices: the provider's hosted invoice page (pay / confirm)
	PriceCodes   []string          `json:"price_codes,omitempty"` // invoices: the codes of the prices charged (Price.Code), the period's own first
	Subscription *Subscription     `json:"subscription,omitempty"`
	AccountState *Account          `json:"account_state,omitempty"`
	Metadata     map[string]string `json:"metadata,omitempty"`
}

// Provider is implemented by every payment adapter. Unsupported operations return ErrNotSupported (check
// Capabilities first). Provider outages wrap ikit.ErrUnavailable (retryable).
type Provider interface {
	Name() string
	Mode() string // ModeSimulator | ModeTest | ModeLive
	Capabilities() Capabilities

	// CreatePayment opens a hosted payment and returns the attempt with its NextAction.
	CreatePayment(ctx context.Context, req PaymentRequest) (Attempt, error)
	// Retrieve pulls the authoritative state of an attempt (pull-to-verify).
	Retrieve(ctx context.Context, id string) (Attempt, error)
	// Capture captures an authorised attempt (partial with AuthCapture) or, for ConfirmRequired providers,
	// completes an approved one (bKash execute). Idempotent: a captured attempt is returned as is.
	Capture(ctx context.Context, req CaptureRequest) (Attempt, error)
	// Void cancels an authorisation or expires an open hosted session.
	Void(ctx context.Context, req VoidRequest) (Attempt, error)
	// Refund refunds a captured attempt (partial with RefundPartial).
	Refund(ctx context.Context, req RefundRequest) (Refund, error)
	// ParseWebhook verifies (signature, timestamp tolerance) BEFORE parsing; unsigned providers return a hint.
	ParseWebhook(in WebhookInput) (Event, error)
	// ListSettlements returns payouts created in [From, To] with their lines and fees.
	ListSettlements(ctx context.Context, q SettlementQuery) ([]Settlement, error)

	// Flow A (Capabilities.Recurring).
	CreateCustomer(ctx context.Context, req CustomerRequest) (Customer, error)
	// UpdateCustomer changes a customer's invoice footer (the seller's legal line) for every invoice issued from now on.
	UpdateCustomer(ctx context.Context, req UpdateCustomerRequest) (Customer, error)
	CreateSubscriptionCheckout(ctx context.Context, req SubscriptionCheckoutRequest) (Attempt, error)
	RetrieveSubscription(ctx context.Context, id string) (Subscription, error)
	CancelSubscription(ctx context.Context, req CancelSubscriptionRequest) (Subscription, error)
	CustomerPortal(ctx context.Context, req PortalRequest) (PortalSession, error)
}

// AccountRequest creates a connected account for a merchant: the merchant's OWN full Stripe account (Standard
// equivalent, D-587; see MerchantOwnedController).
type AccountRequest struct {
	IdempotencyKey string            `json:"idempotency_key"`
	TenantID       uuid.UUID         `json:"tenant_id"`
	Reference      string            `json:"reference"`
	Country        string            `json:"country"` // ISO 3166-1 alpha-2
	Email          string            `json:"email,omitempty"`
	BusinessName   string            `json:"business_name,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
}

// AccountController is who carries what for a connected account (Stripe's Accounts v1 controller properties).
type AccountController struct {
	// LossesPayments: "stripe" = Stripe bears what the account cannot pay back (negative balances, fraud and dispute
	// losses); "application" = the platform (the team's Stripe account, held by Lumetrix) does.
	LossesPayments string `json:"losses_payments,omitempty"`
	// FeesPayer: "account" = the merchant pays Stripe's fees itself; "application…" = the platform does.
	FeesPayer string `json:"fees_payer,omitempty"`
	// RequirementCollection: "stripe" = Stripe collects and verifies the merchant's KYC (Owletly never sees it).
	RequirementCollection string `json:"requirement_collection,omitempty"`
	// DashboardType: "full" = the merchant logs into its own full Stripe Dashboard; "express" | "none" otherwise.
	DashboardType string `json:"dashboard_type,omitempty"`
}

// MerchantOwnedController is the only configuration Owletly creates or charges on (founders' rule D-587, BUG-0565):
// the Standard mapping — the merchant holds its own full Stripe account, pays Stripe's fees, is the seller and
// bears refunds and disputes from its own balance, and Stripe (never the platform) bears what that balance cannot
// cover.
var MerchantOwnedController = AccountController{LossesPayments: "stripe", FeesPayer: "account", RequirementCollection: "stripe", DashboardType: "full"}

// Account is a connected account's onboarding state.
type Account struct {
	ID               string   `json:"id"`
	Country          string   `json:"country,omitempty"`
	Email            string   `json:"email,omitempty"`
	DefaultCurrency  string   `json:"default_currency,omitempty"`
	ChargesEnabled   bool     `json:"charges_enabled"`
	PayoutsEnabled   bool     `json:"payouts_enabled"`
	DetailsSubmitted bool     `json:"details_submitted"`
	CurrentlyDue     []string `json:"currently_due,omitempty"`
	// Type is Stripe's derived account type: "standard" (created with the Standard controller values, or a merchant's
	// existing account connected by OAuth), "express", "custom" or "none" (a configuration matching no legacy type).
	Type string `json:"type,omitempty"`
	// Controller is nil when the provider did not report it (an account the platform does not control reports none).
	Controller *AccountController `json:"controller,omitempty"`
}

// MerchantOwned reports whether the account is the merchant's own full Stripe account with no platform liability
// (D-587): the Standard controller values, or Stripe's type "standard". Anything else — Express or Custom, a
// configuration where the platform carries losses or fees, or an account whose configuration is unknown — is
// refused for charges (fail closed).
func (a Account) MerchantOwned() bool {
	if a.Controller != nil && (a.Controller.LossesPayments != "" || a.Controller.DashboardType != "") {
		return *a.Controller == MerchantOwnedController
	}
	return a.Type == "standard"
}

// Ready reports whether the account can take charges: charges enabled at the provider and merchant-owned.
func (a Account) Ready() bool { return a.ChargesEnabled && a.MerchantOwned() }

// AccountLinkRequest asks for a hosted onboarding link.
type AccountLinkRequest struct {
	AccountID  string `json:"account_id"`
	RefreshURL string `json:"refresh_url"`
	ReturnURL  string `json:"return_url"`
}

// AccountLink is a short-lived onboarding URL.
type AccountLink struct {
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Accounts is implemented by providers with connected accounts (Capabilities.Connect): merchant onboarding for
// Flow B. Calls are made with the PLATFORM credentials (no connected account set).
type Accounts interface {
	CreateAccount(ctx context.Context, req AccountRequest) (Account, error)
	AccountLink(ctx context.Context, req AccountLinkRequest) (AccountLink, error)
	RetrieveAccount(ctx context.Context, id string) (Account, error)
}

// ProviderInvoice is a provider-managed subscription invoice as the provider reports it (Flow A; pulled to verify a
// webhook, D-057).
type ProviderInvoice struct {
	ID             string        `json:"id"`
	CustomerID     string        `json:"customer_id,omitempty"`
	SubscriptionID string        `json:"subscription_id,omitempty"`
	Status         string        `json:"status"` // draft | open | paid | void | uncollectible
	AmountDue      *money.Amount `json:"amount_due,omitempty"`
	// HostedURL is the provider's hosted invoice page: the customer pays there and, when the issuer asks for it,
	// confirms the payment (3-D Secure). Never card data.
	HostedURL string `json:"hosted_url,omitempty"`
	// ActionRequired: the invoice's payment waits for the customer (Stripe: its PaymentIntent is requires_action).
	ActionRequired bool              `json:"action_required"`
	Metadata       map[string]string `json:"metadata,omitempty"`
}

// InvoiceRetriever is implemented by providers that manage subscription invoices themselves (Stripe Billing and
// its simulator): billing pulls an invoice before acting on an invoice event that carries a link (D-057).
type InvoiceRetriever interface {
	RetrieveInvoice(ctx context.Context, id string) (ProviderInvoice, error)
}

// AsInvoiceRetriever returns p's invoice retrieval when it has it (Recurring providers only).
func AsInvoiceRetriever(p Provider) (InvoiceRetriever, bool) {
	r, ok := p.(InvoiceRetriever)
	return r, ok && p.Capabilities().Recurring
}

// WebhookSubscriber is implemented by providers whose notifications must be subscribed to once (bKash's IPN over AWS
// SNS): ConfirmWebhookSubscription confirms the subscription an EventWebhookSubscription event (from this provider's
// ParseWebhook, so verified) asks for. Added 2026-12-18 (BUG-0501).
type WebhookSubscriber interface {
	ConfirmWebhookSubscription(ctx context.Context, ev Event) error
}

// HeldSubscription is a signed subscription confirmation for a topic the owner does not trust yet (bKash's IPN: bKash's
// support sets IPN up, which sends the confirmation, often before the merchant has the topic ARN to enter). The owner
// keeps it and confirms it (ConfirmWebhookSubscription with ConfirmURL) once the merchant saves that topic, within
// SNSConfirmTTL of SentAt. Added 2026-12-19 (BUG-0501).
type HeldSubscription struct {
	Topic      string    // the topic it subscribes the listener to
	ConfirmURL string    // the provider's confirmation URL (checked: an SNS host, for Topic)
	MessageID  string    // the provider's message id
	SentAt     time.Time // the provider's timestamp
}

// SubscriptionHolder is implemented by WebhookSubscribers whose subscription confirmation can be verified before its
// topic is trusted (bKash). HoldSubscription checks its signature, age and confirmation URL WITHOUT the topic pin and
// returns it; it confirms nothing and trusts nothing else. Anything but a subscription confirmation is
// ErrInvalidSignature. Added 2026-12-19 (BUG-0501).
type SubscriptionHolder interface {
	HoldSubscription(ctx context.Context, in WebhookInput) (HeldSubscription, error)
}

// AsAccounts returns p's connected-account operations when it has them.
func AsAccounts(p Provider) (Accounts, bool) {
	a, ok := p.(Accounts)
	return a, ok && p.Capabilities().Connect
}

// --- errors ------------------------------------------------------------------------------------------------

// Typed errors (match with errors.Is; adapters return copies with a specific message).
var (
	ErrNotSupported        = apperr.Unprocessable("payment_operation_not_supported", "the payment provider does not support this operation")
	ErrDeclined            = apperr.Unprocessable("payment_declined", "the payment was declined")
	ErrRejected            = apperr.Unprocessable("payment_rejected", "the payment provider rejected the request")
	ErrInvalidState        = apperr.Conflict("payment_invalid_state", "the payment is not in a state that allows this operation")
	ErrIdempotencyConflict = apperr.Conflict("idempotency_key_reused", "the idempotency key was used with different parameters")
	ErrCurrencyUnsupported = apperr.Unprocessable("currency_unsupported", "the payment provider does not support this currency")
	ErrLiveGated           = apperr.Unprocessable("payment_live_gated", "live payments are gated (ADR-0021): set live_enabled only after the counsel items and the sandbox run are closed")
	ErrInvalidSignature    = &apperr.Error{Kind: apperr.KindUnauthorized, Code: "webhook_signature_invalid", Message: "invalid webhook signature"}
	ErrSignatureExpired    = &apperr.Error{Kind: apperr.KindUnauthorized, Code: "webhook_signature_expired", Message: "webhook timestamp outside the tolerance window"}
)

// IsRetryable reports a provider outage worth retrying (timeouts, 5xx, 429).
func IsRetryable(err error) bool { return errors.Is(err, ikit.ErrUnavailable) }

func notSupported(provider, op string) error {
	return ErrNotSupported.WithMessage("%s does not support %s", provider, op)
}

// --- idempotency keys ----------------------------------------------------------------------------------------

var (
	idemPurposeRe = regexp.MustCompile(`^[a-z0-9_]{1,40}$`)
	idemRefRe     = regexp.MustCompile(`^[A-Za-z0-9_.\-]{1,100}$`)
	idemOpRe      = regexp.MustCompile(`^[a-z0-9_\-]{1,40}$`)
)

// MaxIdempotencyKeyLen is Stripe's limit (255).
const MaxIdempotencyKeyLen = 255

// IdempotencyKey builds "owletly:<tenant>:<purpose>:<ref>:<attempt>[:<op>]". attempt is 1-based (a retry after a
// failed attempt is a new attempt); op names a follow-up operation on the same attempt ("capture", "void",
// "refund-2").
func IdempotencyKey(tenant uuid.UUID, purpose, ref string, attempt int, op string) (string, error) {
	k := IdemKey{Tenant: tenant, Purpose: purpose, Ref: ref, Attempt: attempt, Op: op}
	if err := k.validate(); err != nil {
		return "", err
	}
	return k.String(), nil
}

// IdemKey is a parsed idempotency key.
type IdemKey struct {
	Tenant  uuid.UUID
	Purpose string
	Ref     string
	Attempt int
	Op      string
}

func (k IdemKey) String() string {
	s := fmt.Sprintf("owletly:%s:%s:%s:%d", k.Tenant, k.Purpose, k.Ref, k.Attempt)
	if k.Op != "" {
		s += ":" + k.Op
	}
	return s
}

func (k IdemKey) validate() error {
	bad := func(msg string) error {
		return apperr.Invalid("invalid idempotency key", apperr.Field("idempotency_key", "invalid", msg))
	}
	switch {
	case k.Tenant == uuid.Nil:
		return bad("tenant is required")
	case !idemPurposeRe.MatchString(k.Purpose):
		return bad("purpose must be lowercase letters, digits or _")
	case !idemRefRe.MatchString(k.Ref):
		return bad("ref must be 1-100 letters, digits, _ . or -")
	case k.Attempt < 1 || k.Attempt > 9999:
		return bad("attempt must be 1..9999")
	case k.Op != "" && !idemOpRe.MatchString(k.Op):
		return bad("op must be lowercase letters, digits, _ or -")
	}
	return nil
}

// ParseIdempotencyKey parses and validates a key built by IdempotencyKey.
func ParseIdempotencyKey(s string) (IdemKey, error) {
	invalid := apperr.Invalid("invalid idempotency key", apperr.Field("idempotency_key", "invalid",
		"expected owletly:<tenant>:<purpose>:<ref>:<attempt>[:<op>]"))
	if len(s) > MaxIdempotencyKeyLen {
		return IdemKey{}, invalid
	}
	parts := strings.Split(s, ":")
	if (len(parts) != 5 && len(parts) != 6) || parts[0] != "owletly" {
		return IdemKey{}, invalid
	}
	tenant, err := uuid.Parse(parts[1])
	if err != nil {
		return IdemKey{}, invalid
	}
	n, err := strconv.Atoi(parts[4])
	if err != nil || strconv.Itoa(n) != parts[4] {
		return IdemKey{}, invalid
	}
	k := IdemKey{Tenant: tenant, Purpose: parts[2], Ref: parts[3], Attempt: n}
	if len(parts) == 6 {
		k.Op = parts[5]
		if k.Op == "" {
			return IdemKey{}, invalid
		}
	}
	if err := k.validate(); err != nil {
		return IdemKey{}, err
	}
	return k, nil
}

func requireKey(key string) error {
	_, err := ParseIdempotencyKey(key)
	return err
}

// --- registry ------------------------------------------------------------------------------------------------

// Factory builds an adapter.
type Factory func(cfg ikit.Config) (Provider, error)

var registry ikit.Registry[Factory]

// Register adds an adapter factory (live adapters call it in init()).
func Register(name string, f Factory) { registry.Register(name, f) }

// Lookup finds an adapter factory.
func Lookup(name string) (Factory, bool) { return registry.Lookup(name) }

// Names lists registered adapters.
func Names() []string { return registry.Names() }

func init() {
	Register(ikit.SimulatorName, func(cfg ikit.Config) (Provider, error) { return NewSimulator(cfg, SimOptions{}), nil })
}
