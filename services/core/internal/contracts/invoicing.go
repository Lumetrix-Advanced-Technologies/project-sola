// Owned by module books. Consumers must not edit; request changes from the owner.

package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// CheckoutMethod is one of the payment methods below.
type CheckoutMethod = string

// Payment methods.
const (
	PayCash                 = "cash"
	PayCOD   CheckoutMethod = "cod" // collected by the courier
	PayBkash CheckoutMethod = "bkash"
	PayNagad CheckoutMethod = "nagad"
	PayBank                 = "bank"
	PayCard  CheckoutMethod = "card"
	// PayPlatform is money a marketplace / store platform collected for the merchant (it reaches the bank in the
	// platform's payout); recorded against the connection's clearing account (PaymentInput.AccountCode). Added
	// 2026-12-04 by books for connect (D-742).
	PayPlatform = "platform"
)

// InvoiceRef identifies an invoice created from an order.
type InvoiceRef struct {
	ID     uuid.UUID    `json:"id"`
	Number string       `json:"number"` // e.g. "INV/2026/000123" (gapless per series and fiscal year)
	Status string       `json:"status"` // draft | posted | paid | partially_paid | credited | cancelled
	Total  money.Amount `json:"total"`
	// AmountDue is what is still to be settled (total − payments − credit notes). Added 2026-11-19 (additive).
	AmountDue money.Amount `json:"amount_due"`
	// EntryID is the journal entry of the posted invoice. Added 2026-11-19 (additive).
	EntryID *uuid.UUID `json:"entry_id,omitempty"`
}

// ErrOrderClosed is returned by InvoiceFromOrder for an order books has already seen refused, returned or
// cancelled (a late or replayed request must not invoice it) — 409 order_closed.
var ErrOrderClosed = apperr.Conflict("order_closed", "the order was refused, returned or cancelled; it is not invoiced")

// PaymentInput records money received. Reference (wallet trx id, courier
// settlement id) makes it idempotent per Method.
type PaymentInput struct {
	InvoiceID  *uuid.UUID   `json:"invoice_id,omitempty"`
	OrderID    *uuid.UUID   `json:"order_id,omitempty"` // when the invoice is not known yet
	ContactID  *uuid.UUID   `json:"contact_id,omitempty"`
	Amount     money.Amount `json:"amount"`
	Method     string       `json:"method"`
	Reference  string       `json:"reference"`
	ReceivedAt time.Time    `json:"received_at"`
	Memo       string       `json:"memo,omitempty"`
	// AccountCode overrides the money account (default: the method's account). Must be an active asset account.
	// Added 2026-12-04 by books (additive; connect's clearing accounts).
	AccountCode string `json:"account_code,omitempty"`
	// StatementRef is the reference the merchant's own bank or wallet statement shows for this money: the bKash TrxID
	// or the card terminal's approval code a cashier recorded at the counter (pos, D-1679). books' statement matcher
	// matches a statement line naming it to this payment's ledger line (books.md §3.10). Added 2026-12-25 by books for
	// pos B5 (additive).
	StatementRef string `json:"statement_ref,omitempty"`
}

// PaymentRef identifies a recorded payment.
type PaymentRef struct {
	ID        uuid.UUID    `json:"id"`
	InvoiceID *uuid.UUID   `json:"invoice_id,omitempty"`
	Amount    money.Amount `json:"amount"`
	// Number is the payment's journal entry number (e.g. "WAL/2026/000012"); Unapplied is the part not yet
	// settling an invoice (a customer advance). Added 2026-11-19 by books (additive).
	Number    string       `json:"number,omitempty"`
	Unapplied money.Amount `json:"unapplied"`
}

// Invoicing is provided by books.
type Invoicing interface {
	// InvoiceFromOrder creates (idempotently per order id) and posts the invoice: AR / revenue / VAT.
	// Prepayments already recorded for the order (customer advances) are applied to it.
	InvoiceFromOrder(ctx context.Context, tenantID uuid.UUID, order OrderSnapshot) (InvoiceRef, error)
	// RecordPayment records money received: idempotent per (Method, Reference) when Reference is set.
	// Without InvoiceID/an invoiced OrderID the amount is a customer advance (liability) until invoiced (D-051).
	RecordPayment(ctx context.Context, tenantID uuid.UUID, in PaymentInput) (PaymentRef, error)

	// InvoiceForOrder returns the live (not cancelled) customer invoice of an order (404 when none).
	// Added 2026-11-19 by books (additive).
	InvoiceForOrder(ctx context.Context, tenantID, orderID uuid.UUID) (InvoiceRef, error)
}

// MethodAccounts is an optional extension of the Invoicing port (books implements it; callers type-assert, as with
// CatalogFeed on Catalog): the code of the money account a payment method's receipts post to (books setting
// payment_method_accounts, e.g. "cash" → 1101 Cash in hand). pos checks its till account against the cash method's,
// so the till's variance and cash movements never post to another account than the cash sales (BUG-1320). Added
// 2026-12-25 by books for pos (additive).
type MethodAccounts interface {
	MethodAccountCode(ctx context.Context, tenantID uuid.UUID, method string) (string, error)
}
