package shield_test

import (
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/messaging"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/modules/notify"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// TestAdvanceRefundsOnCancellation: a paid advance of a cancelled order goes back to the shopper — automatically,
// in full, to the same payment, within the Bangladeshi deadline (3 days; 72 h for force majeure / out of stock);
// with automatic refunds off the deadline raises refund_overdue; bKash refunds stop after 60 days.
func TestAdvanceRefundsOnCancellation(t *testing.T) {
	h := newPayHarness(t)
	o, token := h.advanceOrder(t, "+8801711000453", 150000, 12000)
	h.complete(t, h.payWith(t, token, ""), payment.OutcomeApprove)
	if st := h.orders.status(o.ID); st != contracts.StatusReadyForDispatch {
		t.Fatalf("paid: %s", st)
	}
	now := h.env.Clock.Now()
	h.orders.setStatus(o.ID, contracts.StatusCancelled)
	h.orderEvent(t, o, contracts.StatusCancelled, map[string]any{"cancel_reason": "customer changed their mind"})
	h.settle(t)
	due := h.outbox(t, h.env.Tenant, shield.EvAdvanceRefundDue)
	if len(due) != 1 || due[0]["automatic"] != true || due[0]["amount_minor"].(float64) != 12000 || due[0]["rail"] != "payments" {
		t.Fatalf("refund_due %+v", due)
	}
	if at, _ := time.Parse(time.RFC3339Nano, due[0]["due_at"].(string)); at.Sub(now).Round(time.Hour) != 3*24*time.Hour {
		t.Fatalf("due_at %v (cancelled at %v): want 3 days", at, now)
	}
	adv := h.view(t, o.ID).Advances[0]
	if adv.Status != shield.PayRefunded || adv.RefundedAmountMinor == nil || *adv.RefundedAmountMinor != 12000 || adv.RefundDueAt != nil || adv.NetPaid() != 0 {
		t.Fatalf("after the automatic refund %+v", adv)
	}
	rf := h.outbox(t, h.env.Tenant, shield.EvAdvanceRefunded)
	if len(rf) != 1 || rf[0]["rail"] != "payments" || rf[0]["amount_minor"].(float64) != 12000 {
		t.Fatalf("refunded events %+v", rf)
	}
	if as := h.attemptsOf(t, o.ID); len(as) != 1 || as[0].AmountRefunded.Minor != 12000 || as[0].Status != contracts.PaymentRefunded {
		t.Fatalf("payments attempt after refund %+v", as)
	}
	// a redelivered refund changes nothing
	republish(t, h.env, h.env.Tenant, contracts.EventPaymentRefunded, nil)
	h.settle(t)
	if n := len(h.outbox(t, h.env.Tenant, shield.EvAdvanceRefunded)); n != 1 {
		t.Fatalf("refunded events after redelivery: %d", n)
	}
	h.advance(t, 4*24*time.Hour)
	if n := len(h.outbox(t, h.env.Tenant, shield.EvAdvanceRefundOverdue)); n != 0 {
		t.Fatalf("overdue after a refund: %d", n)
	}

	// out of stock (force majeure clock: 72 h) with automatic refunds off: the deadline raises an alert
	h.setSettings(t, h.env.Tenant, map[string]any{"advance_refund_on_cancel": false, "advance_refund_due_days": 5})
	o2, tok2 := h.advanceOrder(t, "+8801711000463", 150000, 12000)
	h.complete(t, h.payWith(t, tok2, ""), payment.OutcomeApprove)
	h.orders.setStatus(o2.ID, contracts.StatusCancelled)
	h.orderEvent(t, o2, contracts.StatusCancelled, map[string]any{"cancel_reason": "out_of_stock"})
	h.settle(t)
	a2 := h.view(t, o2.ID).Advances[0]
	if a2.Status != shield.PayPaid || a2.RefundDueAt == nil || a2.RefundDueAt.Sub(h.env.Clock.Now()).Round(time.Hour) != 72*time.Hour {
		t.Fatalf("force majeure clock %+v", a2)
	}
	h.advance(t, 73*time.Hour)
	if od := h.outbox(t, h.env.Tenant, shield.EvAdvanceRefundOverdue); len(od) != 1 || od[0]["advance_fee_id"] != a2.ID.String() {
		t.Fatalf("overdue %+v", od)
	}
	rec := h.do(t, "POST", "/v1/shield/advance-payments/"+a2.ID.String()+"/refund", map[string]any{"reason": "out of stock, refunded late"})
	if p := testkit.StatusJSON[shield.AdvancePayment](t, rec, 200); p.Status != shield.PayRefunded || p.RefundDueAt != nil {
		t.Fatalf("manual refund %+v", p)
	}

	// bKash refunds a payment only within 60 days (legal §5 A10)
	o3, tok3 := h.advanceOrder(t, "+8801711000473", 150000, 12000)
	h.complete(t, h.payWith(t, tok3, ""), payment.OutcomeApprove)
	h.env.Clock.Advance(61 * 24 * time.Hour)
	a3 := h.view(t, o3.ID).Advances[0]
	rec = h.do(t, "POST", "/v1/shield/advance-payments/"+a3.ID.String()+"/refund", map[string]any{"reason": "late return"})
	if rec.Code != 422 || testkit.ProblemCode(rec) != "refund_window_closed" {
		t.Fatalf("refund after 60 days: %d %s", rec.Code, rec.Body.String())
	}
}

// notices are the messages notify queued for the tenant from one template, oldest first.
func (h *payHarness) notices(t *testing.T, template string) []notify.Message {
	t.Helper()
	var out []notify.Message
	must.NoErr(t, h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(h.ctx, `SELECT channel, recipient, subject, body_text, coalesce(dedupe_key,'') FROM notify.messages
			WHERE tenant_id=$1 AND template=$2 ORDER BY created_at, id`, h.env.Tenant, template)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			m := notify.Message{Template: template}
			if err := rows.Scan(&m.Channel, &m.Recipient, &m.Subject, &m.BodyText, &m.DedupeKey); err != nil {
				return err
			}
			out = append(out, m)
		}
		return rows.Err()
	}))
	return out
}

// TestAdvanceRefundAlertsReachTheOwners (BUG-0503): money owed back to a shopper reaches the workspace's owners through
// the real notify module — a refund to make by hand (automatic refunds off, or the automatic refund refused for good)
// and, urgently, a deadline passed with the money still held — once each, however often the events are delivered.
func TestAdvanceRefundAlertsReachTheOwners(t *testing.T) {
	h := newPayHarness(t, notify.NewWithConfig(messaging.Config{}))
	h.setSettings(t, h.env.Tenant, map[string]any{"advance_refund_on_cancel": false})
	o, tok := h.advanceOrder(t, "+8801711000843", 150000, 12000)
	h.complete(t, h.payWith(t, tok, ""), payment.OutcomeApprove)
	h.orders.setStatus(o.ID, contracts.StatusCancelled)
	cancel := func(o contracts.OrderSnapshot) {
		h.orderEvent(t, o, contracts.StatusCancelled, map[string]any{"cancel_reason": "customer changed their mind"})
		h.settle(t)
	}
	cancel(o)
	if due := h.outbox(t, h.env.Tenant, shield.EvAdvanceRefundDue); len(due) != 1 || due[0]["order_number"] != o.Number || due[0]["automatic"] != false {
		t.Fatalf("refund_due %+v", due)
	}
	due := h.notices(t, notify.TplAdvanceRefundDue)
	if len(due) != 1 || due[0].Recipient != "owner@shop.test" || !strings.Contains(due[0].Subject, "BDT 120.00") ||
		!strings.Contains(due[0].BodyText, o.Number) || !strings.Contains(due[0].BodyText, "customer changed their mind") ||
		!strings.Contains(due[0].BodyText, "/shield/orders/"+o.ID.String()) {
		t.Fatalf("refund due notice %+v", due)
	}
	// the cancellation delivered again (refund_due may be published again, BUG-0546): nothing new reaches the owner
	cancel(o)
	if n := len(h.notices(t, notify.TplAdvanceRefundDue)); n != 1 {
		t.Fatalf("refund due notices after a redelivery: %d", n)
	}
	// the deadline passes with the money still held: one urgent alert, however often it is delivered
	h.advance(t, 4*24*time.Hour)
	if od := h.outbox(t, h.env.Tenant, shield.EvAdvanceRefundOverdue); len(od) != 1 || od[0]["order_number"] != o.Number {
		t.Fatalf("refund_overdue %+v", od)
	}
	republish(t, h.env, h.env.Tenant, shield.EvAdvanceRefundOverdue, nil)
	h.settle(t)
	od := h.notices(t, notify.TplAdvanceRefundOverdue)
	if len(od) != 1 || !strings.Contains(od[0].Subject, "BDT 120.00") || !strings.Contains(od[0].BodyText, o.Number) { // Bangla: a BD workspace
		t.Fatalf("overdue notices %+v", od)
	}

	// automatic refunds on, but bKash refunds a payment only within 60 days: refused for good, the owner is told at
	// once (not only at the deadline) and why
	h.setSettings(t, h.env.Tenant, map[string]any{"advance_refund_on_cancel": true})
	o2, tok2 := h.advanceOrder(t, "+8801711000853", 150000, 12000)
	h.complete(t, h.payWith(t, tok2, ""), payment.OutcomeApprove)
	h.env.Clock.Advance(61 * 24 * time.Hour)
	h.orders.setStatus(o2.ID, contracts.StatusCancelled)
	cancel(o2)
	var refused []map[string]any
	for _, e := range h.outbox(t, h.env.Tenant, shield.EvAdvanceRefundDue) {
		if e["order_id"] == o2.ID.String() {
			refused = append(refused, e)
		}
	}
	if len(refused) != 2 || refused[0]["automatic"] != true || refused[1]["automatic"] != false || refused[1]["failure_code"] != "refund_window_closed" {
		t.Fatalf("refund_due of the refused refund %+v", refused)
	}
	if a2 := h.view(t, o2.ID).Advances[0]; a2.Status != shield.PayPaid || a2.NetPaid() != 12000 {
		t.Fatalf("refused refund kept the money %+v", a2)
	}
	due = h.notices(t, notify.TplAdvanceRefundDue)
	if len(due) != 2 || !strings.Contains(due[1].BodyText, o2.Number) || !strings.Contains(due[1].BodyText, "refund window closed") {
		t.Fatalf("refused refund notice %+v", due)
	}
}

// TestAdvanceSecondPaymentIsKeptAndOwedBack: a shopper who pays twice (a card attempt through the Bangladesh card
// contingency left open, then bKash) keeps both payments recorded — the late one as an unallocated advance owed back
// (refund clock, review) and refunded through the provider. Until 2026-12-07 this ran with Nagad as the second
// wallet; Nagad is Owletly's own subscription rail only since (founders), so the advance page never offers it.
func TestAdvanceSecondPaymentIsKeptAndOwedBack(t *testing.T) {
	h := newPayHarness(t)
	_, token := h.advanceOrder(t, "+8801711000483", 150000, 12000)
	if pv := h.publicView(t, token); strings.Join(pv.Providers, ",") != "bkash" || pv.Provider != "bkash" {
		t.Fatalf("providers by default %v (%s)", pv.Providers, pv.Provider)
	}
	if rec := h.env.Do(t, "POST", "/public/v1/shield/advance/"+token+"/pay", "", map[string]any{"provider": "nagad"}); rec.Code != 400 {
		t.Fatalf("nagad accepted on the advance page: %d %s", rec.Code, rec.Body.String())
	}
	h.setFlag(t, h.env.Tenant, "payments.bd_card_contingency", true)
	testkit.Status(t, h.env.Do(t, "POST", "/v1/payments/providers/sslcommerz/enable", h.env.Token(t), nil), 200)
	o, token := h.advanceOrder(t, "+8801711000493", 150000, 12000)
	sC := h.payWith(t, token, "sslcommerz")
	sB := h.payWith(t, token, "bkash") // switching closes the card attempt at payments
	if a, _ := h.pay.GetAttempt(h.ctx, h.env.Tenant, *sC.AttemptID); a.Status != contracts.PaymentCancelled || sC.Provider != "sslcommerz" {
		t.Fatalf("switched-away attempt %s", a.Status)
	}
	h.complete(t, sB, payment.OutcomeApprove)
	if st := h.orders.status(o.ID); st != contracts.StatusReadyForDispatch {
		t.Fatalf("paid with bKash: %s", st)
	}
	// the shopper still completes the card page: payments records a late capture, shield keeps it, owed back
	h.complete(t, sC, payment.OutcomeApprove)
	v := h.view(t, o.ID)
	var dup *shield.AdvancePayment
	for i := range v.Advances {
		if v.Advances[i].Unallocated {
			dup = &v.Advances[i]
		}
	}
	if len(v.Advances) != 2 || dup == nil || dup.Provider != "sslcommerz" || dup.Status != shield.PayPaid || dup.RefundDueAt == nil ||
		*dup.PaymentAttemptID != *sC.AttemptID {
		t.Fatalf("second payment %+v", v.Advances)
	}
	if due := h.outbox(t, h.env.Tenant, shield.EvAdvanceRefundDue); len(due) != 1 || due[0]["advance_fee_id"] != dup.ID.String() || due[0]["automatic"] != false {
		t.Fatalf("refund_due %+v", due)
	}
	paid := h.outbox(t, h.env.Tenant, shield.EvAdvancePaid)
	if len(paid) != 2 || paid[1]["unallocated"] != true || paid[1]["provider"] != "sslcommerz" {
		t.Fatalf("paid events %+v", paid)
	}
	// the merchant refunds it: through the provider's API (pending until it reports done), then recorded once
	rec := h.do(t, "POST", "/v1/shield/advance-payments/"+dup.ID.String()+"/refund", map[string]any{"reason": "paid twice"})
	testkit.Status(t, rec, 200)
	h.advance(t, 10*time.Minute) // payments' reconcile job asks the provider for the refund's status
	var after shield.AdvancePayment
	for _, a := range h.view(t, o.ID).Advances {
		if a.ID == dup.ID {
			after = a
		}
	}
	if after.Status != shield.PayRefunded || after.RefundedAmountMinor == nil || *after.RefundedAmountMinor != 12000 || after.RefundDueAt != nil {
		t.Fatalf("after the refund %+v", after)
	}
	if rf := h.outbox(t, h.env.Tenant, shield.EvAdvanceRefunded); len(rf) != 1 || rf[0]["provider"] != "sslcommerz" {
		t.Fatalf("refunded events %+v", rf)
	}

	// a capture of the attempt the shopper switched away from still pays an advance that is open (like a
	// switched-away wallet payment); the advance's other open attempt is then closed at payments
	o2, tok2 := h.advanceOrder(t, "+8801711000593", 150000, 12000)
	sC2 := h.payWith(t, tok2, "sslcommerz")
	sB2 := h.payWith(t, tok2, "bkash")
	h.complete(t, sC2, payment.OutcomeApprove)
	a2 := h.view(t, o2.ID).Advances
	if st := h.orders.status(o2.ID); st != contracts.StatusReadyForDispatch || len(a2) != 1 || a2[0].Unallocated || a2[0].Provider != "sslcommerz" ||
		*a2[0].PaymentAttemptID != *sC2.AttemptID {
		t.Fatalf("switched-away capture: %s %+v", st, a2)
	}
	if a, _ := h.pay.GetAttempt(h.ctx, h.env.Tenant, *sB2.AttemptID); a.Status != contracts.PaymentCancelled {
		t.Fatalf("the other open attempt after payment: %s", a.Status)
	}
}
