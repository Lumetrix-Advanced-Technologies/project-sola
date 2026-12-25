package checkout

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/events"
)

// Events published by checkout (kb/architecture/event-catalog.md §3.7).
const (
	EventLinkIssued         = "checkout.link.issued"
	EventLinkOpened         = "checkout.link.opened"
	EventLinkCompleted      = "checkout.link.completed"
	EventLinkExpired        = "checkout.link.expired"
	EventLinkRevoked        = "checkout.link.revoked"
	EventSubmissionReceived = "checkout.submission.received"
)

// Events consumed by checkout.
const (
	EvLiveLockExpired    = "live.lock.expired"
	EvLiveLockReleased   = "live.lock.released"
	EvOrderCancelled     = "sales.order.cancelled"
	EvAdvanceFeePaid     = "shield.advance_fee.paid"
	EvAdvanceFeeExpired  = "shield.advance_fee.expired"
	EvContactArchived    = "crm.contact.archived"
	subRevokeLink        = "revoke_link"
	subOrderCancelled    = "revoke_for_cancelled_order"
	subAdvanceFeePaid    = "complete_advance_link"
	subAdvanceFeeExpired = "revoke_expired_advance_link"
	subForgetDevices     = "forget_erased_devices"
)

func publishedEvents() []string {
	return []string{EventLinkIssued, EventLinkOpened, EventLinkCompleted, EventLinkExpired, EventLinkRevoked, EventSubmissionReceived}
}

func consumedEvents() []string {
	return append([]string{EvLiveLockExpired, EvLiveLockReleased, EvOrderCancelled, EvAdvanceFeePaid, EvAdvanceFeeExpired, EvContactArchived},
		paymentEvents...)
}

// Payloads. They carry ids, purposes and timestamps only: never the token (it is a bearer secret), never
// a name, phone or address (event-catalog conventions §2.5). jti is the link id.

// eventPurpose is the purpose pair every checkout event carries. purpose uses the enum of the event catalog
// (kb/architecture/event-catalog.md §3.7: "order" | "advance_fee" | "live_lock", plus the additive
// "order_status"), which is what consumers such as pulse filter on; link_purpose is the module's own purpose
// (checkout | live_checkout | advance_fee | order_status, the contracts.Link* constants) for consumers that need
// the finer distinction.
type eventPurpose struct {
	Purpose     string `json:"purpose"`
	LinkPurpose string `json:"link_purpose"`
}

func purposeOf(linkPurpose string) eventPurpose {
	return eventPurpose{Purpose: catalogPurpose(linkPurpose), LinkPurpose: linkPurpose}
}

// catalogPurpose maps a link purpose onto the event catalog's enum.
func catalogPurpose(p string) string {
	switch p {
	case PurposeCheckout:
		return "order"
	case PurposeLiveCheckout:
		return "live_lock"
	}
	return p // advance_fee is the same word; order_status is an additive value (catalog §6 rule 1)
}

// linkContext is what a consumer needs to correlate an event with the thing it cares about without having
// stored the link id: closer matches conversation_id / contact_id, live matches reservation_ref /
// live_session_id. IssueOrderLink returns only a URL and a token, so the jti is not known to the issuer.
type linkContext struct {
	ContactID      *uuid.UUID `json:"contact_id,omitempty"`
	ConversationID string     `json:"conversation_id,omitempty"`
	LiveSessionID  *uuid.UUID `json:"live_session_id,omitempty"`
	ReservationRef string     `json:"reservation_ref,omitempty"`
	Sandbox        bool       `json:"sandbox,omitempty"` // a test link (funnels ignore it)
}

func contextOf(l Link) linkContext {
	return linkContext{ContactID: l.ContactID, ConversationID: l.Source.ConversationID, LiveSessionID: l.Source.LiveSessionID,
		ReservationRef: l.ReservationRef, Sandbox: l.Source.Sandbox}
}

type linkIssuedData struct {
	eventPurpose
	JTI            uuid.UUID         `json:"jti"`
	Kind           string            `json:"kind"`
	Ref            string            `json:"ref"` // order id, or the stock reservation ref; "" for a plain cart link
	OrderID        *uuid.UUID        `json:"order_id,omitempty"`
	ContactID      *uuid.UUID        `json:"contact_id,omitempty"`
	ParentJTI      *uuid.UUID        `json:"parent_jti,omitempty"`
	Channel        contracts.Channel `json:"channel"`
	ConversationID string            `json:"conversation_id,omitempty"`
	LiveSessionID  *uuid.UUID        `json:"live_session_id,omitempty"`
	AmountMinor    *int64            `json:"amount_minor,omitempty"`
	Currency       string            `json:"currency,omitempty"`
	Lines          int               `json:"lines"`
	ExpiresAt      time.Time         `json:"expires_at"`
	Sandbox        bool              `json:"sandbox,omitempty"` // a test link (funnels ignore it)
}

type linkOpenedData struct {
	linkContext
	eventPurpose
	JTI            uuid.UUID `json:"jti"`
	Channel        string    `json:"channel"`
	OpenedAt       time.Time `json:"opened_at"`
	UserAgentClass string    `json:"user_agent_class"` // mobile | desktop
}

type linkCompletedData struct {
	linkContext
	eventPurpose
	JTI      uuid.UUID  `json:"jti"`
	OrderID  *uuid.UUID `json:"order_id,omitempty"`
	Channel  string     `json:"channel"`
	Outcome  string     `json:"outcome,omitempty"` // order_created | order_updated | advance_paid
	OpenedAt *time.Time `json:"opened_at,omitempty"`
	At       time.Time  `json:"completed_at"`
}

type linkExpiredData struct {
	linkContext
	eventPurpose
	JTI       uuid.UUID `json:"jti"`
	Ref       string    `json:"ref"`
	Channel   string    `json:"channel"`
	Opened    bool      `json:"opened"`
	ExpiresAt time.Time `json:"expires_at"`
}

type linkRevokedData struct {
	linkContext
	eventPurpose
	JTI    uuid.UUID `json:"jti"`
	Ref    string    `json:"ref"`
	Reason string    `json:"reason"`
}

type submissionData struct {
	linkContext
	SubmissionID uuid.UUID `json:"submission_id"`
	LinkJTI      uuid.UUID `json:"link_jti"`
	eventPurpose
	Channel       string     `json:"channel"`
	OrderID       *uuid.UUID `json:"order_id,omitempty"`
	Outcome       string     `json:"outcome"` // order_created | order_updated | rejected
	RejectCode    string     `json:"reject_code,omitempty"`
	PaymentMethod string     `json:"payment_method,omitempty"`
	At            time.Time  `json:"submitted_at"`
}

// linkRef is the "ref" of a link in events: the order it points at, else the stock reservation.
func linkRef(l Link) string {
	switch {
	case l.OrderID != nil && l.Kind == KindOrder:
		return l.OrderID.String()
	case l.ReservationRef != "":
		return l.ReservationRef
	}
	return ""
}

// publish writes one event to the outbox inside tx (the business transaction).
func (s *service) publish(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, typ string, subject uuid.UUID, data any) error {
	e, err := events.New(tenantID, typ, subject.String(), data)
	if err != nil {
		return err
	}
	return s.d.Bus.PublishTx(ctx, tx, e)
}

// Subscriptions implements module.Subscriber.
func (m *Module) Subscriptions() []events.Subscription {
	return []events.Subscription{
		{Name: subRevokeLink, Types: []string{EvLiveLockExpired, EvLiveLockReleased}, Handler: m.svc.onLiveLockEnded},
		{Name: subOrderCancelled, Types: []string{EvOrderCancelled}, Handler: m.svc.onOrderCancelled},
		{Name: subAdvanceFeePaid, Types: []string{EvAdvanceFeePaid}, Handler: m.svc.onAdvanceFeePaid},
		{Name: subAdvanceFeeExpired, Types: []string{EvAdvanceFeeExpired}, Handler: m.svc.onAdvanceFeeExpired},
		{Name: subOnlinePayment, Types: paymentEvents, Handler: m.svc.onPaymentEvent},
		{Name: subForgetDevices, Types: []string{EvContactArchived}, Handler: m.svc.onContactErased},
	}
}

// onLiveLockEnded revokes the checkout link of a live stock lock that expired or was released: the
// reservation is gone, so the link must not sell it (event-catalog §4: checkout__revoke_link).
func (s *service) onLiveLockEnded(ctx context.Context, e events.Event) error {
	var d struct {
		ReservationRef string `json:"reservation_ref"`
		LockID         string `json:"lock_id"`
	}
	if err := e.Decode(&d); err != nil {
		return events.Permanent(errBadPayload(e.Type))
	}
	ref, err := normRef("reservation_ref", d.ReservationRef)
	if err != nil || ref == "" {
		return events.Permanent(errBadPayload(e.Type))
	}
	reason := "live_lock_expired"
	if e.Type == EvLiveLockReleased {
		reason = "live_lock_released"
	}
	_, err = s.revokeByRef(ctx, e.TenantID, refFilter{ReservationRef: ref, Purposes: []string{PurposeLiveCheckout}}, reason)
	return err
}

// onOrderCancelled revokes the actionable links of a cancelled order (a draft-order confirmation link, an
// advance-fee link). The order-status link stays: it is how the customer sees "cancelled".
func (s *service) onOrderCancelled(ctx context.Context, e events.Event) error {
	var d struct {
		OrderID uuid.UUID `json:"order_id"`
	}
	if err := e.Decode(&d); err != nil || d.OrderID == uuid.Nil {
		return events.Permanent(errBadPayload(e.Type))
	}
	if _, err := s.revokeByRef(ctx, e.TenantID, refFilter{OrderID: &d.OrderID,
		Purposes: []string{PurposeCheckout, PurposeLiveCheckout, PurposeAdvanceFee}}, "order_cancelled"); err != nil {
		return err
	}
	return s.onlineOrderCancelled(ctx, e.TenantID, d.OrderID) // a pay-first order cancelled before it was paid
}

// onAdvanceFeePaid completes the advance-fee links of the order: the fee is paid, the link is done. A payment shield
// keeps unallocated (shield's additive `unallocated: true`: an older attempt paid after a newer one was created, a
// wrong amount, a second payment) is not applied to the order, which still waits for its fee: the link the
// customer pays on now stays payable.
func (s *service) onAdvanceFeePaid(ctx context.Context, e events.Event) error {
	var d struct {
		OrderID     uuid.UUID `json:"order_id"`
		Unallocated bool      `json:"unallocated"`
	}
	if err := e.Decode(&d); err != nil || d.OrderID == uuid.Nil {
		return events.Permanent(errBadPayload(e.Type))
	}
	if d.Unallocated {
		return nil
	}
	return s.completeByOrder(ctx, e.TenantID, d.OrderID, PurposeAdvanceFee, "advance_paid")
}

// onAdvanceFeeExpired revokes the order's advance-fee links: the fee window closed.
func (s *service) onAdvanceFeeExpired(ctx context.Context, e events.Event) error {
	var d struct {
		OrderID uuid.UUID `json:"order_id"`
	}
	if err := e.Decode(&d); err != nil || d.OrderID == uuid.Nil {
		return events.Permanent(errBadPayload(e.Type))
	}
	_, err := s.revokeByRef(ctx, e.TenantID, refFilter{OrderID: &d.OrderID, Purposes: []string{PurposeAdvanceFee}}, "advance_fee_expired")
	return err
}
