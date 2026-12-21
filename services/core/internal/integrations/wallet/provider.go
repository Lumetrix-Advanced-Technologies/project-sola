// Package wallet is the mobile-wallet payment integration kind (contract §8):
// bKash tokenized checkout, Nagad.
//
// Owned by module shield. Consumers must not edit; request changes from the owner.
// Live adapters (bkash, nagad) are added as new files calling Register in init().
//
// Rule (fraud-scoring §10): a payment is accepted only after server-side
// ExecutePayment/Verify — never on a client redirect alone; amount and
// currency must match.
package wallet

import (
	"context"
	"net/http"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// Payment statuses.
const (
	StatusInitiated = "initiated" // created, customer redirected to the wallet
	StatusCompleted = "completed" // executed and captured
	StatusFailed    = "failed"    // e.g. insufficient balance, wrong PIN
	StatusCancelled = "cancelled" // customer cancelled
	StatusExpired   = "expired"   // customer never finished
	StatusRefunded  = "refunded"
	// StatusAuthorized is an executed authorisation (bKash v2 Auth & Capture, intent "authorization"): the amount is held
	// on the payer's wallet, not taken, until HoldCapturer.CapturePayment or VoidPayment (or bKash's own lapse).
	StatusAuthorized = "authorized"
	StatusVoided     = "voided" // a hold the merchant released (HoldCapturer.VoidPayment)
)

// Payment intents (PaymentRequest.Intent).
const (
	IntentSale          = "sale"          // execute takes the money (default)
	IntentAuthorization = "authorization" // execute only holds it (HoldCapturer; bKash v2)
)

// PaymentRequest creates a payment. IdempotencyKey makes creation idempotent.
type PaymentRequest struct {
	IdempotencyKey string `json:"idempotency_key"`
	MerchantRef    string `json:"merchant_ref"` // e.g. "<order_id>:advance:1"
	AmountMinor    int64  `json:"amount_minor"`
	Currency       string `json:"currency"`
	PayerPhone     string `json:"payer_phone,omitempty"` // E.164
	CallbackURL    string `json:"callback_url"`          // where the wallet redirects the customer
	Intent         string `json:"intent,omitempty"`      // IntentSale (default) | IntentAuthorization (HoldCapturer only)
}

// Payment is a wallet payment.
type Payment struct {
	Provider    string     `json:"provider"`
	ID          string     `json:"id"` // provider payment id
	MerchantRef string     `json:"merchant_ref"`
	Status      string     `json:"status"`
	AmountMinor int64      `json:"amount_minor"`
	Currency    string     `json:"currency"`
	PayerPhone  string     `json:"payer_phone,omitempty"`
	TrxID       string     `json:"trx_id,omitempty"`       // wallet transaction id once completed
	RedirectURL string     `json:"redirect_url,omitempty"` // send the customer here to pay
	FailureCode string     `json:"failure_code,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
	// Intent is the payment's intent as the wallet reports it (IntentSale | IntentAuthorization; "" = not reported).
	Intent string `json:"intent,omitempty"`
	// CapturedMinor is what a captured authorisation took (it can be less than AmountMinor: the rest went back to the
	// payer); 0 = not reported (a sale takes AmountMinor).
	CapturedMinor int64 `json:"captured_minor,omitempty"`
	// AwaitingPayer: an initiated payment the payer has not approved yet (bKash v2 verificationStatus Incomplete).
	// Executing it would fail and burn the payment id (bKash executes a paymentId once, whatever the result), so it
	// must not be executed. false = approved or not reported.
	AwaitingPayer bool `json:"awaiting_payer,omitempty"`
	// MaxRefundableMinor is the most all refunds of the payment may add up to (bKash v2 maxRefundableAmount: the amount
	// less a coupon's share); 0 = not reported. Added 2026-12-19 (BUG-0501).
	MaxRefundableMinor int64 `json:"max_refundable_minor,omitempty"`
}

// RefundRequest refunds (part of) a completed payment. IdempotencyKey makes a retried
// request return the refund already made (simulator; live wallets without such a key rely on
// the caller's one-refund-in-flight claim).
type RefundRequest struct {
	PaymentID      string `json:"payment_id"`
	AmountMinor    int64  `json:"amount_minor"`
	Reason         string `json:"reason"`
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	// SKU labels the refund in the wallet's merchant reports (bKash "sku"); "" = "advance" (shield's advance
	// fee). The payment kind (ADR-0021) passes its purpose, e.g. "order_prepayment".
	SKU string `json:"sku,omitempty"`
}

// Refund is a refund result.
type Refund struct {
	ID          string    `json:"id"`
	PaymentID   string    `json:"payment_id"`
	AmountMinor int64     `json:"amount_minor"`
	Status      string    `json:"status"` // completed | failed
	At          time.Time `json:"at"`
}

// ErrRefundOutcomeUnknown is a refund call that failed after it may have reached the wallet: a timeout or a connection
// dropped after the request was sent, a 5xx, or an answer that cannot be read. The wallet may have executed it, and a
// live wallet's refund call takes no idempotency key (bKash), so sending it again could refund twice (BUG-1002: the
// payments reconcile job re-sent it). It is deliberately NOT retryable (ikit.ErrUnavailable): only the merchant's
// panel tells whether the refund was made. Errors before the refund call was sent (the payment query, the token grant,
// a refused connection) stay plainly retryable. Match with errors.Is.
var ErrRefundOutcomeUnknown = apperr.Unavailable("refund_outcome_unknown",
	"the wallet may have executed this refund but its answer was lost: check the refund in the wallet's merchant panel before refunding again")

// WebhookEvent is a parsed wallet callback/IPN.
type WebhookEvent struct {
	PaymentID   string `json:"payment_id"`
	MerchantRef string `json:"merchant_ref"`
	Status      string `json:"status"`
	TrxID       string `json:"trx_id,omitempty"`
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
}

// Provider is implemented by every wallet adapter.
type Provider interface {
	Name() string
	CreatePayment(ctx context.Context, req PaymentRequest) (Payment, error)
	// ExecutePayment captures an authorised payment (bKash "execute").
	ExecutePayment(ctx context.Context, paymentID string) (Payment, error)
	// Verify queries the provider for the authoritative payment state.
	Verify(ctx context.Context, paymentID string) (Payment, error)
	Refund(ctx context.Context, req RefundRequest) (Refund, error)
	// ParseWebhook verifies and parses a callback body.
	ParseWebhook(body []byte, h http.Header) (WebhookEvent, error)
}

// HoldCapturer is implemented by wallets that can hold a payment and take it later (bKash v2 Auth & Capture): a payment
// created with IntentAuthorization and executed after the payer's approval is StatusAuthorized; the merchant then
// captures it (all of it, or less: the rest goes back to the payer; once) or voids it (released at once). An
// authorisation left alone lapses at the wallet. Added 2026-12-18 (BUG-0501).
type HoldCapturer interface {
	// CapturePayment takes an executed authorisation: amountMinor 0 = all of it.
	CapturePayment(ctx context.Context, paymentID string, amountMinor int64) (Payment, error)
	// VoidPayment releases an executed authorisation.
	VoidPayment(ctx context.Context, paymentID string) (Payment, error)
}

// RefundLister is implemented by wallets that report every refund made on a payment (bKash v2 Refund Status): the way to
// learn whether a refund whose answer was lost was made (BUG-0501, BUG-1002). trxID is the payment's transaction id.
type RefundLister interface {
	Refunds(ctx context.Context, paymentID, trxID string) ([]Refund, error)
}

// Factory builds an adapter.
type Factory func(cfg ikit.Config) (Provider, error)

var registry ikit.Registry[Factory]

// Register adds a live adapter factory.
func Register(name string, f Factory) { registry.Register(name, f) }

// Lookup finds an adapter factory.
func Lookup(name string) (Factory, bool) { return registry.Lookup(name) }

// Names lists registered adapters.
func Names() []string { return registry.Names() }

func init() {
	Register(ikit.SimulatorName, func(cfg ikit.Config) (Provider, error) { return NewSimulator(cfg), nil })
}
