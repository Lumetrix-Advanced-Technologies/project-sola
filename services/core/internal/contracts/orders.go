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
	// Marketplace is set on orders imported from a connected channel (channel "marketplace", ADR-0025 §2).
	// Added 2026-12-04 by sales for connect (additive).
	Marketplace *MarketplaceRef `json:"marketplace,omitempty"`
	// POSSaleID is the owlERP POS sale (pos.sales) a counter order was rung up as. With channel ChannelPOS it makes the
	// order a counter sale: handed over at the counter (no delivery charge, no shipping address, the phone optional) and
	// walked to delivered by pos itself. Set only through the Orders port (the sales API drops it). Added 2026-12-25 by
	// sales for pos (public beta, track B3; additive).
	POSSaleID *uuid.UUID `json:"pos_sale_id,omitempty"`
}

// MarketplaceRef identifies where a marketplace order came from. (Connection, ExternalOrderID) is unique per
// tenant: importing the same channel order twice returns the first order (Orders.ImportOrder).
type MarketplaceRef struct {
	ConnectionID    uuid.UUID `json:"connection_id"`
	Platform        string    `json:"platform"` // commerce platform id: shopify, daraz, amazon, ...
	ExternalOrderID string    `json:"external_order_id"`
	ExternalNumber  string    `json:"external_number,omitempty"`
	// PlatformCollected: the channel collects the buyer's money and pays the merchant out; owletly records it and
	// never holds it (D-587, D-742). Such orders are never cash on delivery for the merchant's courier.
	PlatformCollected bool `json:"platform_collected"`
	// FulfilledByChannel: the channel ships the order itself (Daraz logistics, Amazon FBA); owletly books no courier,
	// and the merchant cannot move it to dispatched (409 channel_fulfilled): the channel's status sync does.
	FulfilledByChannel bool `json:"fulfilled_by_channel"`
	// PaymentMethod is how the buyer pays the CHANNEL (added 2026-12-05): "cod" = the channel collects cash on
	// delivery (a Daraz COD order), otherwise the channel's gateway or method name. With PlatformCollected the
	// merchant is owed nothing by the buyer (sales due_minor 0): the channel owes it (channel_due_minor) and pays it
	// out through the connection's clearing account.
	PaymentMethod string `json:"payment_method,omitempty"`
	// ShippingTaxMinor is the part of an inclusive channel tax that could not sit in the items and was taken out of
	// the shipping price (added 2026-12-05, sales importOrder): the order is then kept tax-exclusive — the whole tax
	// on top of the lines and the shipping net of it — so the total and the tax equal the channel's. 0 otherwise.
	ShippingTaxMinor int64 `json:"shipping_tax_minor,omitempty"`
	// ChannelRemittedTaxMinor is tax the channel charged the buyer and remits itself (Amazon marketplace facilitator,
	// ImportOrderInput.TaxRemittedByChannel; added 2026-12-05): recorded for reference, outside the order's amounts.
	ChannelRemittedTaxMinor int64 `json:"channel_remitted_tax_minor,omitempty"`
	// NoticeVersion is the Owletly shopper fraud-check notice version the channel's checkout showed the buyer (added
	// 2026-12-25, beta D1 / D-1686): the merchant's own WooCommerce shop with Owletly's snippet writes it on the order
	// (meta _owletly_network_notice_version). "" = no record; shield then keeps the order merchant-local.
	NoticeVersion string `json:"notice_version,omitempty" ts:"-"`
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
	// DeliveryMethod is how the order reaches the customer: DeliveryShip ("" = ship) or DeliveryPickup (the customer
	// collects it; no delivery charge, no shipping address needed). Pickup exists only under the merchant shipping
	// model of a non-Bangladeshi workspace whose shipping settings offer it (422 pickup_unavailable otherwise).
	// Additive 2026-12-18 (BUG-0490).
	DeliveryMethod string `json:"delivery_method,omitempty"`
	// BranchID is the branch (contracts.Branches) the order is taken for; nil = the workspace's default branch.
	// Lines that name no warehouse ship from the branch's default warehouse when the branch is not the default one.
	// Additive 2026-12-23 (public beta, track B1).
	BranchID *uuid.UUID `json:"branch_id,omitempty"`
	// AllowNegativeStock reserves a counter sale (ChannelPOS with Source.POSSaleID) past the stock on hand
	// (ReserveRequest.AllowNegative): the register sells past its stock and pos flags the sale oversold (D-1680).
	// Ignored on every other order. Additive 2026-12-25 (public beta, track B3).
	AllowNegativeStock bool `json:"allow_negative_stock,omitempty"`
	// PricedAt prices a counter sale (ChannelPOS with Source.POSSaleID) at the instant it was sold rather than now:
	// a till's offline sale replayed later is priced as the till showed it (an Eid price that began in between does
	// not refuse it as price_changed). pos bounds it by the sale's session and its max_offline_hours; sales prices an
	// instant ahead of now or more than 30 days back at now; nil = now. Ignored on every other order.
	// Additive 2026-12-25 (public beta, track B4).
	PricedAt *time.Time `json:"priced_at,omitempty"`
}

// DeliveryMethod is one of the constants below.
type DeliveryMethod = string

// Delivery methods (CreateOrderInput.DeliveryMethod, OrderSnapshot.DeliveryMethod). Added 2026-12-18 (BUG-0490).
const (
	DeliveryShip   DeliveryMethod = "ship"   // shipped to the shipping address (every Bangladeshi order)
	DeliveryPickup DeliveryMethod = "pickup" // collected by the customer (merchant shipping with pickup on)
)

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
	Base   money.Amount `json:"base" ts:"{ minor: number; currency: string }"`
	Amount money.Amount `json:"amount" ts:"{ minor: number; currency: string }"`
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
	// Held is advance money shield holds to refund (a late, duplicate or mismatching payment, net of its refunds):
	// received, but owed back to the shopper, so Paid and Due leave it out until shield reinstates it. Additive
	// 2026-12-18 (BUG-1009); zero for every order without such a payment.
	Held money.Amount `json:"held"`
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
	// HasPreOrder: a line is a pre-order (no stock to ship yet; never reserved). Added 2026-12-12 by sales for
	// shield's ready-to-ship check (Bangladesh: DCOG 2021 ৩.২.১০, at most 10 % of the price in advance; BUG-0502).
	// Also set on a marketplace import recorded oversold, until its stock is reserved (2026-12-18, BUG-1014).
	HasPreOrder bool `json:"has_pre_order,omitempty"`
	// DeliveryMethod: DeliveryShip or DeliveryPickup. Added 2026-12-18 by sales (BUG-0490).
	DeliveryMethod string `json:"delivery_method,omitempty"`
	// BranchID is the branch the order belongs to (stock's branch dimension; every order has one). Added 2026-12-23
	// by sales (public beta, track B1).
	BranchID uuid.UUID `json:"branch_id"`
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

	// Added by sales 2026-12-04 for connect (additive; ADR-0025 §2).

	// ImportOrder records an order placed on a connected channel, idempotently per (Source.ConnectionID,
	// Source.ExternalOrderID): a second import returns the first order with Created=false and changes nothing.
	// The channel's prices are kept as sold (no catalog re-quote, no price_changed), the order gets channel
	// "marketplace", skips COD verification (the channel verified the buyer) and lands in ready_for_dispatch with
	// its stock reserved. When the stock cannot be reserved the order is STILL recorded (the channel sold it) with
	// no reservation and Oversold lists its stock-tracked products, so the caller runs its oversell guard.
	// Payment, when set, is the money the channel already collected (recorded idempotently by its DedupeKey).
	ImportOrder(ctx context.Context, tenantID uuid.UUID, in ImportOrderInput) (ImportOrderResult, error)
}

// MarketplaceReservations is provided by sales for connect (added 2026-12-07, P2g NEW-10; separate port, additive):
// ReserveImportedOrder holds stock now for an imported order that was recorded without a reservation (it lost the
// race for the last unit at import, then won the deterministic tie-break). Idempotent; ErrInsufficientStock-style
// 409 when the stock is still not there; 409 order_not_open after dispatch or cancellation.
type MarketplaceReservations interface {
	ReserveImportedOrder(ctx context.Context, tenantID, orderID uuid.UUID) (OrderSnapshot, error)
}

// OrderDelivery is provided by sales for shield (added 2026-12-18, BUG-1010; a separate port so existing Orders fakes
// are unaffected). MarkDelivered is Transition(→ delivered) recording what the courier actually collected
// (codCollectedMinor, the parcel's cod_collected_minor) as the order's cod_collected_minor, which books posts as the
// COD collection and shield.parcel.settled later credits to the courier receivable; capped at the order total, and
// ignored for a platform-collected marketplace order (the channel collects). nil = sales' own due (total − paid), as
// Transition does. Moving a delivered order again is a no-op: the amount recorded first stays.
type OrderDelivery interface {
	MarkDelivered(ctx context.Context, tenantID, orderID uuid.UUID, codCollectedMinor *int64, reason string) (OrderSnapshot, error)
}

// ShippingPolicy is how a workspace charges delivery, as sales prices it (Shipping port).
type ShippingPolicy struct {
	// Model is the workspace's country-pack delivery model: countrypack.DeliveryBDZones (inside / outside Dhaka,
	// operator-set) or countrypack.DeliveryMerchantShipping (the fields below, set by the merchant).
	Model    string `json:"model"`
	Country  string `json:"country"`  // the workspace's country (ISO 3166-1 alpha-2)
	Currency string `json:"currency"` // the workspace's operating currency: the amounts below are in it
	// FlatRate is the shipping charge per order (merchant shipping); zero = free shipping.
	FlatRate money.Amount `json:"flat_rate"`
	// FreeOver: shipping is free once the items total after discounts reaches it; zero = no threshold.
	FreeOver money.Amount `json:"free_over"`
	// Pickup: the customer may collect the order instead (no charge); PickupInstructions say where and when.
	Pickup             bool   `json:"pickup"`
	PickupInstructions string `json:"pickup_instructions,omitempty"`
	// ShipTo are the countries the merchant ships to (its own country by default), sorted, own country first.
	ShipTo []string `json:"ship_to"`
}

// Shipping is provided by sales for checkout (added 2026-12-18, BUG-0490; a separate port so existing Orders fakes
// are unaffected): the delivery policy the checkout page offers and validates against (countries shipped to, pickup).
// The charge itself always comes from QuoteOrder.
type Shipping interface {
	ShippingPolicy(ctx context.Context, tenantID uuid.UUID) (ShippingPolicy, error)
}

// ImportLine is one line of a marketplace order, as sold on the channel.
type ImportLine struct {
	ProductID   uuid.UUID    `json:"product_id"` // the owletly product (a variant, or a standalone product)
	Qty         qty.Qty      `json:"qty"`
	UnitPrice   money.Amount `json:"unit_price"` // the channel's price (tax as the workspace prices: inclusive by default)
	Discount    money.Amount `json:"discount"`   // total line discount
	WarehouseID *uuid.UUID   `json:"warehouse_id,omitempty"`
	Note        string       `json:"note,omitempty"`
	// ChannelHeld (added 2026-12-07 by connect, additive; P2l NEW-23): the channel ships this line from stock it
	// holds itself (Amazon FBA, Daraz FBD). Sales records the line without tracking it: it never reserves or moves
	// the merchant's own stock (connect tracks the channel's stock separately).
	ChannelHeld bool `json:"channel_held,omitempty"`
}

// ImportOrderInput is a marketplace order to record (Orders.ImportOrder).
type ImportOrderInput struct {
	Source          MarketplaceRef `json:"source"`
	ContactID       *uuid.UUID     `json:"contact_id,omitempty"`
	Customer        Customer       `json:"customer"`         // phone optional (channels may withhold it)
	ShippingAddress Address        `json:"shipping_address"` // may be incomplete for channel-fulfilled orders
	Lines           []ImportLine   `json:"lines"`
	Currency        string         `json:"currency"`
	DeliveryFee     money.Amount   `json:"delivery_fee"` // what the buyer paid for shipping
	Discount        money.Amount   `json:"discount"`     // order-level discount
	Notes           string         `json:"notes,omitempty"`
	PlacedAt        time.Time      `json:"placed_at"`
	// Payment is money the channel already collected (Kind prepaid, Method = the platform). nil = none yet.
	Payment *OrderPayment `json:"payment,omitempty"`
	// Tax is the tax the channel charged the buyer (added 2026-12-04, additive). Zero = the channel reported none:
	// the workspace's own tax rates apply to the channel prices (inclusive). Positive = the channel's tax is kept as
	// charged: allocated over the lines (proportionally to their amounts after discounts) and recorded as the
	// order's tax lines, so the order total equals the channel total.
	Tax money.Amount `json:"tax"`
	// TaxInclusive: the line prices already contain Tax (lines − discount + delivery = total). false = Tax is added on
	// top (tax-exclusive channels such as US Shopify stores).
	TaxInclusive bool `json:"tax_inclusive"`
	// TaxRemittedByChannel (added 2026-12-05, additive): the channel collects and remits the tax on this order itself
	// (Amazon marketplace facilitator / deemed supplier). The amounts are net of it and none of it is the
	// workspace's tax: every line is untaxed (0 bp, code CHANNEL_REMITTED) instead of carrying the workspace's rates.
	// Tax must be zero; Source.ChannelRemittedTaxMinor records the amount.
	TaxRemittedByChannel bool `json:"tax_remitted_by_channel,omitempty"`
}

// OrderRedaction is provided by sales (added 2026-12-04 for connect's privacy requests; a separate port so existing
// Orders fakes are unaffected): the customer data of specific orders is erased (name, phone, email, address and
// notes), at once for finished orders and when they reach a final status for orders still in flight (the courier
// needs the address). Lines, amounts and statuses stay (books).
type OrderRedaction interface {
	// RedactOrders returns how many orders were erased now and how many are scheduled. Idempotent.
	RedactOrders(ctx context.Context, tenantID uuid.UUID, orderIDs []uuid.UUID, reason string) (erased, scheduled int, err error)
}

// MarketplaceOrderReducer is provided by sales (added 2026-12-05 for connect; a separate port so existing Orders
// fakes are unaffected). A channel lowered an imported order before it was dispatched: items cancelled on the
// channel (a Daraz item cancelled while the rest still ships), an order edited or partly refunded on the channel.
type MarketplaceOrderReducer interface {
	// ReduceImportedOrder brings a marketplace order that is not dispatched yet down to what the channel still sells:
	// each line drops to the channel's live quantity of its product (lines the channel cancelled leave; quantities
	// never rise; line discounts and the channel's tax shrink in proportion) and the total to Total (what is still
	// above it becomes order discount). The stock of the removed quantities is released (the order's reservation is
	// made again, without expiry). Idempotent: an order already at or under Total with no line above the channel's
	// quantity is returned unchanged. 409 not_editable once the order is dispatched (books credits it instead).
	ReduceImportedOrder(ctx context.Context, tenantID, orderID uuid.UUID, in ReduceImportInput) (OrderSnapshot, error)
}

// ReduceImportInput is what the channel still sells.
type ReduceImportInput struct {
	// Lines are the channel's live lines by product (quantities of one product are summed). nil = the lines stay.
	Lines []ReduceLine `json:"lines,omitempty"`
	// Total is what the channel still sells the order for (the order currency); zero = no total change.
	Total  money.Amount `json:"total"`
	Reason string       `json:"reason,omitempty"`
}

// ReduceLine is one product's live quantity on the channel.
type ReduceLine struct {
	ProductID uuid.UUID `json:"product_id"`
	Qty       qty.Qty   `json:"qty"`
}

// ImportOrderResult is the outcome of Orders.ImportOrder.
type ImportOrderResult struct {
	Order   OrderSnapshot `json:"order"`
	Created bool          `json:"created"`
	// Oversold lists the stock-tracked products of an order whose stock could not be reserved (oversell).
	Oversold []uuid.UUID `json:"oversold,omitempty"`
}
