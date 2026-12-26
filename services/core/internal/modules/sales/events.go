package sales

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/audit"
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
