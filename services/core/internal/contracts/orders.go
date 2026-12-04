// Owned by module sales. Consumers must not edit; request changes from the owner.

package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// Customer is the buyer as captured on the order.
type Customer struct {
	Name  string `json:"name"`
	Phone string `json:"phone"` // E.164
	Email string `json:"email,omitempty"`
}

// OrderLineInput is a requested line. UnitPrice nil = quote from the catalog
// (contracts.Catalog.QuotePrice at order time).
type OrderLineInput struct {
	ProductID   uuid.UUID     `json:"product_id"`
	Qty         qty.Qty       `json:"qty"`
	UnitPrice   *money.Amount `json:"unit_price,omitempty"`
	Discount    money.Amount  `json:"discount"`
	WarehouseID *uuid.UUID    `json:"warehouse_id,omitempty"`
	Note        string        `json:"note,omitempty"`
}

// OrderSource links an order to where it was taken.
type OrderSource struct {
	ConversationID string     `json:"conversation_id,omitempty"` // closer
	LiveSessionID  *uuid.UUID `json:"live_session_id,omitempty"` // live
	CheckoutLinkID *uuid.UUID `json:"checkout_link_id,omitempty"`
	AdID           string     `json:"ad_id,omitempty"` // pulse attribution
	PostID         string     `json:"post_id,omitempty"`
}

// CreateOrderInput creates an order. IdempotencyKey makes creation
// idempotent (same key → same order). With Submit=true the order leaves
// draft immediately (→ pending_verification, stock reserved).
type CreateOrderInput struct {
	IdempotencyKey  string           `json:"idempotency_key"`
	Channel         Channel          `json:"channel"`
	ContactID       *uuid.UUID       `json:"contact_id,omitempty"`
	Customer        Customer         `json:"customer"`
	ShippingAddress Address          `json:"shipping_address"`
	Lines           []OrderLineInput `json:"lines"`
	Currency        string           `json:"currency"`
	DeliveryFee     money.Amount     `json:"delivery_fee"`
	Discount        money.Amount     `json:"discount"`       // order-level discount (allocated across lines)
	PaymentMethod   string           `json:"payment_method"` // cod (default) | bkash | nagad | ...
	PrepaidAmount   money.Amount     `json:"prepaid_amount"`
	Notes           string           `json:"notes,omitempty"`
	Source          OrderSource      `json:"source"`
	Submit          bool             `json:"submit"`
}

// OrderLine is a priced line on a snapshot.
type OrderLine struct {
	Line
	LineTotal money.Amount `json:"line_total"` // subtotal after discount, excl. tax
	TaxAmount money.Amount `json:"tax_amount"`
}

// TaxLine aggregates tax by rate.
type TaxLine struct {
	Code   string       `json:"code"` // e.g. "VAT15"
	RateBP int64        `json:"rate_bp"`
	Base   money.Amount `json:"base"`
	Amount money.Amount `json:"amount"`
}

// OrderTotals are the order money totals (all in the order currency).
type OrderTotals struct {
	Subtotal money.Amount `json:"subtotal"` // Σ line totals (after line discounts)
	Discount money.Amount `json:"discount"` // order-level discount
	Tax      money.Amount `json:"tax"`
	Delivery money.Amount `json:"delivery"`
	Total    money.Amount `json:"total"` // subtotal − discount + tax + delivery
	Paid     money.Amount `json:"paid"`
	Due      money.Amount `json:"due"` // COD amount to collect
}

// OrderSnapshot is the full read model of an order, as other modules see it
// (books invoices from it, shield assesses it, closer messages about it).
type OrderSnapshot struct {
	ID              uuid.UUID   `json:"id"`
	Number          string      `json:"number"` // human number, e.g. "DT-000123"
	Status          OrderStatus `json:"status"`
	Channel         Channel     `json:"channel"`
	ContactID       *uuid.UUID  `json:"contact_id,omitempty"`
	Customer        Customer    `json:"customer"`
	ShippingAddress Address     `json:"shipping_address"`
	Lines           []OrderLine `json:"lines"`
	Taxes           []TaxLine   `json:"taxes"`
	Totals          OrderTotals `json:"totals"`
	Currency        string      `json:"currency"`
	PaymentMethod   string      `json:"payment_method"`
	Source          OrderSource `json:"source"`
	ReservationRef  string      `json:"reservation_ref,omitempty"`
	Courier         string      `json:"courier,omitempty"`
	TrackingID      string      `json:"tracking_id,omitempty"`
	Notes           string      `json:"notes,omitempty"`
	ConfirmedAt     *time.Time  `json:"confirmed_at,omitempty"` // set on leaving draft
	CreatedAt       time.Time   `json:"created_at"`
	UpdatedAt       time.Time   `json:"updated_at"`
	Version         int         `json:"version"` // optimistic locking
}

// IsPrepaid reports whether the customer paid the whole order before delivery (money held covers the total).
// It reads Paid, not Due: since 2026-12-01 Due is also zero for orders that will never be collected (refused,
// returned, cancelled) and for delivered COD orders, none of which were prepaid.
func (o OrderSnapshot) IsPrepaid() bool {
	return o.Totals.Total.IsPositive() && o.Totals.Paid.Minor >= o.Totals.Total.Minor
}

// Order payment kinds (Orders.RecordPayment; sales.order_payments.kind).
const (
	OrderPaymentPrepaid = "prepaid" // the order prepaid before dispatch (online prepayment, staff-recorded prepayment)
	OrderPaymentAdvance = "advance" // an advance (delivery) fee on a COD order
	OrderPaymentPayment = "payment" // other money received (books payment recorded against the order)
	OrderPaymentRefund  = "refund"  // money paid back to the customer (subtracted from Paid)
)

// OrderPayment is money received for (or paid back on) an order (Orders.RecordPayment; added 2026-12-01 by sales
// for online payments, ADR-0021).
type OrderPayment struct {
	// DedupeKey makes recording idempotent: a key is recorded once per tenant. Online payments use
	// "payments:<attempt id>" (capture), "payments:refund:<refund id>" and "payments:dispute:<dispute id>" — the
	// keys sales' own payments.* consumers use, so a caller recording a capture first and the consumer later
	// (or the other way round) count it once.
	DedupeKey  string       `json:"dedupe_key"`
	Kind       string       `json:"kind"`      // OrderPayment* constant
	Method     string       `json:"method"`    // provider / wallet: "bkash", "stripe", "nagad", "cash" ...
	Reference  string       `json:"reference"` // provider transaction / attempt reference (no PII)
	Amount     money.Amount `json:"amount"`    // > 0, in the order currency
	ReceivedAt time.Time    `json:"received_at"`
}

// ErrOrderNotFound is the sentinel for unknown orders (404).
var ErrOrderNotFound = apperr.NotFound("order", nil)

// CreateOrderOptions are the extras of Orders.CreateOrderWith / QuoteOrder
// (added 2026-11-18 by sales; additive — CreateOrderInput is unchanged).
type CreateOrderOptions struct {
	// ReservationRef adopts an existing active stock reservation (e.g. a live
	// lock "live:<comment_id>") instead of reserving again when the order
	// leaves draft; Commit/Release then act on this ref (overview.md §6.2).
	ReservationRef string `json:"reservation_ref,omitempty"`
	// VoucherCode applies a owletly play voucher: validated when priced, redeemed
	// when the order leaves draft, released if it is cancelled before dispatch.
	VoucherCode string `json:"voucher_code,omitempty"`
	// CampaignID is the ad campaign for attribution (pulse).
	CampaignID string `json:"campaign_id,omitempty"`
}

// Orders is provided by sales.
//
// Pricing rules (all methods): unit prices always come from
// Catalog.QuotePrice — a non-nil OrderLineInput.UnitPrice is treated as the
// price the customer was shown and must equal the quote (422 price_changed);
// off-season hidden products are rejected (422 product_unavailable);
// template products that have variants are rejected (422 variant_required:
// order the variant product itself);
// CreateOrderInput.DeliveryFee > 0 overrides the computed delivery charge.
// Snapshot lines: use OrderLine.LineTotal and TaxAmount (VAT may be inclusive;
// Line.Tax() assumes tax-exclusive pricing).
type Orders interface {
	CreateOrder(ctx context.Context, tenantID uuid.UUID, in CreateOrderInput) (OrderSnapshot, error)
	GetOrder(ctx context.Context, tenantID, orderID uuid.UUID) (OrderSnapshot, error)
	// Transition validates against AllowedTransitions (ErrInvalidTransition) and
	// emits sales.order.<status>. Moving to the current status is a no-op.
	Transition(ctx context.Context, tenantID, orderID uuid.UUID, to OrderStatus, reason string) (OrderSnapshot, error)
	AttachTracking(ctx context.Context, tenantID, orderID uuid.UUID, courier, trackingID string) error

	// CreateOrderWith is CreateOrder with options (voucher code, adopted reservation, campaign).
	CreateOrderWith(ctx context.Context, tenantID uuid.UUID, in CreateOrderInput, opts CreateOrderOptions) (OrderSnapshot, error)
	// QuoteOrder prices an order exactly as CreateOrderWith would (catalog
	// prices, delivery charge, VAT, voucher) without saving or reserving
	// anything. The snapshot has ID uuid.Nil and status draft.
	QuoteOrder(ctx context.Context, tenantID uuid.UUID, in CreateOrderInput, opts CreateOrderOptions) (OrderSnapshot, error)
	// GetOrderByNumber resolves a human order number ("SO-2026-000123", case-insensitive).
	GetOrderByNumber(ctx context.Context, tenantID uuid.UUID, number string) (OrderSnapshot, error)
	// ListOrdersByContact returns the contact's most recent orders, newest
	// first (limit <= 0 → 20, max 100).
	ListOrdersByContact(ctx context.Context, tenantID, contactID uuid.UUID, limit int) ([]OrderSnapshot, error)
	// UpdateShippingAddress changes the address of a not-yet-dispatched order
	// (e.g. corrected during the shield voice call), re-prices the delivery
	// charge and emits sales.order.amended.
	UpdateShippingAddress(ctx context.Context, tenantID, orderID uuid.UUID, addr Address, reason string) (OrderSnapshot, error)

	// Added by sales 2026-12-01 (additive; ADR-0021 online payments).

	// RecordPayment records money received for (or refunded on) an order, idempotently by DedupeKey, and
	// re-derives paid / due / the payment method. A payment in another currency than the order is refused
	// (ErrAmountMismatch-style 422 currency_mismatch). Callers may join their own transaction (db.WithTx).
	RecordPayment(ctx context.Context, tenantID, orderID uuid.UUID, p OrderPayment) (OrderSnapshot, error)
	// SetPaymentMethod changes how a DRAFT order is paid ("cod", or a provider / wallet name, which makes it
	// prepaid); 422 order_not_draft otherwise. Used when a shopper falls back from an online payment to cash on
	// delivery.
	SetPaymentMethod(ctx context.Context, tenantID, orderID uuid.UUID, method, reason string) (OrderSnapshot, error)
}
