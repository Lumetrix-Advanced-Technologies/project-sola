package pulse

import (
	"context"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// Published events (kb/architecture/event-catalog.md §3.11).
const (
	EvAdSpendSynced       = "pulse.ad_spend.synced"
	EvAttributionRecorded = "pulse.attribution.recorded"
	EvProfitRecomputed    = "pulse.profit.recomputed"
	EvAlertRaised         = "pulse.alert.raised"
)

// Consumed events.
const (
	EvOrderCreated         = "sales.order.created"
	EvOrderPending         = "sales.order.pending_verification"
	EvOrderVoice           = "sales.order.voice_confirming"
	EvOrderAdvanceRequired = "sales.order.advance_required"
	EvOrderReady           = "sales.order.ready_for_dispatch"
	EvOrderDispatched      = "sales.order.dispatched"
	EvOrderDelivered       = "sales.order.delivered"
	EvOrderRefused         = "sales.order.refused"
	EvOrderReturned        = "sales.order.returned"
	EvOrderCancelled       = "sales.order.cancelled"
	EvOrderAmended         = "sales.order.amended"

	EvConversationStarted    = "closer.conversation.started"
	EvConversationAttributed = "closer.conversation.attributed"
	EvConversationClosed     = "closer.conversation.closed"

	EvLinkIssued    = "checkout.link.issued"
	EvLinkOpened    = "checkout.link.opened"
	EvLinkCompleted = "checkout.link.completed"

	EvParcelBooked    = "shield.parcel.booked"
	EvParcelDelivered = "shield.parcel.delivered"
	EvParcelReturned  = "shield.parcel.returned"
	EvParcelSettled   = "shield.parcel.settled"
	EvAdvancePaid     = "shield.advance_fee.paid"
	EvAdvanceRefunded = "shield.advance_fee.refunded"

	EvStockMove = "stock.move.completed"
)

// orderEvents lists every sales order event pulse projects. (sales.order.tracking_attached carries nothing pulse needs.)
var orderEvents = []string{EvOrderCreated, EvOrderPending, EvOrderVoice, EvOrderAdvanceRequired, EvOrderReady, EvOrderDispatched,
	EvOrderDelivered, EvOrderRefused, EvOrderReturned, EvOrderCancelled, EvOrderAmended}

func publishedEvents() []string {
	return []string{EvAdSpendSynced, EvAttributionRecorded, EvProfitRecomputed, EvAlertRaised}
}

func consumedEvents() []string {
	out := append([]string(nil), orderEvents...)
	return append(out, EvConversationStarted, EvConversationAttributed, EvConversationClosed,
		EvLinkIssued, EvLinkOpened, EvLinkCompleted,
		EvParcelBooked, EvParcelDelivered, EvParcelReturned, EvParcelSettled, EvAdvancePaid, EvAdvanceRefunded, EvStockMove,
		contracts.EventPaymentCaptured, contracts.EventPaymentRefunded, contracts.EventDisputeClosed)
}

// subscriptions are the durable consumers pulse__<name>. Every handler is idempotent and commutative
// (event-catalog §2.9-2.10): state is merged, never assumed to arrive in order.
func (s *service) subscriptions() []events.Subscription {
	return []events.Subscription{
		{Name: "project_order", Types: orderEvents, Handler: s.onOrder},
		{Name: "funnel_conversation", Types: []string{EvConversationStarted, EvConversationAttributed, EvConversationClosed}, Handler: s.onConversation},
		{Name: "funnel_cart", Types: []string{EvLinkIssued, EvLinkOpened, EvLinkCompleted}, Handler: s.onCheckoutLink},
		{Name: "courier_costs", Types: []string{EvParcelBooked, EvParcelDelivered, EvParcelReturned, EvParcelSettled}, Handler: s.onParcel},
		{Name: "advance_fees", Types: []string{EvAdvancePaid, EvAdvanceRefunded}, Handler: s.onAdvance},
		{Name: "cogs_from_stock", Types: []string{EvStockMove}, Handler: s.onStockMove},
		{Name: "online_payment_fees", Types: []string{contracts.EventPaymentCaptured, contracts.EventPaymentRefunded, contracts.EventDisputeClosed},
			Handler: s.onOnlinePayment},
	}
}

// onOnlinePayment keeps the online payments of an order (captured, refunded, lost chargebacks and the provider's fee)
// so the order's gateway fee is the real one (ADR-0021).
func (s *service) onOnlinePayment(ctx context.Context, e events.Event) error {
	if e.Type == contracts.EventDisputeClosed {
		var d contracts.DisputeEvent
		if err := e.Decode(&d); err != nil {
			return events.Permanent(fmt.Errorf("pulse: decode %s: %w", e.Type, err))
		}
		if d.RefType != "sales.order" || d.RefID == uuid.Nil || d.Outcome != "lost" || d.AttemptID == uuid.Nil {
			return nil
		}
		return s.applyOnlineDispute(ctx, e, d.RefID, d)
	}
	var p contracts.PaymentEvent
	if err := e.Decode(&p); err != nil {
		return events.Permanent(fmt.Errorf("pulse: decode %s: %w", e.Type, err))
	}
	if p.RefType != "sales.order" || p.RefID == uuid.Nil || p.AttemptID == uuid.Nil {
		return nil
	}
	f := onlineFact{Provider: p.Provider, Captured: p.AmountCaptured.Minor, Refunded: p.AmountRefunded.Minor}
	if e.Type == contracts.EventPaymentCaptured && f.Captured == 0 {
		f.Captured = p.Amount.Minor
	}
	if p.Fee != nil && strings.EqualFold(p.Fee.Currency, p.Amount.Currency) {
		v := p.Fee.Minor
		f.Fee = &v
	}
	return s.applyCostUpdate(ctx, e.TenantID, p.RefID, costUpdate{Online: map[string]onlineFact{p.AttemptID.String(): f}}, e.OccurredAt)
}

// applyOnlineDispute records a lost chargeback once: "lost" adds up per attempt, so the dispute id is remembered
// (key "dispute:<id>") and a redelivery is ignored.
func (s *service) applyOnlineDispute(ctx context.Context, e events.Event, orderID uuid.UUID, d contracts.DisputeEvent) error {
	var seen bool
	if err := s.d.DB.InTenantReadTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		c, ok, err := s.st.costs(ctx, tx, orderID)
		if ok {
			_, seen = c.Online["dispute:"+d.DisputeID.String()]
		}
		return err
	}); err != nil || seen {
		return err
	}
	return s.applyCostUpdate(ctx, e.TenantID, orderID, costUpdate{Online: map[string]onlineFact{
		d.AttemptID.String():              {Provider: d.Provider, Lost: d.Amount.Minor},
		"dispute:" + d.DisputeID.String(): {Provider: d.Provider},
	}}, e.OccurredAt)
}

// --- sales.order.* ------------------------------------------------------------------------------

// orderEvent is the part of sales' common order payload (event-catalog §3.5) that pulse reads.
type orderEvent struct {
	OrderID             uuid.UUID  `json:"order_id"`
	Number              string     `json:"number"`
	ToStatus            string     `json:"to_status"`
	Status              string     `json:"status"`
	ContactID           *uuid.UUID `json:"contact_id"`
	Channel             string     `json:"channel"`
	BranchID            *uuid.UUID `json:"branch_id"` // the order's branch (beta B1); absent on events older than it
	Currency            string     `json:"currency"`
	PaymentMethod       string     `json:"payment_method"`
	TaxMinor            int64      `json:"tax_minor"`
	DiscountMinor       int64      `json:"discount_minor"`
	DeliveryChargeMinor int64      `json:"delivery_charge_minor"`
	TotalMinor          int64      `json:"total_minor"`
	PaidMinor           int64      `json:"paid_minor"`
	DeliveryZone        string     `json:"delivery_zone"`
	Lines               []struct {
		ProductID       uuid.UUID  `json:"product_id"`
		ParentProductID *uuid.UUID `json:"parent_product_id"`
		SKU             string     `json:"sku"`
		Qty             qty.Qty    `json:"qty"`
		UnitCostMinor   *int64     `json:"unit_cost_minor"`
		LineTotalMinor  int64      `json:"line_total_minor"`
	} `json:"lines"`
	LinesTruncated bool `json:"lines_truncated"`
	Attribution    struct {
		Source      string  `json:"source"`
		CampaignRef *string `json:"campaign_ref"`
		AdRef       *string `json:"ad_ref"`
	} `json:"attribution"`
	ConfirmedAt       *time.Time `json:"confirmed_at"`
	CreatedAt         time.Time  `json:"created_at"`
	OrderVersion      int        `json:"order_version"`
	Seeded            bool       `json:"seeded"`
	DispatchedAt      *time.Time `json:"dispatched_at"`
	DeliveredAt       *time.Time `json:"delivered_at"`
	RefusedAt         *time.Time `json:"refused_at"`
	ReturnedAt        *time.Time `json:"returned_at"`
	CancelledAt       *time.Time `json:"cancelled_at"`
	CODCollectedMinor *int64     `json:"cod_collected_minor"`
	Snapshot          struct {
		Source struct {
			ConversationID string `json:"conversation_id"`
			AdID           string `json:"ad_id"`
			PostID         string `json:"post_id"`
		} `json:"source"`
	} `json:"snapshot"`
}

// factLine is one order line as pulse keeps it (jsonb order_economics.lines).
type factLine struct {
	ProductID     uuid.UUID `json:"product_id"`
	SKU           string    `json:"sku,omitempty"`
	Qty           string    `json:"qty"`
	UnitCostMinor *int64    `json:"unit_cost_minor,omitempty"`
	LineTotal     int64     `json:"line_total_minor"`
}

// orderFacts is what one order event (or one snapshot, when seeding) tells pulse. At is when the order entered
// Status; the timeline column of that status is set from it (an event is a fact, a later one only refines).
type orderFacts struct {
	OrderID        uuid.UUID
	Number         string
	Status         string
	Version        int
	At             time.Time
	Channel        string
	BranchID       *uuid.UUID // the order's branch; nil = unknown (an event older than branches keeps the row's)
	ContactID      *uuid.UUID
	ConversationID *uuid.UUID
	Currency       string
	PaymentMethod  string
	DeliveryZone   string
	Source         string
	AdRef          string
	CampaignRef    string
	PostID         string

	TotalMinor, TaxMinor, DeliveryChargeMinor, DiscountMinor, PrepaidMinor int64
	CODCollectedMinor                                                      *int64
	Lines                                                                  []factLine
	LinesTruncated                                                         bool

	CreatedAt   time.Time
	ConfirmedAt *time.Time
	Seeded      bool
}

// statusOfEvent derives the status an order event reports.
func statusOfEvent(eventType string, e orderEvent) string {
	if e.ToStatus != "" {
		return e.ToStatus
	}
	if e.Status != "" {
		return e.Status
	}
	return strings.TrimPrefix(eventType, "sales.order.")
}

// factsFromOrderEvent extracts orderFacts from a sales.order.* event. The timestamp of entering the status is the
// status's own payload field when present, else the event time.
func factsFromOrderEvent(eventType string, occurred time.Time, e orderEvent) (orderFacts, error) {
	if e.OrderID == uuid.Nil {
		return orderFacts{}, fmt.Errorf("pulse: %s without order_id", eventType)
	}
	status := statusOfEvent(eventType, e)
	if eventType == EvOrderAmended {
		status = "" // amended re-states amounts only; it never changes the status
	}
	f := orderFacts{OrderID: e.OrderID, Number: e.Number, Status: status, Version: e.OrderVersion, At: occurred,
		Channel: e.Channel, BranchID: e.BranchID, ContactID: e.ContactID, Currency: strings.ToUpper(strings.TrimSpace(e.Currency)),
		PaymentMethod: e.PaymentMethod, DeliveryZone: e.DeliveryZone, Source: e.Attribution.Source,
		PostID: strings.TrimSpace(e.Snapshot.Source.PostID), CreatedAt: e.CreatedAt, ConfirmedAt: e.ConfirmedAt, Seeded: e.Seeded,
		TotalMinor: e.TotalMinor, TaxMinor: e.TaxMinor, DeliveryChargeMinor: e.DeliveryChargeMinor, DiscountMinor: e.DiscountMinor,
		PrepaidMinor: e.PaidMinor, CODCollectedMinor: e.CODCollectedMinor, LinesTruncated: e.LinesTruncated}
	if f.Currency == "" {
		f.Currency = "BDT"
	}
	if e.Attribution.AdRef != nil {
		f.AdRef = strings.TrimSpace(*e.Attribution.AdRef)
	}
	if f.AdRef == "" {
		f.AdRef = strings.TrimSpace(e.Snapshot.Source.AdID)
	}
	if e.Attribution.CampaignRef != nil {
		f.CampaignRef = strings.TrimSpace(*e.Attribution.CampaignRef)
	}
	if id, err := uuid.Parse(strings.TrimSpace(e.Snapshot.Source.ConversationID)); err == nil {
		f.ConversationID = &id
	}
	if f.CreatedAt.IsZero() {
		f.CreatedAt = occurred
	}
	at := func(p *time.Time) {
		if p != nil && !p.IsZero() {
			f.At = *p
		}
	}
	switch status {
	case "pending_verification":
		at(e.ConfirmedAt)
	case "dispatched":
		at(e.DispatchedAt)
	case "delivered":
		at(e.DeliveredAt)
	case "refused":
		at(e.RefusedAt)
	case "returned":
		at(e.ReturnedAt)
	case "cancelled":
		at(e.CancelledAt)
	}
	for _, l := range e.Lines {
		fl := factLine{ProductID: l.ProductID, SKU: l.SKU, Qty: l.Qty.String(), UnitCostMinor: l.UnitCostMinor, LineTotal: l.LineTotalMinor}
		if l.ParentProductID != nil {
			fl.ProductID = l.ProductID // keep the variant actually sold; the template is irrelevant to cost
		}
		f.Lines = append(f.Lines, fl)
	}
	return f, nil
}

// linesCost sums unit cost x qty over lines with a known cost. complete is false when any line lacks a cost
// (or the event truncated its lines): the order then falls back to the catalog cost.
func linesCost(lines []factLine, truncated bool) (cost int64, complete bool) {
	complete = !truncated
	for _, l := range lines {
		if l.UnitCostMinor == nil {
			complete = false
			continue
		}
		q, err := qty.Parse(l.Qty)
		if err != nil {
			complete = false
			continue
		}
		cost += mulQty(q, *l.UnitCostMinor)
	}
	return cost, complete
}

// mulQty returns unit x q rounded half to even (q is fixed point with qty.Scale decimals).
func mulQty(q qty.Qty, unit int64) int64 {
	num := new(big.Int).Mul(big.NewInt(q.Raw()), big.NewInt(unit))
	den := big.NewInt(qty.Scale)
	quo, rem := new(big.Int).QuoRem(num, den, new(big.Int))
	twice := new(big.Int).Abs(rem)
	twice.Lsh(twice, 1)
	if c := twice.Cmp(den); c > 0 || (c == 0 && quo.Bit(0) == 1) {
		if num.Sign() < 0 {
			quo.Sub(quo, big.NewInt(1))
		} else {
			quo.Add(quo, big.NewInt(1))
		}
	}
	if !quo.IsInt64() {
		return 0
	}
	return quo.Int64()
}

func (s *service) onOrder(ctx context.Context, e events.Event) error {
	var p orderEvent
	if err := e.Decode(&p); err != nil {
		return events.Permanent(fmt.Errorf("pulse: decode %s: %w", e.Type, err))
	}
	if p.OrderID == uuid.Nil {
		if id, err := uuid.Parse(e.Subject); err == nil {
			p.OrderID = id
		}
	}
	f, err := factsFromOrderEvent(e.Type, e.OccurredAt, p)
	if err != nil {
		return events.Permanent(err)
	}
	return s.projectOrderEvent(ctx, e.TenantID, f)
}

// --- closer.conversation.* ----------------------------------------------------------------------

type conversationEvent struct {
	ConversationID uuid.UUID  `json:"conversation_id"`
	ContactID      *uuid.UUID `json:"contact_id"`
	Channel        string     `json:"channel"`
	Source         string     `json:"source"`
	AdID           *string    `json:"ad_id"`
	CampaignID     *string    `json:"campaign_id"`
	OrderID        *uuid.UUID `json:"order_id"`
	Outcome        string     `json:"outcome"`
	Sandbox        bool       `json:"sandbox"`
}

func (s *service) onConversation(ctx context.Context, e events.Event) error {
	var p conversationEvent
	if err := e.Decode(&p); err != nil {
		return events.Permanent(fmt.Errorf("pulse: decode %s: %w", e.Type, err))
	}
	if p.ConversationID == uuid.Nil || p.Sandbox {
		s.ignored.WithLabelValues("sandbox_or_invalid").Inc()
		return nil // "Try the agent" traffic never skews funnels (D-158)
	}
	ad, camp := deref(p.AdID), deref(p.CampaignID)
	switch e.Type {
	case EvConversationStarted:
		src := p.Source
		if src == "" {
			src = "organic"
		}
		return s.recordConversation(ctx, e.TenantID, conversation{ConversationID: p.ConversationID, ContactID: p.ContactID,
			Channel: p.Channel, Source: src, AdRef: ad, CampaignRef: camp, StartedAt: e.OccurredAt}, ad != "" || camp != "")
	case EvConversationAttributed:
		if ad == "" && camp == "" {
			return nil
		}
		return s.recordConversation(ctx, e.TenantID, conversation{ConversationID: p.ConversationID, ContactID: p.ContactID,
			Channel: p.Channel, Source: "ad", AdRef: ad, CampaignRef: camp, StartedAt: e.OccurredAt}, true)
	case EvConversationClosed:
		if p.OrderID == nil || p.Outcome != "ordered" {
			return nil
		}
		return s.linkOrderConversation(ctx, e.TenantID, *p.OrderID, p.ConversationID)
	}
	return nil
}

// --- checkout.link.* ----------------------------------------------------------------------------

type linkEvent struct {
	JTI            uuid.UUID  `json:"jti"`
	Purpose        string     `json:"purpose"`
	Channel        string     `json:"channel"`
	ConversationID string     `json:"conversation_id"`
	ContactID      *uuid.UUID `json:"contact_id"`
	OrderID        *uuid.UUID `json:"order_id"`
	AmountMinor    *int64     `json:"amount_minor"`
	Currency       string     `json:"currency"`
	OpenedAt       *time.Time `json:"opened_at"`
	CompletedAt    *time.Time `json:"completed_at"`
	Sandbox        bool       `json:"sandbox"`
}

func (s *service) onCheckoutLink(ctx context.Context, e events.Event) error {
	var p linkEvent
	if err := e.Decode(&p); err != nil {
		return events.Permanent(fmt.Errorf("pulse: decode %s: %w", e.Type, err))
	}
	if p.JTI == uuid.Nil || p.Sandbox {
		return nil // test links from closer's sandbox are not carts
	}
	if p.Purpose != "" && p.Purpose != "order" {
		return nil // advance-fee and live-lock links are not carts
	}
	c := cart{JTI: p.JTI, Channel: p.Channel, ContactID: p.ContactID, OrderID: p.OrderID, AmountMinor: p.AmountMinor,
		Currency: strings.ToUpper(p.Currency), IssuedAt: e.OccurredAt}
	if id, err := uuid.Parse(strings.TrimSpace(p.ConversationID)); err == nil {
		c.ConversationID = &id
	}
	switch e.Type {
	case EvLinkOpened:
		c.OpenedAt = firstTime(p.OpenedAt, e.OccurredAt)
	case EvLinkCompleted:
		c.CompletedAt = firstTime(p.CompletedAt, e.OccurredAt)
		c.OpenedAt = p.OpenedAt
	}
	return s.recordCart(ctx, e.TenantID, c)
}

func firstTime(p *time.Time, def time.Time) *time.Time {
	if p != nil && !p.IsZero() {
		return p
	}
	return &def
}

// --- shield.* -----------------------------------------------------------------------------------

type parcelEvent struct {
	OrderID           uuid.UUID `json:"order_id"`
	Courier           string    `json:"courier"`
	CODCollectedMinor int64     `json:"cod_collected_minor"`
	DeliveryFeeMinor  int64     `json:"delivery_fee_minor"`
	ReturnFeeMinor    int64     `json:"return_fee_minor"`
	CODFeeMinor       int64     `json:"cod_fee_minor"`
	Currency          string    `json:"currency"`
}

// Rank of a forward-fee source: a better source always replaces a weaker one, never the other way round.
const (
	rankBooked    = 1
	rankDelivered = 2
	rankSettled   = 3
)

func (s *service) onParcel(ctx context.Context, e events.Event) error {
	var p parcelEvent
	if err := e.Decode(&p); err != nil {
		return events.Permanent(fmt.Errorf("pulse: decode %s: %w", e.Type, err))
	}
	if p.OrderID == uuid.Nil {
		return nil
	}
	upd := costUpdate{Courier: p.Courier}
	pos := func(v int64) *int64 { // courier fees: 0 means "not reported"
		if v > 0 {
			return &v
		}
		return nil
	}
	switch e.Type {
	case EvParcelBooked:
		upd.ForwardFee, upd.ForwardRank = pos(p.DeliveryFeeMinor), rankBooked
	case EvParcelDelivered:
		upd.ForwardFee, upd.ForwardRank = pos(p.DeliveryFeeMinor), rankDelivered
		if p.CODCollectedMinor > 0 {
			v := p.CODCollectedMinor
			upd.CODCollected = &v
		}
	case EvParcelReturned:
		upd.ForwardFee, upd.ForwardRank = pos(p.DeliveryFeeMinor), rankDelivered
		upd.ReturnFee = pos(p.ReturnFeeMinor)
	case EvParcelSettled:
		v := p.DeliveryFeeMinor // a settlement is the courier's final invoice: 0 is a real figure (waived)
		upd.ForwardFee, upd.ForwardRank = &v, rankSettled
		c := p.CODFeeMinor
		upd.CODFee = &c
	}
	return s.applyCostUpdate(ctx, e.TenantID, p.OrderID, upd, e.OccurredAt)
}

type advanceEvent struct {
	AdvanceFeeID uuid.UUID `json:"advance_fee_id"`
	OrderID      uuid.UUID `json:"order_id"`
	AmountMinor  int64     `json:"amount_minor"`
	// RefundedTotalMinor (refunded only): everything refunded of the advance so far. amount_minor is this refund alone,
	// so a second partial refund (payments, or one recorded outside Owletly) must not replace the first.
	RefundedTotalMinor int64 `json:"refunded_total_minor"`
}

func (s *service) onAdvance(ctx context.Context, e events.Event) error {
	var p advanceEvent
	if err := e.Decode(&p); err != nil {
		return events.Permanent(fmt.Errorf("pulse: decode %s: %w", e.Type, err))
	}
	if p.OrderID == uuid.Nil || p.AdvanceFeeID == uuid.Nil {
		return nil
	}
	upd := costUpdate{}
	switch e.Type {
	case EvAdvancePaid:
		upd.AdvancePaid = map[string]int64{p.AdvanceFeeID.String(): p.AmountMinor}
	case EvAdvanceRefunded:
		upd.AdvanceRefunded = map[string]int64{p.AdvanceFeeID.String(): max(p.AmountMinor, p.RefundedTotalMinor)}
	}
	return s.applyCostUpdate(ctx, e.TenantID, p.OrderID, upd, e.OccurredAt)
}

// --- stock.move.completed -----------------------------------------------------------------------

type stockMoveEvent struct {
	OperationID    uuid.UUID  `json:"operation_id"`
	MoveID         uuid.UUID  `json:"move_id"`
	Kind           string     `json:"kind"`
	Ref            string     `json:"ref"`
	OrderID        *uuid.UUID `json:"order_id"`
	TotalCostMinor int64      `json:"total_cost_minor"`
	DoneAt         time.Time  `json:"done_at"`
}

func (s *service) onStockMove(ctx context.Context, e events.Event) error {
	var p stockMoveEvent
	if err := e.Decode(&p); err != nil {
		return events.Permanent(fmt.Errorf("pulse: decode %s: %w", e.Type, err))
	}
	if p.Kind != "outgoing" && p.Kind != "return" {
		return nil // receipts, adjustments and transfers carry no order cost
	}
	orderID := p.OrderID
	if orderID == nil { // refs of sales operations are "order:<uuid>[:suffix]"
		if rest, ok := strings.CutPrefix(p.Ref, "order:"); ok && len(rest) >= 36 {
			if id, err := uuid.Parse(rest[:36]); err == nil {
				orderID = &id
			}
		}
	}
	if orderID == nil {
		return nil
	}
	op := p.OperationID
	if op == uuid.Nil {
		op = p.MoveID
	}
	if op == uuid.Nil {
		return nil
	}
	done := p.DoneAt
	if done.IsZero() {
		done = e.OccurredAt
	}
	return s.applyStockMove(ctx, e.TenantID, stockMove{OperationID: op, OrderID: *orderID, Kind: p.Kind, CostMinor: p.TotalCostMinor, DoneAt: done})
}

// --- publishing ---------------------------------------------------------------------------------

type attributionPayload struct {
	OrderID     uuid.UUID  `json:"order_id"`
	CampaignID  *uuid.UUID `json:"campaign_id"`
	AdID        *uuid.UUID `json:"ad_id,omitempty"`
	Model       string     `json:"model"`
	Weight      float64    `json:"weight"`
	CampaignRef string     `json:"campaign_ref,omitempty"`
	AdRef       string     `json:"ad_ref,omitempty"`
}

type adSpendPayload struct {
	AdAccountID    uuid.UUID `json:"ad_account_id"`
	From           string    `json:"from"`
	To             string    `json:"to"`
	SpendMinor     int64     `json:"spend_minor"`
	Currency       string    `json:"currency"`
	SpendBaseMinor int64     `json:"spend_base_minor"`
	Rows           int       `json:"rows"`
}

type profitPayload struct {
	Date            string `json:"date"`
	RevenueMinor    int64  `json:"revenue_minor"`
	COGSMinor       int64  `json:"cogs_minor"`
	DeliveryMinor   int64  `json:"delivery_minor"`
	RefusalLossMin  int64  `json:"refusal_loss_minor"`
	AdSpendMinor    int64  `json:"ad_spend_minor"`
	FeesMinor       int64  `json:"fees_minor"`
	PackagingMinor  int64  `json:"packaging_minor"`
	NetProfitMinor  int64  `json:"net_profit_minor"`
	Currency        string `json:"currency"`
	Orders          int    `json:"orders"`
	DeliveredOrders int    `json:"delivered"`
}

type alertPayload struct {
	Kind       string         `json:"kind"`
	CampaignID *uuid.UUID     `json:"campaign_id"`
	Date       string         `json:"date"`
	Detail     map[string]any `json:"detail"`
}

// publish writes one pulse event to the outbox inside tx.
func (s *service) publish(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, typ, subject string, data any) error {
	evt, err := events.New(tenantID, typ, subject, data)
	if err != nil {
		return err
	}
	evt.OccurredAt = s.now()
	return s.d.Bus.PublishTx(ctx, tx, evt)
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

// dayOf renders the calendar day of t in loc, the workspace's zone (YYYY-MM-DD).
func dayOf(t time.Time, loc *time.Location) string { return clock.DateIn(t, loc) }

// parseQty parses a decimal quantity string ("2", "1.5").
func parseQty(s string) (qty.Qty, error) { return qty.Parse(s) }
