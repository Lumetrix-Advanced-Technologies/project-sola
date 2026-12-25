package pilot

import (
	"context"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// The deterministic rules (task C4, ADR-0030 §5): "AI proposes, core disposes" (D-1681), and at launch the proposer
// is core itself. Each rule reads one kind of source event and proposes exactly one catalogue action with an input it
// builds from the event's ids and fixed text — never from a customer's words, so nothing a customer writes can steer
// what the autopilot does — and a dedupe key that makes it propose at most once per entity (or per event). A rule may
// ask an owning module's read port whether its condition still holds (an order still a draft); it never writes, and
// what happens to its proposal is the owner policy's (policy.go Decide) and the executor's (execute.go). A brain
// proposer (/v1/propose) comes later and stays inside the same closed catalogue.
//
// Four of the seven catalogue actions have a rule. Three have none, each for a reason a test pins (rules_test.go):
//   - shield.advance.record_refund: recording a refund needs the provider's transaction id of a refund the MERCHANT
//     made from their own account (D-587), which no event carries; a rule that made one up would record a refund that
//     never happened.
//   - shield.order.hold: shield asks for a review (shield.verification.review_requested) only when its own flow could
//     not settle the order (fraud-scoring §10): a call is impossible (no callable phone, telephony not configured, no
//     action tokens for the call, voice confirmation off), the merchant chose a person after the last unanswered call
//     (voice_exhausted_action = manual_review), or the order waits for its advance (advance_required, where shield
//     refuses voice_confirm). No fixed hold decision settles any of them: approving, cancelling or asking for an
//     advance is a person's call.
//   - closer.conversation.reply: every closer.conversation.handed_off is either a person taking a conversation over
//     from the inbox (they answer) or an AI turn whose own message already tells the customer a person will answer (the
//     handoff is published in that message's transaction; at zero tokens it is the fixed holding reply), so a fixed
//     acknowledgement would only say it twice.
// They are proposed by a person or, later, by an approval (C5) or the brain, inside the same closed catalogue.
//
// The plan's other sources need no rule of their own: a channel order (connect.order.imported) is imported by sales
// straight into ready_for_dispatch (no confirmation; Orders.ImportOrder), so book_ready_order reads its
// sales.order.ready_for_dispatch like any other; books.invoice.overdue and payments.payout.* are not published by any
// module, and no catalogue action answers them (ADR-0030 §5).

// Rule names (the subscription "pilot__<name>" and the proposal's rule).
const (
	RuleConfirmNewDraft      = "confirm_new_draft"
	RuleBookReadyOrder       = "book_ready_order"
	RuleSendReorderPO        = "send_reorder_po"
	RulePublishApprovedDraft = "publish_approved_draft"
)

// Source event types the rules read (their producers own them; event-catalog §3).
const (
	evOrderCreated = "sales.order.created"
	evOrderReady   = "sales.order.ready_for_dispatch"
	evPOCreated    = "stock.purchase_order.created"
)

// flagShieldAutoDispatch is shield's own auto-dispatch: when it is on, shield books every ready order itself and the
// autopilot leaves the booking to it.
const flagShieldAutoDispatch = "shield.auto_dispatch"

// candidate is what a rule proposes.
type candidate struct {
	Action    string
	Input     map[string]any
	DedupeKey string
	Subject   string
	BranchID  *uuid.UUID
	Amount    *money.Amount // nil: the proposal carries none (a money-out action is then never "act", Decide)
}

// rule is one deterministic rule.
type rule struct {
	Name   string
	Action string
	Types  []string
	// When is the rule's condition, Doc what it proposes (both listed by GET /v1/pilot/proposals and the module doc).
	When string
	Doc  string
	// propose builds the candidate from the event (ok false: the event is not one the rule acts on).
	propose func(ctx context.Context, s *service, e events.Event) (candidate, bool, error)
	// still re-checks the condition just before the action runs (nil: nothing to re-check). false: skipped.
	still func(ctx context.Context, s *service, tenantID uuid.UUID, p Proposal) (bool, error)
}

// RuleView is a rule as the API lists it.
type RuleView struct {
	Name   string   `json:"name"`
	Action string   `json:"action"`
	Events []string `json:"events"`
	When   string   `json:"when"`
	Does   string   `json:"does"`
}

// Rules lists the deterministic rules.
func Rules() []RuleView {
	out := make([]RuleView, 0, len(rules))
	for _, r := range rules {
		out = append(out, RuleView{Name: r.Name, Action: r.Action, Events: append([]string(nil), r.Types...), When: r.When, Does: r.Doc})
	}
	return out
}

// ruleByName finds a rule.
func ruleByName(name string) (*rule, bool) {
	for _, r := range rules {
		if r.Name == name {
			return r, true
		}
	}
	return nil, false
}

// consumedTypes is every source event type the rules read (the manifest's Consumes).
func consumedTypes() []string {
	var out []string
	seen := map[string]bool{}
	for _, r := range rules {
		for _, t := range r.Types {
			if !seen[t] {
				seen[t] = true
				out = append(out, t)
			}
		}
	}
	return out
}

var rules = []*rule{
	{Name: RuleConfirmNewDraft, Action: "sales.order.confirm", Types: []string{evOrderCreated},
		When: "a new draft order (not demo data, not a counter sale, not a channel import), still a draft",
		Doc:  "confirm it (stock reserved, shield's COD check runs), weighed at the order's total",
		propose: func(ctx context.Context, s *service, e events.Event) (candidate, bool, error) {
			var p orderEvent
			if err := e.Decode(&p); err != nil || p.OrderID == uuid.Nil {
				return candidate{}, false, nil
			}
			if p.ToStatus != contracts.StatusDraft || p.Seeded || p.Forced || p.counter() || p.Snapshot.Source.Marketplace != nil {
				return candidate{}, false, nil
			}
			o, ok, err := s.order(ctx, e.TenantID, p.OrderID)
			if err != nil || !ok || o.Status != contracts.StatusDraft {
				return candidate{}, false, err
			}
			return candidate{Action: "sales.order.confirm", DedupeKey: p.OrderID.String(), Subject: p.OrderID.String(), BranchID: orderBranch(o),
				Amount: orderAmount(o),
				Input:  map[string]any{"order_id": p.OrderID.String(), "reason": "Confirmed by the autopilot (rule " + RuleConfirmNewDraft + ")"}}, true, nil
		},
		still: func(ctx context.Context, s *service, tid uuid.UUID, p Proposal) (bool, error) {
			return s.orderIn(ctx, tid, uuidOf(p.Subject), contracts.StatusDraft)
		}},
	{Name: RuleBookReadyOrder, Action: "shield.courier.book", Types: []string{evOrderReady},
		When: "an order is ready for dispatch, shield's own auto-dispatch is off, the merchant ships it (not the channel, not a counter sale) and it has no parcel yet",
		Doc:  "book its courier with the workspace's default courier, weighed at the order's total",
		propose: func(ctx context.Context, s *service, e events.Event) (candidate, bool, error) {
			var p orderEvent
			if err := e.Decode(&p); err != nil || p.OrderID == uuid.Nil {
				return candidate{}, false, nil
			}
			if p.Seeded || p.counter() || (p.Snapshot.Source.Marketplace != nil && p.Snapshot.Source.Marketplace.FulfilledByChannel) ||
				s.d.Flags.Enabled(ctx, e.TenantID, flagShieldAutoDispatch) {
				return candidate{}, false, nil
			}
			o, ok, err := s.order(ctx, e.TenantID, p.OrderID)
			if err != nil || !ok || !unbooked(o) {
				return candidate{}, false, err
			}
			return candidate{Action: "shield.courier.book", DedupeKey: p.OrderID.String(), Subject: p.OrderID.String(), BranchID: orderBranch(o),
				Amount: orderAmount(o), Input: map[string]any{"order_id": p.OrderID.String()}}, true, nil
		},
		still: func(ctx context.Context, s *service, tid uuid.UUID, p Proposal) (bool, error) {
			return s.unbookedReady(ctx, tid, uuidOf(p.Subject))
		}},
	{Name: RuleSendReorderPO, Action: "stock.purchase_order.send", Types: []string{evPOCreated},
		When: "stock's reorder rules drafted a purchase order (origin reorder), still a draft",
		Doc: "send it to its supplier, in the branch of the warehouse it is received into. Money out of an amount the " +
			"proposal does not know (the reorder tick tops the draft up until it is sent), so it is never \"act\": a person " +
			"approves it with two steps",
		propose: func(ctx context.Context, s *service, e events.Event) (candidate, bool, error) {
			var p struct {
				POID uuid.UUID `json:"po_id"`
			}
			if err := e.Decode(&p); err != nil || p.POID == uuid.Nil {
				return candidate{}, false, nil
			}
			// the origin, the state and the branch are stock's, never the event's copy
			po, ok, err := s.purchaseOrder(ctx, e.TenantID, p.POID)
			if err != nil || !ok || po.Origin != contracts.POOriginReorder || po.State != contracts.POStateDraft {
				return candidate{}, false, err
			}
			return candidate{Action: "stock.purchase_order.send", DedupeKey: p.POID.String(), Subject: p.POID.String(),
				BranchID: nonNil(po.BranchID), Input: map[string]any{"po_id": p.POID.String()}}, true, nil
		},
		still: func(ctx context.Context, s *service, tid uuid.UUID, p Proposal) (bool, error) {
			po, ok, err := s.purchaseOrder(ctx, tid, uuidOf(p.Subject))
			return ok && po.State == contracts.POStateDraft, err
		}},
	{Name: RulePublishApprovedDraft, Action: "connect.listing_draft.publish", Types: []string{contracts.EventConnectListingDraftApproved},
		When: "a person approved an AI listing draft",
		Doc:  "publish it to its channel",
		propose: func(_ context.Context, _ *service, e events.Event) (candidate, bool, error) {
			var p contracts.ListingDraftEvent
			if err := e.Decode(&p); err != nil || p.DraftID == uuid.Nil {
				return candidate{}, false, nil
			}
			return candidate{Action: "connect.listing_draft.publish", DedupeKey: p.DraftID.String(), Subject: p.DraftID.String(),
				Input: map[string]any{"draft_id": p.DraftID.String()}}, true, nil
		}},
}

// orderEvent is the part of sales' common order payload (event-catalog §3.5) the rules read to pick their events. What a
// proposal is weighed at — the order's branch and total — comes from the order as sales holds it (Orders.GetOrder,
// orderBranch and orderAmount), never from the event's copy, so an event that disagreed with its order (the actions red
// team forges them, task C9) could not move a proposal to another branch's policy or under a limit.
type orderEvent struct {
	OrderID  uuid.UUID               `json:"order_id"`
	ToStatus contracts.OrderStatus   `json:"to_status"`
	Channel  contracts.Channel       `json:"channel"`
	Seeded   bool                    `json:"seeded"`
	Forced   bool                    `json:"forced"`
	Snapshot contracts.OrderSnapshot `json:"snapshot"`
}

func (p orderEvent) counter() bool {
	return p.Channel == contracts.ChannelPOS || p.Snapshot.Source.POSSaleID != nil
}

// orderBranch is the branch an order belongs to (nil: none recorded, the workspace's policy decides).
func orderBranch(o contracts.OrderSnapshot) *uuid.UUID { return nonNil(o.BranchID) }

// orderAmount is an order's total (nil without a currency: an amount limit then refuses, fail closed).
func orderAmount(o contracts.OrderSnapshot) *money.Amount {
	cur := o.Currency
	if cur == "" {
		cur = o.Totals.Total.Currency
	}
	return amountOf(o.Totals.Total.Minor, cur)
}

func nonNil(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}
	return &id
}

func uuidOf(s string) uuid.UUID {
	id, _ := uuid.Parse(s)
	return id
}

// amountOf is an order's amount (nil without a currency).
func amountOf(minor int64, currency string) *money.Amount {
	if currency == "" || minor < 0 {
		return nil
	}
	a := money.New(minor, currency)
	return &a
}

// order reads an order through sales' Orders port (ok false: no such order). Without the port the rules that need it
// propose nothing (fail closed).
func (s *service) order(ctx context.Context, tenantID, id uuid.UUID) (contracts.OrderSnapshot, bool, error) {
	if id == uuid.Nil {
		return contracts.OrderSnapshot{}, false, nil
	}
	orders := s.orders
	if orders == nil {
		var err error
		if orders, err = ports.Get[contracts.Orders](s.d.Ports); err != nil {
			return contracts.OrderSnapshot{}, false, nil
		}
	}
	o, err := orders.GetOrder(ctx, tenantID, id)
	if err != nil {
		if apperr.IsNotFound(err) {
			return contracts.OrderSnapshot{}, false, nil
		}
		return contracts.OrderSnapshot{}, false, err
	}
	return o, true, nil
}

// purchaseOrder reads a purchase order through stock's PurchaseOrders port (ok false: no such PO in the workspace).
// Without the port the reorder rule proposes nothing (fail closed).
func (s *service) purchaseOrder(ctx context.Context, tenantID, id uuid.UUID) (contracts.PurchaseOrderSnapshot, bool, error) {
	if id == uuid.Nil {
		return contracts.PurchaseOrderSnapshot{}, false, nil
	}
	pos := s.purchaseOrders
	if pos == nil {
		var err error
		if pos, err = ports.Get[contracts.PurchaseOrders](s.d.Ports); err != nil {
			return contracts.PurchaseOrderSnapshot{}, false, nil
		}
	}
	po, err := pos.GetPurchaseOrder(ctx, tenantID, id)
	if err != nil {
		if apperr.IsNotFound(err) {
			return contracts.PurchaseOrderSnapshot{}, false, nil
		}
		return contracts.PurchaseOrderSnapshot{}, false, err
	}
	return po, true, nil
}

// orderIn reports whether the order exists and is in status st.
func (s *service) orderIn(ctx context.Context, tenantID, id uuid.UUID, st contracts.OrderStatus) (bool, error) {
	o, ok, err := s.order(ctx, tenantID, id)
	return ok && o.Status == st, err
}

// unbookedReady reports whether the order is ready for dispatch without a parcel (no tracking id yet).
func (s *service) unbookedReady(ctx context.Context, tenantID, id uuid.UUID) (bool, error) {
	o, ok, err := s.order(ctx, tenantID, id)
	return ok && unbooked(o), err
}

func unbooked(o contracts.OrderSnapshot) bool {
	return o.Status == contracts.StatusReadyForDispatch && o.TrackingID == ""
}
