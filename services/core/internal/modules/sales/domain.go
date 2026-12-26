package sales

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// ModuleID is the sales module id.
const ModuleID = "sales"

// Permissions (manifest; "sales.read" is granted to the viewer role).
const (
	PermRead            = "sales.read"
	PermOrderManage     = "sales.order.manage"
	PermOrderTransition = "sales.order.transition"
	PermReturnManage    = "sales.return.manage"
)

// Flags.
const (
	FlagReturns  = "sales.returns"
	FlagVouchers = "sales.vouchers"
)

// Actions.
const (
	ActionCancelStale     = "sales.cancel_stale_orders"
	ActionRecalculate     = "sales.recalculate_order"
	ActionForceTransition = "sales.force_transition"
)

// Job kinds.
const (
	JobStaleSweep = "sales.stale_sweep" // per tenant, self-rescheduling hourly chain (see jobs.go)
)

// Event types published by sales (event-catalog §3.5, D-047). Status events
// are contracts.OrderStatus.EventType() ("sales.order.<status>").
const (
	EventOrderCreated         = "sales.order.created"
	EventOrderAmended         = "sales.order.amended"
	EventOrderTrackingAttach  = "sales.order.tracking_attached"
	EventReturnRequested      = "sales.return.requested"
	EventReturnReceived       = "sales.return.received"
	EventReturnRefunded       = "sales.return.refunded"
	EventReturnRejected       = "sales.return.rejected"
	eventPayloadVersion       = 1
	maxEventLines             = 100       // event-catalog §3.5: larger orders carry lines_truncated
	maxEventBytes             = 56 * 1024 // event-catalog §2 rule 8: hard limit 64 KiB (headroom for the envelope)
	pepperVersion             = 1         // platform has no pepper versioning yet (reported)
	reservationRefOrderPrefix = "order:"
)

// Consumed event types.
const (
	EvBooksInvoiceIssued    = "books.invoice.issued"
	EvBooksPaymentRecorded  = "books.payment.recorded"
	EvShieldAdvancePaid     = "shield.advance_fee.paid"
	EvShieldAdvanceAllocate = "shield.advance_fee.allocated" // a held advance reinstated: it counts as paid (BUG-1009)
	EvShieldAdvanceExpired  = "shield.advance_fee.expired"
	EvShieldParcelStatus    = "shield.parcel.status_changed"
	EvShieldAssessment      = "shield.assessment.completed"
	EvStockReservationExpir = "stock.reservation.expired"
	EvCRMContactMerged      = "crm.contact.merged"
	EvCRMContactArchived    = "crm.contact.archived" // reason "erasure": data-subject request (security.md §6.5)
	EvOpsModuleEnabled      = "ops.module.enabled"
	EvOpsModuleDisabled     = "ops.module.disabled"
)

// Payment methods stored on orders (spec: cod | prepaid | partial).
const (
	PayCOD     = "cod"
	PayPrepaid = "prepaid"
	PayPartial = "partial"
)

// DeliveryZone is one of the constants below.
type DeliveryZone = string

// Delivery zones (orders.delivery_zone). The Dhaka zones price a Bangladeshi workspace's orders; shipping and pickup
// those of a workspace under merchant shipping (outside Bangladesh, BUG-0490): pickup is the customer's choice, kept
// on every re-price, and is what OrderSnapshot.DeliveryMethod reports.
const (
	ZoneInsideDhaka  DeliveryZone = "inside_dhaka"
	ZoneOutsideDhaka DeliveryZone = "outside_dhaka"
	ZoneShipping     DeliveryZone = "shipping" // the merchant's flat rate (or free over its threshold)
	ZonePickup       DeliveryZone = "pickup"   // collected by the customer: no delivery charge, no shipping address needed
)

// ReservationStatus is one of the reservation states mirrored on the order below.
type ReservationStatus = string

// Reservation states mirrored on the order.
const (
	ResNone      ReservationStatus = "none"
	ResActive    ReservationStatus = "active"
	ResCommitted ReservationStatus = "committed"
	ResReleased  ReservationStatus = "released"
	ResExpired   ReservationStatus = "expired"
	ResAdopted   ReservationStatus = "adopted" // an existing reservation (live lock) taken over by the order
)

// Verification modes (setting verification_mode).
const (
	VerifyShield      = "shield"       // wait for shield (auto-approve if no Risk provider is registered)
	VerifyAutoApprove = "auto_approve" // pending_verification → ready_for_dispatch immediately
	VerifyManual      = "manual"       // staff verify by hand
)

// Return states and origins.
const (
	ReturnRequested = "requested"
	ReturnReceived  = "received"
	ReturnRefunded  = "refunded"
	ReturnRejected  = "rejected"

	ReturnOriginCustomer = "customer"
	ReturnOriginCourier  = "courier"
)

// returnTransitions is the return state machine.
var returnTransitions = map[string][]string{
	ReturnRequested: {ReturnReceived, ReturnRejected},
	ReturnReceived:  {ReturnRefunded},
	ReturnRefunded:  {},
	ReturnRejected:  {},
}

func canReturnTransition(from, to string) bool { return slices.Contains(returnTransitions[from], to) }

// Source links an order to where it was taken (stored as jsonb). It is the
// contract OrderSource plus campaign_id (pulse attribution).
type Source struct {
	ConversationID string     `json:"conversation_id,omitempty"`
	LiveSessionID  *uuid.UUID `json:"live_session_id,omitempty" ts:"null"`
	CheckoutLinkID *uuid.UUID `json:"checkout_link_id,omitempty" ts:"null"`
	AdID           string     `json:"ad_id,omitempty"`
	CampaignID     string     `json:"campaign_id,omitempty"`
	PostID         string     `json:"post_id,omitempty"`
	// Marketplace: the connected channel an imported order came from (owletly connect, marketplace.go).
	Marketplace *contracts.MarketplaceRef `json:"marketplace,omitempty"`
	// POSSaleID: the owlERP POS sale a counter order was rung up as (channel pos; set through the Orders port only).
	POSSaleID *uuid.UUID `json:"pos_sale_id,omitempty" ts:"-"`

	// extra / marketplaceExtra keep the keys this build does not know (written by a newer build during a rolling
	// deploy) so re-saving an order never drops them (source_json.go).
	extra            map[string]json.RawMessage
	marketplaceExtra map[string]json.RawMessage
}

func sourceFromContract(s contracts.OrderSource) Source {
	return Source{ConversationID: s.ConversationID, LiveSessionID: s.LiveSessionID, CheckoutLinkID: s.CheckoutLinkID,
		AdID: s.AdID, PostID: s.PostID, Marketplace: s.Marketplace, POSSaleID: s.POSSaleID}
}

func (s Source) contract() contracts.OrderSource {
	return contracts.OrderSource{ConversationID: s.ConversationID, LiveSessionID: s.LiveSessionID,
		CheckoutLinkID: s.CheckoutLinkID, AdID: s.AdID, PostID: s.PostID, Marketplace: s.Marketplace, POSSaleID: s.POSSaleID}
}

// Line is a priced order line (API read model).
type Line struct {
	ID                 uuid.UUID         `json:"id"`
	Position           int               `json:"position"`
	ProductID          uuid.UUID         `json:"product_id"`
	ParentProductID    *uuid.UUID        `json:"parent_product_id"` // set when product_id is a variant of a template product
	SKU                string            `json:"sku"`
	Name               string            `json:"name"`
	Attributes         map[string]string `json:"attributes"`
	Qty                qty.Qty           `json:"qty"`
	Currency           string            `json:"currency"`
	UnitPriceMinor     int64             `json:"unit_price_minor"`
	UnitCostMinor      *int64            `json:"unit_cost_minor"`
	DiscountMinor      int64             `json:"discount_minor"`
	OrderDiscountMinor int64             `json:"order_discount_minor"`
	TaxRateBP          int64             `json:"tax_rate_bp"`
	TaxRuleCode        string            `json:"tax_rule_code"`
	TaxMinor           int64             `json:"tax_minor"`
	AmountMinor        int64             `json:"amount_minor"`
	LineTotalMinor     int64             `json:"line_total_minor"`
	PriceRule          string            `json:"price_rule"`
	PreOrder           bool              `json:"pre_order"`
	Tracked            bool              `json:"tracked"`
	WarehouseID        *uuid.UUID        `json:"warehouse_id"`
	Note               string            `json:"note"`
}

// StatusChange is one row of the order status history.
type StatusChange struct {
	ID         uuid.UUID              `json:"id"`
	FromStatus *contracts.OrderStatus `json:"from_status"`
	ToStatus   contracts.OrderStatus  `json:"to_status"`
	Reason     string                 `json:"reason"`
	ActorType  string                 `json:"actor_type"`
	ActorID    string                 `json:"actor_id"`
	ActorName  string                 `json:"actor_name"`
	Forced     bool                   `json:"forced"`
	At         time.Time              `json:"at"`
}

// TaxSummary aggregates VAT by rate (API shape of contracts.TaxLine).
type TaxSummary struct {
	Code      string `json:"code"`
	RateBP    int64  `json:"rate_bp"`
	BaseMinor int64  `json:"base_minor"`
	TaxMinor  int64  `json:"tax_minor"`
}

// Order is the API read model of an order.
type Order struct {
	ID                          uuid.UUID             `json:"id"`
	Number                      string                `json:"number"`
	Status                      contracts.OrderStatus `json:"status"`
	StatusReason                string                `json:"status_reason"`
	Channel                     contracts.Channel     `json:"channel"`
	BranchID                    uuid.UUID             `json:"branch_id"` // the branch the order was taken for (stock.branches, beta B1)
	ContactID                   *uuid.UUID            `json:"contact_id"`
	Customer                    contracts.Customer    `json:"customer"`
	ShippingAddress             contracts.Address     `json:"shipping_address"`
	DeliveryZone                DeliveryZone          `json:"delivery_zone"`
	PaymentMethod               string                `json:"payment_method" ts:"PaymentMethod"`
	PaymentProvider             string                `json:"payment_provider"`
	Currency                    string                `json:"currency"`
	VATInclusive                bool                  `json:"vat_inclusive"`
	ItemsTotalMinor             int64                 `json:"items_total_minor"`
	SubtotalMinor               int64                 `json:"subtotal_minor"`
	DiscountMinor               int64                 `json:"discount_minor"`
	ManualDiscountMinor         int64                 `json:"manual_discount_minor"`
	VoucherDiscountMinor        int64                 `json:"voucher_discount_minor"`
	DeliveryChargeMinor         int64                 `json:"delivery_charge_minor"`
	DeliveryChargeOverrideMinor *int64                `json:"delivery_charge_override_minor"`
	TaxMinor                    int64                 `json:"tax_minor"`
	TotalMinor                  int64                 `json:"total_minor"`
	AdvancePaidMinor            int64                 `json:"advance_paid_minor"`
	PaidMinor                   int64                 `json:"paid_minor"`
	HeldMinor                   int64                 `json:"held_minor" ts:"?"` // advance shield holds to refund, left out of paid (BUG-1009)
	DueMinor                    int64                 `json:"due_minor"`         // still to collect from the customer (amountDue)
	RefundDueMinor              int64                 `json:"refund_due_minor"`  // money held that the outcome does not justify (refundDue)
	ChannelDueMinor             int64                 `json:"channel_due_minor"` // owed by the channel for a platform-collected marketplace order (channelDue)
	CODCollectedMinor           int64                 `json:"cod_collected_minor"`
	// CODPaidMinor is the part of CODCollectedMinor already in PaidMinor: books' echo of the courier's COD collection
	// (books.payment.recorded, method cod_courier), net of its refunds. The due subtracts only the rest (BUG-1084).
	CODPaidMinor       int64                   `json:"cod_paid_minor" ts:"?"`
	Taxes              []TaxSummary            `json:"taxes"`
	RiskScore          *int                    `json:"risk_score"`
	RiskDecision       string                  `json:"risk_decision"`
	RiskAssessmentID   *uuid.UUID              `json:"risk_assessment_id"`
	Courier            string                  `json:"courier"`
	TrackingID         string                  `json:"tracking_id"`
	ReservationRef     string                  `json:"reservation_ref"`
	ReservationStatus  ReservationStatus       `json:"reservation_status"`
	Source             Source                  `json:"source"`
	VoucherApplied     bool                    `json:"voucher_applied"`
	VoucherCode        string                  `json:"voucher_code,omitempty"` // shown to staff only (API), never in events
	VoucherRedeemed    bool                    `json:"voucher_redeemed"`
	GiftProductID      *uuid.UUID              `json:"gift_product_id"`
	InvoiceID          *uuid.UUID              `json:"invoice_id"`
	InvoiceNumber      string                  `json:"invoice_number"`
	Notes              string                  `json:"notes"`
	HasPreOrder        bool                    `json:"has_pre_order"`
	CancelReason       string                  `json:"cancel_reason"`
	Seeded             bool                    `json:"seeded"`
	PIIErasedAt        *time.Time              `json:"pii_erased_at"` // customer data erased (data-subject request)
	ConfirmedAt        *time.Time              `json:"confirmed_at"`
	ReadyAt            *time.Time              `json:"ready_at"`
	DispatchedAt       *time.Time              `json:"dispatched_at"`
	DeliveredAt        *time.Time              `json:"delivered_at"`
	RefusedAt          *time.Time              `json:"refused_at"`
	ReturnedAt         *time.Time              `json:"returned_at"`
	CancelledAt        *time.Time              `json:"cancelled_at"`
	CreatedAt          time.Time               `json:"created_at"`
	UpdatedAt          time.Time               `json:"updated_at"`
	Version            int                     `json:"version"`
	AllowedTransitions []contracts.OrderStatus `json:"allowed_transitions"`
	Lines              []Line                  `json:"lines"`
	History            []StatusChange          `json:"history,omitempty"`

	idempotencyKey      string
	riskAssessedAt      *time.Time
	erasureRequestedAt  *time.Time // crm erasure arrived while in flight: erase on the terminal transition
	voucherFreeDelivery bool
	seeding             bool   // the demo seed is walking this order (transitionOpts.Seeding)
	seedLive            bool   // demo seed: this step publishes its event (transitionOpts.SeedLive)
	seedHold            bool   // demo seed: open order, reserve stock on confirm (transitionOpts.SeedHold)
	courierCOD          *int64 // → delivered: what the courier collected (transitionOpts.CODCollected, BUG-1010)
	allowNegative       bool   // a counter sale of a register selling past its stock: reserved with AllowNegative (B3)
	trainingOptIn       bool   // the workspace was opted in to the training-data programme as the order was taken (beta D5)
}

// counterSale reports an owlERP POS counter sale (channel pos rung up as a pos sale, contracts.OrderSource.POSSaleID):
// paid and handed over at the counter, so it has no delivery charge, needs neither a shipping address nor a phone, and
// is approved at confirmation whatever verification_mode says (there is no COD risk to verify).
func (o *Order) counterSale() bool {
	return o.Channel == contracts.ChannelPOS && o.Source.POSSaleID != nil
}

// amountDue is what is still to be collected from the customer (the COD amount while the order is open):
//
//   - refused, returned, cancelled: 0 — the order will never be collected (E2E 2026-12-01: refused orders still
//     showed the whole total as due); money already held is refundDue, not a negative due;
//   - delivered: what neither the prepayment nor the courier's COD collection covered (normally 0); codCollected is
//     the part of the collection not yet recorded as a payment: once books posts the collection its echo is in paid
//     (books.payment.recorded, method cod_courier), and subtracting the whole collection again made a partial
//     collection's rest vanish (BUG-1084: total 2,570, advance 120, collected 2,000 showed due 0 instead of 450);
//   - otherwise: total − paid.
//
// paid is net of refunds (paymentTotals). The snapshot's Totals.Due and every event's due_minor use this.
func amountDue(status contracts.OrderStatus, total, paid, codCollected int64) int64 {
	switch status {
	case contracts.StatusRefused, contracts.StatusReturned, contracts.StatusCancelled:
		return 0
	case contracts.StatusDelivered:
		return max(total-paid-codCollected, 0)
	}
	return max(total-paid, 0)
}

// refundDue is money held for an order beyond what its outcome justifies, i.e. what the merchant owes the customer
// back: everything still held for an order closed without delivery (books' advance_on_refusal / advance_on_cancel
// may retain an advance fee as income — that is an accounting policy, the customer-facing figure stays here), and
// any overpayment otherwise (e.g. two online attempts both paid). Refunds recorded on the order (online refunds,
// lost chargebacks) reduce it, so it reaches 0 once the money went back. The courier's COD collection is not added
// for delivered orders: books records it as a payment of the order (books.payment.recorded → paid), so paid already
// contains it once books processed the delivery, and before that the order is simply not overpaid.
func refundDue(status contracts.OrderStatus, total, paid, _ int64) int64 {
	switch status {
	case contracts.StatusRefused, contracts.StatusReturned, contracts.StatusCancelled:
		return max(paid, 0)
	}
	return max(paid-total, 0)
}

// buyerDue is what is still to be collected from the buyer by the merchant (the snapshot's Totals.Due, events'
// due_minor, the courier's COD amount). A channel that collects the money (source.marketplace.platform_collected:
// Shopify Payments, every Daraz order — cash on delivery included — Amazon, Whop) is paid by the buyer, not the
// merchant: nothing is due from the buyer (2026-12-05: Daraz COD orders showed "prepaid" and "to collect" at once).
func (o *Order) buyerDue() int64 {
	if o.platformCollected() {
		return 0
	}
	return amountDue(o.Status, o.TotalMinor, o.PaidMinor, max(o.CODCollectedMinor-o.CODPaidMinor, 0))
}

// channelDue is what the channel owes for a platform-collected order: its total while the order stands (open or
// delivered), 0 once cancelled, refused or returned (the channel then owes nothing; a refund it already paid the
// buyer is booked by connect). Whether a payout already settled it is connect's (order link settlement).
func (o *Order) channelDue() int64 {
	if !o.platformCollected() {
		return 0
	}
	return amountDue(o.Status, o.TotalMinor, 0, 0)
}

// awaitingStock reports a confirmed marketplace import that holds no reservation for its stock-tracked lines: recorded
// oversold, or its stock not won again when the channel lowered it. Nothing is held to ship it, so, like a pre-order,
// it is not ready to ship (shield's not-ready cap; Bangladesh: DCOG ৩.২.১০) until ReserveImportedOrder holds the stock.
func (o *Order) awaitingStock() bool {
	return o.Source.Marketplace != nil && o.ConfirmedAt != nil && o.Status.PreDispatch() &&
		o.ReservationStatus == ResNone && len(reserveLines(o)) > 0
}

// syncPreOrder sets HasPreOrder from the loaded lines and the reservation: a pre-order line, or a marketplace import
// awaiting its stock (BUG-1014: a re-price set it from the lines only, so an oversold import read as ready to ship
// again after an address edit or a channel reduction). HasPreOrder is stored because it is read without the lines:
// every change of the lines or of the reservation calls this with the lines loaded.
func (o *Order) syncPreOrder() {
	o.HasPreOrder = o.awaitingStock()
	for _, l := range o.Lines {
		o.HasPreOrder = o.HasPreOrder || l.PreOrder
	}
}

// finalize computes derived fields after loading.
func (o *Order) finalize() {
	o.DueMinor = o.buyerDue()
	o.ChannelDueMinor = o.channelDue()
	o.RefundDueMinor = refundDue(o.Status, o.TotalMinor, o.PaidMinor, o.CODCollectedMinor)
	if o.platformCollected() {
		// the channel that collected the buyer's money pays it back itself (connect books that refund); the merchant
		// never owes the buyer a refund for such an order (2026-12-05 review: a Daraz order returned with its money
		// refunded by Daraz told the merchant to pay the whole total back)
		o.RefundDueMinor = 0
	}
	o.VoucherApplied = o.VoucherCode != ""
	o.AllowedTransitions = append([]contracts.OrderStatus{}, contracts.AllowedTransitions[o.Status]...)
	if o.Lines == nil {
		o.Lines = []Line{}
	}
	o.Taxes = taxSummary(o.Lines, o.VATInclusive)
}

// ReturnLine is one returned order line.
type ReturnLine struct {
	ID          uuid.UUID `json:"id"`
	OrderLineID uuid.UUID `json:"order_line_id"`
	ProductID   uuid.UUID `json:"product_id"`
	SKU         string    `json:"sku"`
	Name        string    `json:"name"`
	Qty         qty.Qty   `json:"qty"`
	RefundMinor int64     `json:"refund_minor"`
}

// Return is a customer RMA or a courier return.
type Return struct {
	ID              uuid.UUID    `json:"id"`
	Number          string       `json:"number"`
	OrderID         uuid.UUID    `json:"order_id"`
	OrderNumber     string       `json:"order_number"`
	BranchID        uuid.UUID    `json:"branch_id"` // the order's branch (B2: branch-scoped callers see only their own)
	State           string       `json:"state"`
	Origin          string       `json:"origin"`
	Reason          string       `json:"reason"`
	Restock         bool         `json:"restock"`
	Currency        string       `json:"currency"`
	RefundMinor     int64        `json:"refund_minor"`
	Notes           string       `json:"notes"`
	RejectionReason string       `json:"rejection_reason"`
	RequestedAt     time.Time    `json:"requested_at"`
	ReceivedAt      *time.Time   `json:"received_at"`
	RefundedAt      *time.Time   `json:"refunded_at"`
	RejectedAt      *time.Time   `json:"rejected_at"`
	CreatedAt       time.Time    `json:"created_at"`
	UpdatedAt       time.Time    `json:"updated_at"`
	Version         int          `json:"version"`
	AllowedStates   []string     `json:"allowed_states"`
	Lines           []ReturnLine `json:"lines"`
}

func (r *Return) finalize() {
	r.AllowedStates = append([]string{}, returnTransitions[r.State]...)
	if r.Lines == nil {
		r.Lines = []ReturnLine{}
	}
}

// --- errors ------------------------------------------------------------------------

var (
	errVersionConflict = apperr.Conflict("version_conflict", "the order was changed by someone else; reload and retry")
	errNotDraft        = apperr.Unprocessable("order_not_draft", "only draft orders can be edited this way")
	errNotEditable     = apperr.Unprocessable("order_not_editable", "the order can no longer be edited (already dispatched or closed)")
	errVouchersOff     = apperr.Unprocessable("vouchers_unavailable", "vouchers are not available for this workspace")
	errReturnsOff      = apperr.Unprocessable("returns_disabled", "returns are disabled for this workspace (flag sales.returns)")
)

func isNotFound(err error) bool { return apperr.IsNotFound(err) }

// apperr409 reports a conflict (e.g. the order moved on meanwhile).
func apperr409(err error) bool { return err != nil && apperr.IsConflict(err) }

func fieldErr(field, code, msg string) *apperr.Error {
	return apperr.Invalid(msg, apperr.Field(field, code, msg))
}

// voucherError maps typed play errors to 422 problem codes.
func voucherError(err error) error {
	for _, s := range []error{contracts.ErrVoucherNotFound, contracts.ErrVoucherExpired, contracts.ErrVoucherUsed,
		contracts.ErrVoucherMinOrder, contracts.ErrVoucherWrongContact} {
		if errors.Is(err, s) || strings.Contains(err.Error(), s.Error()) {
			return apperr.Unprocessable(s.Error(), voucherMessage(s)).Wrap(err)
		}
	}
	if _, ok := apperr.As(err); ok {
		return err
	}
	return apperr.Unavailable("vouchers_unavailable", "voucher service failed").Wrap(err)
}

func voucherMessage(e error) string {
	switch e {
	case contracts.ErrVoucherNotFound:
		return "voucher code not found"
	case contracts.ErrVoucherExpired:
		return "voucher has expired"
	case contracts.ErrVoucherUsed:
		return "voucher was already used"
	case contracts.ErrVoucherMinOrder:
		return "order total is below the voucher's minimum"
	case contracts.ErrVoucherWrongContact:
		return "voucher belongs to another customer"
	}
	return "voucher rejected"
}

// --- numbering ------------------------------------------------------------------

// seriesName returns the counter series for a prefix and Dhaka year: "SO-2026".
func seriesName(prefix string, year int) string { return fmt.Sprintf("%s-%d", prefix, year) }

// formatNumber renders "SO-2026-000123".
func formatNumber(series string, n int64, digits int) string {
	if digits < 1 {
		digits = 6
	}
	return fmt.Sprintf("%s-%0*d", series, digits, n)
}

// reservationRefFor is the Inventory reference of an order's reservation.
func reservationRefFor(orderID uuid.UUID) string { return reservationRefOrderPrefix + orderID.String() }

// --- input validation --------------------------------------------------------------

func normPaymentProvider(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "", PayCOD, PayPrepaid, PayPartial:
		return ""
	}
	return s
}

// derivePaymentMethod maps (requested method, prepaid amount, total) to cod|prepaid|partial.
func derivePaymentMethod(requested string, paid, total int64) string {
	req := strings.ToLower(strings.TrimSpace(requested))
	switch {
	case total > 0 && paid >= total:
		return PayPrepaid
	case paid > 0:
		return PayPartial
	case req == "" || req == PayCOD || req == "cash_on_delivery":
		return PayCOD
	case req == PayPartial:
		return PayPartial
	default: // prepaid / bkash / nagad / card / bank: customer pays before dispatch
		return PayPrepaid
	}
}

// cleanText trims s and caps it at max bytes without splitting a UTF-8
// sequence (Bangla text is 3 bytes per rune; a cut rune would be rejected by
// Postgres as invalid UTF-8). Invalid input bytes are replaced.
func cleanText(s string, max int) string {
	s = strings.TrimSpace(strings.ToValidUTF8(s, "\uFFFD"))
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.TrimSpace(s[:cut])
}

func normAddress(a contracts.Address) contracts.Address {
	a.Line1 = cleanText(a.Line1, 300)
	a.Line2 = cleanText(a.Line2, 300)
	a.Area = cleanText(a.Area, 120)
	a.Upazila = cleanText(a.Upazila, 120)
	a.District = cleanText(a.District, 80)
	a.Division = cleanText(a.Division, 80)
	a.City = cleanText(a.City, 120)
	a.Region = cleanText(a.Region, 80)
	a.PostCode = cleanText(a.PostCode, 20)
	a.Country = strings.ToUpper(cleanText(a.Country, 2))
	if a.Country == "" && !a.IsZero() {
		a.Country = "BD"
	}
	return a
}

// redactedAddress keeps only coarse geography (no street/area) for events: the district and division in Bangladesh,
// the city and region elsewhere.
func redactedAddress(a contracts.Address) contracts.Address {
	return contracts.Address{District: a.District, Division: a.Division, City: a.City, Region: a.Region, Country: a.Country}
}
