package sales

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// --- published payloads ------------------------------------------------------------

// EventActor is who caused an order event.
type EventActor struct {
	Type string  `json:"type"` // customer | user | system | api_key | platform_admin
	ID   *string `json:"id"`
}

// EventLine is one line of the common order payload (event-catalog §3.5).
type EventLine struct {
	LineID             uuid.UUID  `json:"line_id"`
	ProductID          uuid.UUID  `json:"product_id"`
	VariantID          *uuid.UUID `json:"variant_id"`        // = product_id when the product is a variant (catalog variants are products), else null
	ParentProductID    *uuid.UUID `json:"parent_product_id"` // the variant's template product
	SKU                string     `json:"sku"`
	Name               string     `json:"name"`
	Qty                qty.Qty    `json:"qty"`
	UnitPriceMinor     int64      `json:"unit_price_minor"`
	UnitCostMinor      *int64     `json:"unit_cost_minor"`
	DiscountMinor      int64      `json:"discount_minor"`
	OrderDiscountMinor int64      `json:"order_discount_minor"`
	TaxRuleCode        string     `json:"tax_rule_code"`
	TaxRateBP          int64      `json:"tax_rate_bp"`
	TaxMinor           int64      `json:"tax_minor"`
	LineTotalMinor     int64      `json:"line_total_minor"`
	PriceRule          string     `json:"price_rule"`
	PreOrder           bool       `json:"pre_order"`
	Tracked            bool       `json:"tracked"`
	WarehouseID        *uuid.UUID `json:"warehouse_id"`
}

// Attribution is the marketing source of the order (pulse).
type Attribution struct {
	Source      string  `json:"source"` // ad | organic | live | referral
	CampaignRef *string `json:"campaign_ref"`
	AdRef       *string `json:"ad_ref"`
}

// OrderEvent is the common payload (version 1) of every sales.order.* event:
// the event-catalog §3.5 fields, additive extras, and `snapshot` — the full
// contracts.OrderSnapshot with PII removed (customer name/phone/email blank,
// address reduced to district/division/country; catalog §2 rule 5). Consumers
// that need the customer's details call Orders.GetOrder.
type OrderEvent struct {
	OrderID              uuid.UUID               `json:"order_id"`
	Number               string                  `json:"number"`
	FromStatus           *contracts.OrderStatus  `json:"from_status"`
	ToStatus             contracts.OrderStatus   `json:"to_status"`
	Status               contracts.OrderStatus   `json:"status"`
	Reason               *string                 `json:"reason"`
	Actor                EventActor              `json:"actor"`
	ContactID            *uuid.UUID              `json:"contact_id"`
	Channel              contracts.Channel       `json:"channel"`
	BranchID             uuid.UUID               `json:"branch_id"` // the order's branch (beta B1; books and pulse report by it)
	PhoneHMAC            *string                 `json:"phone_hmac"`
	PepperVersion        *int                    `json:"pepper_version"`
	Currency             string                  `json:"currency"`
	VATInclusive         bool                    `json:"vat_inclusive"`
	PaymentMethod        string                  `json:"payment_method"`
	ItemsTotalMinor      int64                   `json:"items_total_minor"`
	SubtotalMinor        int64                   `json:"subtotal_minor"`
	DiscountMinor        int64                   `json:"discount_minor"`
	VoucherDiscountMinor int64                   `json:"voucher_discount_minor"`
	TaxMinor             int64                   `json:"tax_minor"`
	DeliveryChargeMinor  int64                   `json:"delivery_charge_minor"`
	TotalMinor           int64                   `json:"total_minor"`
	PaidMinor            int64                   `json:"paid_minor"`
	AdvancePaidMinor     int64                   `json:"advance_paid_minor"`
	DueMinor             int64                   `json:"due_minor"`
	Lines                []EventLine             `json:"lines"`
	LinesTruncated       bool                    `json:"lines_truncated,omitempty"`          // `lines` is incomplete: fetch with Orders.GetOrder
	SnapshotLinesTrunc   bool                    `json:"snapshot_lines_truncated,omitempty"` // `snapshot.lines` is incomplete (size limit)
	Taxes                []TaxSummary            `json:"taxes"`
	ReservationRef       *string                 `json:"reservation_ref"`
	VoucherCodeID        *string                 `json:"voucher_code_id"` // codes are bearer secrets: never published
	VoucherApplied       bool                    `json:"voucher_applied"`
	Courier              *string                 `json:"courier"`
	TrackingID           *string                 `json:"tracking_id"`
	Attribution          Attribution             `json:"attribution"`
	DeliveryZone         string                  `json:"delivery_zone"`
	ShippingDistrict     string                  `json:"shipping_district"`
	HasPreOrder          bool                    `json:"has_pre_order"`
	ConfirmedAt          *time.Time              `json:"confirmed_at"`
	CreatedAt            time.Time               `json:"created_at"`
	OrderVersion         int                     `json:"order_version"`
	Version              int                     `json:"version"`          // = order_version (event-catalog §3.5 amended payload names it "version")
	Seeded               bool                    `json:"seeded,omitempty"` // demo data (owletly seed): skip customer messaging
	Forced               bool                    `json:"forced,omitempty"` // sales.force_transition
	Snapshot             contracts.OrderSnapshot `json:"snapshot"`

	eventExtras
}

// eventExtras are the per-event fields (catalog "Extra payload").
type eventExtras struct {
	DispatchedAt      *time.Time `json:"dispatched_at,omitempty"`
	DeliveredAt       *time.Time `json:"delivered_at,omitempty"`
	CODCollectedMinor *int64     `json:"cod_collected_minor,omitempty"`
	RefusedAt         *time.Time `json:"refused_at,omitempty"`
	RefusalReason     *string    `json:"refusal_reason,omitempty"`
	ReturnedAt        *time.Time `json:"returned_at,omitempty"`
	ReturnReason      *string    `json:"return_reason,omitempty"`
	CancelledAt       *time.Time `json:"cancelled_at,omitempty"`
	CancelledBy       *string    `json:"cancelled_by,omitempty"`
	CancelReason      *string    `json:"cancel_reason,omitempty"`
	// sales.order.amended
	Changed          []string `json:"changed,omitempty"`
	TotalBeforeMinor *int64   `json:"total_before_minor,omitempty"`
	TotalAfterMinor  *int64   `json:"total_after_minor,omitempty"`
	Forced           bool     `json:"-"`
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func attributionOf(o *Order) Attribution {
	a := Attribution{Source: "organic", CampaignRef: strPtr(o.Source.CampaignID), AdRef: strPtr(o.Source.AdID)}
	switch {
	case o.Source.AdID != "" || o.Source.CampaignID != "":
		a.Source = "ad"
	case o.Source.LiveSessionID != nil || o.Channel == contracts.ChannelLiveStream:
		a.Source = "live"
	}
	return a
}

// toSnapshot converts an order to the contract read model. redact strips PII (events).
func toSnapshot(o *Order, redact bool, maxLines int) contracts.OrderSnapshot {
	cur := o.Currency
	amt := func(v int64) money.Amount { return money.New(v, cur) }
	snap := contracts.OrderSnapshot{ID: o.ID, Number: o.Number, Status: o.Status, Channel: o.Channel, ContactID: o.ContactID,
		Customer: o.Customer, ShippingAddress: o.ShippingAddress, Currency: cur, PaymentMethod: o.PaymentMethod,
		Source: o.Source.contract(), ReservationRef: o.ReservationRef, HasPreOrder: o.HasPreOrder, Courier: o.Courier, TrackingID: o.TrackingID,
		Notes: o.Notes, ConfirmedAt: o.ConfirmedAt, CreatedAt: o.CreatedAt, UpdatedAt: o.UpdatedAt, Version: o.Version, DeliveryMethod: deliveryMethodOf(o),
		BranchID: o.BranchID,
		Totals: contracts.OrderTotals{Subtotal: amt(o.SubtotalMinor), Discount: amt(o.DiscountMinor), Tax: amt(o.TaxMinor),
			Delivery: amt(o.DeliveryChargeMinor), Total: amt(o.TotalMinor), Paid: amt(o.PaidMinor),
			Due: amt(o.buyerDue()), Held: amt(o.HeldMinor)}}
	if redact {
		snap.Customer = contracts.Customer{}
		snap.ShippingAddress = redactedAddress(o.ShippingAddress)
		snap.Notes = ""
	}
	snap.Lines = make([]contracts.OrderLine, 0, len(o.Lines))
	for i, l := range o.Lines {
		if maxLines > 0 && i >= maxLines {
			break
		}
		snap.Lines = append(snap.Lines, contracts.OrderLine{
			Line: contracts.Line{ProductID: l.ProductID, SKU: l.SKU, Name: l.Name, Qty: l.Qty, UnitPrice: amt(l.UnitPriceMinor),
				Discount: amt(l.DiscountMinor), TaxRateBP: l.TaxRateBP, WarehouseID: l.WarehouseID},
			LineTotal: amt(l.LineTotalMinor), TaxAmount: amt(l.TaxMinor)})
	}
	snap.Taxes = make([]contracts.TaxLine, 0, len(o.Taxes))
	for _, t := range taxSummary(o.Lines, o.VATInclusive) {
		snap.Taxes = append(snap.Taxes, contracts.TaxLine{Code: t.Code, RateBP: t.RateBP, Base: amt(t.BaseMinor), Amount: amt(t.TaxMinor)})
	}
	return snap
}

func (s *service) buildOrderEvent(o *Order, from *contracts.OrderStatus, reason string, actor audit.Actor, extra *eventExtras) OrderEvent {
	ev := OrderEvent{OrderID: o.ID, Number: o.Number, FromStatus: from, ToStatus: o.Status, Status: o.Status, Reason: strPtr(reason),
		Actor: EventActor{Type: actor.Type, ID: strPtr(actor.ID)}, ContactID: o.ContactID, Channel: o.Channel, BranchID: o.BranchID,
		Currency: o.Currency, VATInclusive: o.VATInclusive, PaymentMethod: o.PaymentMethod, ItemsTotalMinor: o.ItemsTotalMinor,
		SubtotalMinor: o.SubtotalMinor, DiscountMinor: o.DiscountMinor, VoucherDiscountMinor: o.VoucherDiscountMinor,
		TaxMinor: o.TaxMinor, DeliveryChargeMinor: o.DeliveryChargeMinor, TotalMinor: o.TotalMinor, PaidMinor: o.PaidMinor,
		AdvancePaidMinor: o.AdvancePaidMinor, DueMinor: o.buyerDue(), Taxes: taxSummary(o.Lines, o.VATInclusive),
		ReservationRef: strPtr(o.ReservationRef), VoucherApplied: o.VoucherCode != "", Courier: strPtr(o.Courier),
		TrackingID: strPtr(o.TrackingID), Attribution: attributionOf(o), DeliveryZone: o.DeliveryZone,
		ShippingDistrict: o.ShippingAddress.District, HasPreOrder: o.HasPreOrder, ConfirmedAt: o.ConfirmedAt,
		CreatedAt: o.CreatedAt, OrderVersion: o.Version, Version: o.Version, Seeded: o.Seeded, Snapshot: toSnapshot(o, true, maxEventLines)}
	if actor.Type == audit.ActorSystem && strings.HasPrefix(actor.ID, "customer") {
		ev.Actor.Type = "customer"
	}
	if o.Customer.Phone != "" && s.d.Config.PIIPepper != "" {
		h := contracts.PhoneHMAC(s.d.Config.PIIPepper, o.Customer.Phone)
		pv := pepperVersion
		ev.PhoneHMAC, ev.PepperVersion = &h, &pv
	}
	ev.Lines = make([]EventLine, 0, min(len(o.Lines), maxEventLines))
	for i, l := range o.Lines {
		if i >= maxEventLines {
			ev.LinesTruncated = true
			break
		}
		var variant *uuid.UUID
		if l.ParentProductID != nil {
			v := l.ProductID
			variant = &v
		}
		ev.Lines = append(ev.Lines, EventLine{LineID: l.ID, ProductID: l.ProductID, VariantID: variant, ParentProductID: l.ParentProductID,
			SKU: l.SKU, Name: l.Name, Qty: l.Qty,
			UnitPriceMinor: l.UnitPriceMinor, UnitCostMinor: l.UnitCostMinor, DiscountMinor: l.DiscountMinor,
			OrderDiscountMinor: l.OrderDiscountMinor, TaxRuleCode: lineTaxCode(l), TaxRateBP: l.TaxRateBP, TaxMinor: l.TaxMinor,
			LineTotalMinor: l.LineTotalMinor, PriceRule: l.PriceRule, PreOrder: l.PreOrder, Tracked: l.Tracked, WarehouseID: l.WarehouseID})
	}
	if extra != nil {
		ev.eventExtras = *extra
		ev.Forced = extra.Forced
	}
	if len(ev.Snapshot.Lines) < len(o.Lines) {
		ev.SnapshotLinesTrunc = true
	}
	fitEventSize(&ev)
	return ev
}

// fitEventSize keeps the payload under maxEventBytes (event-catalog §2 rule 8:
// hard limit 64 KiB). The snapshot's lines duplicate `lines` (no consumer
// needs both), so they go first; then `lines` is halved until it fits, and
// lines_truncated tells consumers to fetch the full order (Orders.GetOrder).
// Totals, taxes and every other field are never trimmed.
func fitEventSize(ev *OrderEvent) {
	size := func() int {
		b, err := json.Marshal(ev)
		if err != nil {
			return 0 // events.New reports the error
		}
		return len(b)
	}
	for len(ev.Snapshot.Lines) > 0 && size() > maxEventBytes {
		ev.Snapshot.Lines = ev.Snapshot.Lines[:len(ev.Snapshot.Lines)/2]
		ev.SnapshotLinesTrunc = true
	}
	for len(ev.Lines) > 1 && size() > maxEventBytes {
		ev.Lines = ev.Lines[:len(ev.Lines)/2]
		ev.LinesTruncated = true
	}
}

// publishOrderEvent writes one sales.order.* event to the outbox (same tx).
func (s *service) publishOrderEvent(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, typ string, o *Order,
	from *contracts.OrderStatus, reason string, actor audit.Actor, at time.Time, extra *eventExtras) error {
	evt, err := events.New(tenantID, typ, o.ID.String(), s.buildOrderEvent(o, from, reason, actor, extra))
	if err != nil {
		return err
	}
	evt.Version = eventPayloadVersion
	evt.OccurredAt = at
	return s.d.Bus.PublishTx(ctx, tx, evt)
}

// ReturnEvent is the payload of sales.return.* events.
type ReturnEvent struct {
	ReturnID    uuid.UUID         `json:"return_id"`
	Number      string            `json:"number"`
	OrderID     uuid.UUID         `json:"order_id"`
	OrderNumber string            `json:"order_number"`
	State       string            `json:"state"`
	Origin      string            `json:"origin"`
	Reason      string            `json:"reason"`
	Restock     bool              `json:"restock"`
	Currency    string            `json:"currency"`
	RefundMinor int64             `json:"refund_minor"`
	ContactID   *uuid.UUID        `json:"contact_id"`
	Lines       []ReturnEventLine `json:"lines"`
	OccurredAt  time.Time         `json:"occurred_at"`
}

// ReturnEventLine is one returned line (stock restocks from these).
type ReturnEventLine struct {
	OrderLineID uuid.UUID  `json:"order_line_id"`
	ProductID   uuid.UUID  `json:"product_id"`
	SKU         string     `json:"sku"`
	Qty         qty.Qty    `json:"qty"`
	WarehouseID *uuid.UUID `json:"warehouse_id"`
	RefundMinor int64      `json:"refund_minor"`
}

func (s *service) publishReturnEvent(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, typ string, r *Return, o *Order, at time.Time) error {
	wh := map[uuid.UUID]*uuid.UUID{}
	for _, l := range o.Lines {
		wh[l.ID] = l.WarehouseID
	}
	p := ReturnEvent{ReturnID: r.ID, Number: r.Number, OrderID: r.OrderID, OrderNumber: r.OrderNumber, State: r.State,
		Origin: r.Origin, Reason: r.Reason, Restock: r.Restock, Currency: r.Currency, RefundMinor: r.RefundMinor,
		ContactID: o.ContactID, OccurredAt: at, Lines: make([]ReturnEventLine, 0, len(r.Lines))}
	for _, l := range r.Lines {
		p.Lines = append(p.Lines, ReturnEventLine{OrderLineID: l.OrderLineID, ProductID: l.ProductID, SKU: l.SKU, Qty: l.Qty,
			WarehouseID: wh[l.OrderLineID], RefundMinor: l.RefundMinor})
	}
	evt, err := events.New(tenantID, typ, r.ID.String(), p)
	if err != nil {
		return err
	}
	evt.OccurredAt = at
	return s.d.Bus.PublishTx(ctx, tx, evt)
}

// --- consumers -------------------------------------------------------------------------
//
// Every handler is idempotent (inbox + its own guards) and commutative: it
// checks current state and ignores events for unknown orders.

func (m *Module) subscriptions() []events.Subscription {
	return []events.Subscription{
		{Name: "attach_invoice", Types: []string{EvBooksInvoiceIssued}, Handler: m.svc.onInvoiceIssued},
		{Name: "apply_payment", Types: []string{EvBooksPaymentRecorded, EvShieldAdvancePaid}, Handler: m.svc.onPayment},
		{Name: "release_advance_hold", Types: []string{EvShieldAdvanceAllocate}, Handler: m.svc.onAdvanceAllocated},
		{Name: "apply_online_payment", Types: paymentEvents, Handler: m.svc.onOnlinePayment},
		{Name: "advance_fee_expired", Types: []string{EvShieldAdvanceExpired}, Handler: m.svc.onAdvanceExpired},
		{Name: "parcel_cancelled", Types: []string{EvShieldParcelStatus}, Handler: m.svc.onParcelCancelled},
		{Name: "record_assessment", Types: []string{EvShieldAssessment}, Handler: m.svc.onAssessment},
		{Name: "reservation_expired", Types: []string{EvStockReservationExpir}, Handler: m.svc.onReservationExpired},
		{Name: "repoint_contact", Types: []string{EvCRMContactMerged}, Handler: m.svc.onContactMerged},
		{Name: "erase_contact", Types: []string{EvCRMContactArchived}, Handler: m.svc.onContactArchived},
		{Name: "track_modules", Types: []string{EvOpsModuleEnabled, EvOpsModuleDisabled}, Handler: m.svc.onModuleToggled},
	}
}

func decodeOrPermanent(e events.Event, dst any) error {
	if err := e.Decode(dst); err != nil {
		return events.Permanent(fmt.Errorf("sales: decode %s: %w", e.Type, err))
	}
	return nil
}

// withOrder locks the order and runs fn; unknown orders are ignored.
func (s *service) withOrder(ctx context.Context, tenantID, orderID uuid.UUID, fn func(tctx context.Context, tx pgx.Tx, o *Order) (bool, error)) error {
	if tenantID == uuid.Nil || orderID == uuid.Nil {
		return nil
	}
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tctx := db.WithTx(ctx, tx)
		o, err := s.st.getOrder(tctx, tx, orderID, true)
		if err != nil {
			if isNotFound(err) {
				return nil
			}
			return err
		}
		changed, err := fn(tctx, tx, &o)
		if err != nil || !changed {
			return err
		}
		o.UpdatedAt = s.now()
		return s.st.updateOrder(tctx, tx, &o)
	})
}

func (s *service) onInvoiceIssued(ctx context.Context, e events.Event) error {
	var p struct {
		InvoiceID uuid.UUID  `json:"invoice_id"`
		Number    string     `json:"number"`
		OrderID   *uuid.UUID `json:"order_id"`
	}
	if err := decodeOrPermanent(e, &p); err != nil || p.OrderID == nil {
		return err
	}
	return s.withOrder(ctx, e.TenantID, *p.OrderID, func(_ context.Context, _ pgx.Tx, o *Order) (bool, error) {
		if o.InvoiceID != nil && *o.InvoiceID == p.InvoiceID && o.InvoiceNumber == p.Number {
			return false, nil
		}
		id := p.InvoiceID
		o.InvoiceID, o.InvoiceNumber = &id, cleanText(p.Number, 60)
		return true, nil
	})
}

func (s *service) onPayment(ctx context.Context, e events.Event) error {
	var p struct {
		PaymentID      uuid.UUID  `json:"payment_id"`
		AdvanceFeeID   uuid.UUID  `json:"advance_fee_id"`
		OrderID        *uuid.UUID `json:"order_id"`
		Method         string     `json:"method"`
		WalletProvider string     `json:"wallet_provider"`
		AmountMinor    int64      `json:"amount_minor"`
		Currency       string     `json:"currency"`
		ExternalRef    string     `json:"external_ref"`
		TrxID          string     `json:"trx_id"`
		PaidAt         *time.Time `json:"paid_at"`
		Direction      string     `json:"direction"` // books: inbound (default) | outbound (refunds)
		RefundOf       *uuid.UUID `json:"refund_of"` // books: the payment an outbound payment refunds
		SourceModule   string     `json:"source_module"`
		// shield: rail "payments" (with payment_attempt_id) = collected through the payments integration
		Rail             string     `json:"rail"`
		PaymentAttemptID *uuid.UUID `json:"payment_attempt_id"`
		// shield: a late, duplicate or mismatching advance, owed back to the shopper until reinstated (BUG-1009)
		Unallocated bool `json:"unallocated"`
		// books: the key of the posting ("advance:<id>" for a wallet advance, "advance:<id>:refund" for its refund)
		SourceRef string `json:"source_ref"`
	}
	if err := decodeOrPermanent(e, &p); err != nil || p.OrderID == nil || p.AmountMinor <= 0 {
		return err
	}
	var hold string // the shield hold this money belongs to
	switch e.Type {
	case EvShieldAdvancePaid:
		hold = advanceHoldRef(p.PaymentAttemptID, p.AdvanceFeeID)
		if p.Rail == "payments" || p.PaymentAttemptID != nil {
			// an advance fee shield collected through payments (ADR-0021 step 4): sales records it once, from
			// payments.payment.captured ("payments:<attempt>", payments.go) — never also from shield's event; a held
			// one is only marked held here, whichever of the two arrives first
			if !p.Unallocated {
				return nil
			}
			return s.setHold(ctx, e, *p.OrderID, hold, true)
		}
	case EvBooksPaymentRecorded:
		hold = holdRefOfBooks(p.SourceRef)
	}
	if e.Type == EvBooksPaymentRecorded && strings.EqualFold(p.SourceModule, srcPayments) {
		// books' echo of an online payment (or its refund) that sales records from payments.* itself
		return nil
	}
	row := paymentRow{OrderID: *p.OrderID, AmountMinor: p.AmountMinor, Currency: strings.ToUpper(p.Currency), ReceivedAt: e.OccurredAt,
		HoldRef: hold}
	evID := e.ID
	row.SourceEventID = &evID
	if p.PaidAt != nil {
		row.ReceivedAt = *p.PaidAt
	}
	// the courier's COD collection echoed by books keeps its method (cod_courier): paymentTotals tells it from the
	// rest of paid so the delivered order's due counts the collection once (BUG-1084)
	method := strings.ToLower(orDefault(p.WalletProvider, p.Method))
	ref := orDefault(p.TrxID, p.ExternalRef)
	refund := e.Type == EvBooksPaymentRecorded && (strings.EqualFold(strings.TrimSpace(p.Direction), "outbound") || p.RefundOf != nil)
	switch {
	case refund: // money paid back to the customer: never merged with the payment it refunds
		row.Kind, row.Method, row.Reference = "refund", method, ref
		row.DedupeKey = "refund:books:" + p.PaymentID.String()
	case e.Type == EvShieldAdvancePaid:
		row.Kind, row.Method, row.Reference = "advance", method, ref
		row.DedupeKey = "advance:" + p.AdvanceFeeID.String()
	case hold != "": // books' echo of shield's wallet advance: without a trx id it is the same money as "advance:<id>"
		row.Kind, row.Method, row.Reference = "payment", method, ref
		row.DedupeKey = hold
	default:
		row.Kind, row.Method, row.Reference = "payment", method, ref
		row.DedupeKey = "books:" + p.PaymentID.String()
	}
	if ref != "" && !refund { // the same wallet transaction may arrive from shield and from books
		row.DedupeKey = method + ":" + ref
	}
	if refund && p.PaymentID == uuid.Nil {
		return events.Permanent(fmt.Errorf("sales: %s refund without payment_id", e.Type))
	}
	return s.withOrder(ctx, e.TenantID, *p.OrderID, func(tctx context.Context, tx pgx.Tx, o *Order) (bool, error) {
		if row.Currency == "" {
			row.Currency = o.Currency
		}
		if row.Currency != o.Currency {
			s.d.Log.Warn("sales: payment currency differs from order; ignored", "order", o.ID, "event", e.ID)
			return false, nil
		}
		if e.Type == EvShieldAdvancePaid && p.Unallocated { // a held wallet advance: held before its money is counted
			held, err := s.holdTx(tctx, tx, e.TenantID, o, hold, true)
			if err != nil {
				return false, err
			}
			applied, err := s.applyPayment(tctx, tx, e.TenantID, o, row, audit.System("sales"))
			return held || applied, err
		}
		return s.applyPayment(tctx, tx, e.TenantID, o, row, audit.System("sales"))
	})
}

// applyPayment records one payment row on a locked order (idempotent by dedupe key) and re-derives paid, advance
// and the payment method; it reports whether the order changed (the caller persists it).
func (s *service) applyPayment(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, o *Order, row paymentRow, actor audit.Actor) (bool, error) {
	isNew, err := s.st.insertPayment(ctx, tx, tenantID, row, s.now())
	if err != nil || !isNew {
		return false, err
	}
	if _, err := s.refreshPaid(ctx, tx, o); err != nil {
		return false, err
	}
	after := map[string]any{"kind": row.Kind, "amount_minor": row.AmountMinor, "paid_minor": o.PaidMinor, "dedupe_key": row.DedupeKey}
	if row.SourceEventID != nil {
		after["event_id"] = *row.SourceEventID
	}
	if row.HoldRef != "" && o.HeldMinor > 0 {
		after["held_minor"] = o.HeldMinor
	}
	return true, s.d.Audit.Record(ctx, tx, audit.Entry{Action: "sales.order.payment_applied", Resource: "sales.order",
		ResourceID: o.ID.String(), After: after, Actor: actor})
}

// refreshPaid re-derives paid, advance, held and COD-collected money and the payment method of a locked order from
// its payment rows and holds; it reports whether any of them changed.
func (s *service) refreshPaid(ctx context.Context, tx pgx.Tx, o *Order) (bool, error) {
	paid, adv, held, cod, err := s.st.paymentTotals(ctx, tx, o.ID)
	if err != nil {
		return false, err
	}
	before := [5]any{o.PaidMinor, o.AdvancePaidMinor, o.HeldMinor, o.CODPaidMinor, o.PaymentMethod}
	o.PaidMinor, o.AdvancePaidMinor, o.HeldMinor, o.CODPaidMinor = paid, adv, held, cod
	if o.Status.PreDispatch() {
		o.PaymentMethod = derivePaymentMethod(o.PaymentMethod, o.PaidMinor, o.TotalMinor)
	}
	o.finalize()
	return before != [5]any{o.PaidMinor, o.AdvancePaidMinor, o.HeldMinor, o.CODPaidMinor, o.PaymentMethod}, nil
}

// --- advance holds (BUG-1009) ----------------------------------------------------------------------------------
//
// A late, duplicate or mismatching advance payment (shield.advance_fee.paid with unallocated) is money shield holds
// to refund, not a payment of the order: its rows (the capture or wallet payment, its refunds, a lost chargeback) are
// recorded as usual but left out of paid_minor and due_minor, and shown as held_minor, until shield reinstates the
// advance (shield.advance_fee.allocated). The hold and the money arrive on different events in any order, so the hold
// is keyed by what links them (sales.payment_holds) and a release is final.

// holdRefAttempt is the hold of money collected through payments: every row of the attempt carries it.
func holdRefAttempt(attemptID uuid.UUID) string { return "attempt:" + attemptID.String() }

// holdRefAdvance is the hold of a deprecated wallet-rail advance (shield's row, books' echoes of it and its refunds).
func holdRefAdvance(advanceID uuid.UUID) string { return "advance:" + advanceID.String() }

// advanceHoldRef is the hold of the advance a shield.advance_fee.* event names: its payments attempt (rail payments),
// else the advance itself (rail wallet, whose events carry no attempt).
func advanceHoldRef(attemptID *uuid.UUID, advanceID uuid.UUID) string {
	if attemptID != nil && *attemptID != uuid.Nil {
		return holdRefAttempt(*attemptID)
	}
	return holdRefAdvance(advanceID)
}

// holdRefOfBooks is the hold of a books payment echoed to sales: books keys a wallet advance "advance:<id>" and its
// refund "advance:<id>:refund" (source_ref); any other money belongs to no hold.
func holdRefOfBooks(sourceRef string) string {
	rest, ok := strings.CutPrefix(sourceRef, "advance:")
	if !ok {
		return ""
	}
	id, err := uuid.Parse(strings.TrimSuffix(rest, ":refund"))
	if err != nil {
		return ""
	}
	return holdRefAdvance(id)
}

// holdTx holds (or releases) the advance money of ref on a locked order and re-derives its totals; it reports
// whether the order changed.
func (s *service) holdTx(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, o *Order, ref string, held bool) (bool, error) {
	changed, err := s.st.setHold(ctx, tx, tenantID, o.ID, ref, held, s.now())
	if err != nil || !changed {
		return false, err
	}
	moved, err := s.refreshPaid(ctx, tx, o)
	if err != nil {
		return false, err
	}
	action := "sales.order.payment_held"
	if !held {
		action = "sales.order.payment_released"
	}
	return moved, s.d.Audit.Record(ctx, tx, audit.Entry{Action: action, Resource: "sales.order", ResourceID: o.ID.String(),
		After: map[string]any{"hold": ref, "paid_minor": o.PaidMinor, "held_minor": o.HeldMinor}, Actor: audit.System("sales")})
}

// setHold is holdTx for an event: the order is locked in its own transaction (unknown orders are ignored).
func (s *service) setHold(ctx context.Context, e events.Event, orderID uuid.UUID, ref string, held bool) error {
	return s.withOrder(ctx, e.TenantID, orderID, func(tctx context.Context, tx pgx.Tx, o *Order) (bool, error) {
		return s.holdTx(tctx, tx, e.TenantID, o, ref, held)
	})
}

// onAdvanceAllocated releases the hold of an advance shield reinstated (shield.advance_fee.allocated): the merchant
// applied the late payment to the order, so it counts as paid from now on.
func (s *service) onAdvanceAllocated(ctx context.Context, e events.Event) error {
	var p struct {
		AdvanceFeeID     uuid.UUID  `json:"advance_fee_id"`
		OrderID          uuid.UUID  `json:"order_id"`
		PaymentAttemptID *uuid.UUID `json:"payment_attempt_id"`
	}
	if err := decodeOrPermanent(e, &p); err != nil {
		return err
	}
	if p.OrderID == uuid.Nil || (p.AdvanceFeeID == uuid.Nil && p.PaymentAttemptID == nil) {
		return events.Permanent(fmt.Errorf("sales: %s without order_id or advance", e.Type))
	}
	return s.setHold(ctx, e, p.OrderID, advanceHoldRef(p.PaymentAttemptID, p.AdvanceFeeID), false)
}

// onParcelCancelled clears the tracking of a courier booking that was cancelled before pickup
// (shield.parcel.status_changed to "cancelled"), so the order no longer shows a parcel that will never move.
// The order keeps its status: with shield's dispatch_on = booking it was dispatched when the parcel was
// booked (its stock already left) and waits for re-booking, which attaches the new tracking. A newer booking
// that already replaced the tracking is left alone.
func (s *service) onParcelCancelled(ctx context.Context, e events.Event) error {
	var p struct {
		OrderID    uuid.UUID `json:"order_id"`
		Courier    string    `json:"courier"`
		TrackingID string    `json:"tracking_id"`
		ToStatus   string    `json:"to_status"`
	}
	if err := decodeOrPermanent(e, &p); err != nil || p.ToStatus != "cancelled" || p.OrderID == uuid.Nil || p.TrackingID == "" {
		return err
	}
	return s.withOrder(ctx, e.TenantID, p.OrderID, func(tctx context.Context, tx pgx.Tx, o *Order) (bool, error) {
		if o.TrackingID != p.TrackingID || !strings.EqualFold(o.Courier, p.Courier) {
			return false, nil
		}
		o.Courier, o.TrackingID = "", ""
		return true, s.d.Audit.Record(tctx, tx, audit.Entry{Action: "sales.order.tracking_cleared", Resource: "sales.order",
			ResourceID: o.ID.String(), Before: map[string]any{"courier": p.Courier, "tracking_id": p.TrackingID},
			After: map[string]any{"reason": "parcel booking cancelled before pickup"}, At: s.now()})
	})
}

func (s *service) onAdvanceExpired(ctx context.Context, e events.Event) error {
	var p struct {
		OrderID uuid.UUID `json:"order_id"`
		Action  string    `json:"action"`
	}
	if err := decodeOrPermanent(e, &p); err != nil {
		return err
	}
	if p.Action != "cancel" || p.OrderID == uuid.Nil {
		return nil // manual_review (default): the merchant decides (D-046)
	}
	o, err := s.get(ctx, e.TenantID, p.OrderID)
	if err != nil {
		if isNotFound(err) {
			return nil
		}
		return err
	}
	if o.Status != contracts.StatusAdvanceRequired || o.PaidMinor > 0 {
		return nil
	}
	sys := audit.System("shield")
	s.hookBeforeAutoCancel(p.OrderID)
	stillUnpaid := func(x *Order) error { // re-checked under the row lock: paid or verified meanwhile → leave it
		if x.Status != contracts.StatusAdvanceRequired || x.PaidMinor > 0 {
			return errMovedOn
		}
		return nil
	}
	_, err = s.transition(ctx, e.TenantID, p.OrderID, contracts.StatusCancelled, "advance_fee_expired",
		transitionOpts{Actor: &sys, Guard: stillUnpaid})
	if apperr409(err) {
		return nil // moved on meanwhile
	}
	return err
}

func (s *service) onAssessment(ctx context.Context, e events.Event) error {
	var p struct {
		AssessmentID uuid.UUID `json:"assessment_id"`
		OrderID      uuid.UUID `json:"order_id"`
		Score        int       `json:"score"`
		Decision     string    `json:"decision"`
	}
	if err := decodeOrPermanent(e, &p); err != nil {
		return err
	}
	return s.withOrder(ctx, e.TenantID, p.OrderID, func(_ context.Context, _ pgx.Tx, o *Order) (bool, error) {
		if o.riskAssessedAt != nil && !e.OccurredAt.After(*o.riskAssessedAt) {
			return false, nil // stale or duplicate
		}
		score := min(max(p.Score, 0), 100)
		at, id := e.OccurredAt, p.AssessmentID
		o.RiskScore, o.RiskDecision, o.RiskAssessmentID, o.riskAssessedAt = &score, cleanText(p.Decision, 40), &id, &at
		return true, nil
	})
}

func (s *service) onReservationExpired(ctx context.Context, e events.Event) error {
	var p struct {
		Ref string `json:"ref"`
	}
	if err := decodeOrPermanent(e, &p); err != nil || p.Ref == "" {
		return err
	}
	return s.d.DB.InTenantTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		orderIDs, err := s.st.ordersByReservationRef(ctx, tx, p.Ref)
		if err != nil {
			return err
		}
		for _, id := range orderIDs {
			o, err := s.st.getOrder(ctx, tx, id, true)
			if err != nil {
				return err
			}
			if o.ReservationStatus != ResActive && o.ReservationStatus != ResAdopted {
				continue
			}
			o.ReservationStatus, o.UpdatedAt = ResExpired, s.now()
			if err := s.st.updateOrder(ctx, tx, &o); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *service) onContactMerged(ctx context.Context, e events.Event) error {
	var p struct {
		WinnerID  uuid.UUID   `json:"winner_id"`
		MergedIDs []uuid.UUID `json:"merged_ids"`
	}
	if err := decodeOrPermanent(e, &p); err != nil || p.WinnerID == uuid.Nil || len(p.MergedIDs) == 0 {
		return err
	}
	return s.d.DB.InTenantTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		_, err := s.st.repointContact(ctx, tx, p.WinnerID, p.MergedIDs, s.now())
		return err
	})
}

// onContactArchived honours data-subject erasure (crm.contact.archived with
// reason "erasure", security.md §6.5): the customer snapshot on the contact's
// orders is anonymised. Drafts and finished orders are erased at once; orders
// still on their way (confirmed, not yet delivered/refused/returned/cancelled)
// keep what the courier needs and are erased when they reach a final status
// (applyTransition). Plain archiving keeps the data. Idempotent.
func (s *service) onContactArchived(ctx context.Context, e events.Event) error {
	var p struct {
		ContactID uuid.UUID `json:"contact_id"`
		Reason    string    `json:"reason"`
	}
	if err := decodeOrPermanent(e, &p); err != nil {
		return err
	}
	if p.ContactID == uuid.Nil || !strings.EqualFold(strings.TrimSpace(p.Reason), "erasure") || e.TenantID == uuid.Nil {
		return nil
	}
	return s.d.DB.InTenantTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		tctx := db.WithTx(ctx, tx)
		orderIDs, err := s.st.ordersOfContact(tctx, tx, p.ContactID)
		if err != nil {
			return err
		}
		now := s.now()
		var erased, scheduled int
		for _, id := range orderIDs {
			o, err := s.st.getOrder(tctx, tx, id, true)
			if err != nil {
				return err
			}
			switch {
			case o.PIIErasedAt != nil:
				continue
			case o.Status != contracts.StatusDraft && !o.Status.Terminal(): // with the courier / being verified
				if o.erasureRequestedAt != nil {
					continue
				}
				o.erasureRequestedAt = &now
				scheduled++
			default:
				if err := s.erasePII(tctx, tx, &o, now); err != nil {
					return err
				}
				erased++
			}
			o.UpdatedAt = now
			if err := s.st.updateOrder(tctx, tx, &o); err != nil {
				return err
			}
		}
		if erased+scheduled == 0 {
			return nil
		}
		return s.d.Audit.Record(tctx, tx, audit.Entry{Action: "sales.contact.erased", Resource: "sales.contact_erasure", ResourceID: p.ContactID.String(),
			After: map[string]any{"orders_erased": erased, "orders_scheduled": scheduled, "event_id": e.ID}, Actor: audit.System("sales"), At: now})
	})
}

// erasePII anonymises one order (o is locked; the caller persists it with
// updateOrder): customer name/phone/email, street-level address and free-text
// notes go; coarse geography (district/division/country, needed for delivery
// zones and statistics), amounts, lines and the crm contact id stay.
func (s *service) erasePII(ctx context.Context, tx pgx.Tx, o *Order, now time.Time) error {
	o.Customer = contracts.Customer{}
	o.ShippingAddress = redactedAddress(o.ShippingAddress)
	o.Notes = ""
	for i := range o.Lines {
		o.Lines[i].Note = ""
	}
	o.PIIErasedAt = &now
	return s.st.erasePIIText(ctx, tx, o.ID)
}

// onModuleToggled mirrors per-tenant module enablement (ops.module.enabled /
// ops.module.disabled) into sales.peer_modules; see autoApprove.
func (s *service) onModuleToggled(ctx context.Context, e events.Event) error {
	var p struct {
		TenantID uuid.UUID `json:"tenant_id"`
		ModuleID string    `json:"module_id"`
	}
	if err := decodeOrPermanent(e, &p); err != nil {
		return err
	}
	tenantID := e.TenantID
	if tenantID == uuid.Nil {
		tenantID = p.TenantID
	}
	moduleID := strings.TrimSpace(p.ModuleID)
	if tenantID == uuid.Nil || moduleID == "" || len(moduleID) > 40 {
		return nil // platform-wide or malformed: nothing to mirror
	}
	at := e.OccurredAt
	if at.IsZero() {
		at = s.now()
	}
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		_, err := s.st.setPeerModule(ctx, tx, tenantID, moduleID, e.Type == EvOpsModuleEnabled, at, e.ID)
		return err
	})
}
