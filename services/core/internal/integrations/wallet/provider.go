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
)

// Payment statuses.
const (
	StatusInitiated = "initiated" // created, customer redirected to the wallet
	StatusCompleted = "completed" // executed and captured
	StatusFailed    = "failed"    // e.g. insufficient balance, wrong PIN
	StatusCancelled = "cancelled" // customer cancelled
	StatusExpired   = "expired"   // customer never finished
	StatusRefunded  = "refunded"
)

// PaymentRequest creates a payment. IdempotencyKey makes creation idempotent.
type PaymentRequest struct {
	IdempotencyKey string `json:"idempotency_key"`
	MerchantRef    string `json:"merchant_ref"` // e.g. "<order_id>:advance:1"
	AmountMinor    int64  `json:"amount_minor"`
	Currency       string `json:"currency"`
	PayerPhone     string `json:"payer_phone,omitempty"` // E.164
	CallbackURL    string `json:"callback_url"`          // where the wallet redirects the customer
	Intent         string `json:"intent,omitempty"`      // "sale" (default)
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
