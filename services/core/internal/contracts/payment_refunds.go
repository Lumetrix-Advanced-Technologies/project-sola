// Owned by module books. Consumers must not edit; request changes from the owner.

package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/money"
)

// PaymentRefunds is provided by books (added 2026-12-04 for connect, additive; ADR-0025 §2 "Money"): money a channel
// collected for an order (recorded with Invoicing.RecordPayment, method PayPlatform, against the connection's
// clearing account) that the channel itself paid back to the buyer before paying it out — an order cancelled or
// refunded on the channel. The refund leaves from the same money account as an outbound payment refund_of the
// original (Dr the payment's counterpart, customer advances or the receivable / Cr the money account), so the
// clearing account no longer claims the money and sales sees the order's paid amount go back (books.payment.recorded,
// direction outbound) instead of a refund the merchant would still owe.
type PaymentRefunds interface {
	// RefundRecordedPayment refunds the posted inbound payment recorded under (Method, Reference), idempotently per
	// RefundReference (the same reference again returns the first refund). Amount zero refunds everything still
	// refundable. 404 when no such payment exists; 422 when the amount exceeds what is refundable.
	RefundRecordedPayment(ctx context.Context, tenantID uuid.UUID, in RecordedRefundInput) (PaymentRef, error)
}

// RecordedRefundInput names a recorded payment and the refund of it.
type RecordedRefundInput struct {
	Method          string       `json:"method"`           // the recorded payment's method (e.g. PayPlatform)
	Reference       string       `json:"reference"`        // the recorded payment's reference (e.g. "shopify:<order id>")
	Amount          money.Amount `json:"amount"`           // zero = everything still refundable
	RefundReference string       `json:"refund_reference"` // idempotency key and reference of the refund
	RefundedAt      time.Time    `json:"refunded_at"`      // zero = today
	Reason          string       `json:"reason,omitempty"`
}

// OrderCredits is provided by books (added 2026-12-05 for connect, additive; a separate port): a channel lowered
// what an order already invoiced is worth (a partial refund on Shopify / WooCommerce / Whop, items the channel
// cancelled after dispatch). The order's invoice is credited by Amount, spread over what is not credited yet (a
// credit note settling the invoice; revenue and output tax go down in proportion).
type OrderCredits interface {
	// CreditOrder credits the order's posted invoice, idempotently per Reference (the same reference again returns the
	// first credit note). 409 order_not_invoiced while the order has no posted invoice yet (retry later); an order
	// closed without a sale (cancelled, refused, returned: credited in full already) or fully credited returns an
	// empty result.
	CreditOrder(ctx context.Context, tenantID uuid.UUID, in OrderCreditInput) (OrderCreditResult, error)
}

// OrderCreditInput names the order and the amount to credit.
type OrderCreditInput struct {
	OrderID    uuid.UUID    `json:"order_id"`
	Amount     money.Amount `json:"amount"`
	Reference  string       `json:"reference"` // idempotency key (1 to 200 characters)
	Reason     string       `json:"reason,omitempty"`
	CreditedAt time.Time    `json:"credited_at"` // zero = today
}

// OrderCreditResult is the credit note issued (CreditNoteID nil = nothing was left to credit).
type OrderCreditResult struct {
	CreditNoteID *uuid.UUID   `json:"credit_note_id,omitempty"`
	Number       string       `json:"number,omitempty"`
	Amount       money.Amount `json:"amount"`
}
