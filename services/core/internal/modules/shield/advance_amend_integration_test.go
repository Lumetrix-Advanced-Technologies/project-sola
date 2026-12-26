package shield_test

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/courier"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// latestAdvances returns the order's advances by attempt: the first and the latest, and how many there are.
func latestAdvances(t *testing.T, h *payHarness, o contracts.OrderSnapshot) (first, latest shield.AdvancePayment, n int) {
	t.Helper()
	as := h.view(t, o.ID).Advances
	for _, a := range as {
		if a.Attempt == 1 {
			first = a
		}
		if a.Attempt == len(as) {
			latest = a
		}
	}
	return first, latest, len(as)
}

// reRequested fails the test unless the advance attempt was cancelled and a new advance requested (one more event and
// message than requested and sent) with the order's verification awaiting it.
func reRequested(t *testing.T, h *payHarness, o contracts.OrderSnapshot, attemptID uuid.UUID, requested, sent int) {
	t.Helper()
	if a, err := h.pay.GetAttempt(h.ctx, h.env.Tenant, attemptID); err != nil || a.Status != contracts.PaymentCancelled {
		t.Fatalf("the ৳120 attempt is still open: %s %v", a.Status, err)
	}
	if got := len(h.outbox(t, h.env.Tenant, shield.EvAdvanceRequested)); got != requested+1 || h.msgr.count() != sent+1 {
		t.Fatalf("new request: %d requested events (was %d), %d messages (was %d)", got, requested, h.msgr.count(), sent)
	}
	if v := h.view(t, o.ID).Verification; v.State != shield.StAwaitingPayment {
		t.Fatalf("verification %s", v.State)
	}
}

// amend changes the order at the fake sales and publishes sales.order.amended (lines changed), as PUT
// /v1/sales/orders/{id}/lines does for any pre-dispatch order.
func (h *payHarness) amend(t *testing.T, o contracts.OrderSnapshot, change func(*contracts.OrderSnapshot)) {
	t.Helper()
	h.amendAs(t, o, []string{"lines"}, false, change)
}

// amendAs is amend with the event's changed list; withTotals adds total_before_minor / total_after_minor, as sales does.
func (h *payHarness) amendAs(t *testing.T, o contracts.OrderSnapshot, changed []string, withTotals bool, change func(*contracts.OrderSnapshot)) {
	t.Helper()
	cur, err := h.orders.GetOrder(h.ctx, h.env.Tenant, o.ID)
	must.NoErr(t, err)
	before := cur.Totals.Total.Minor
	change(&cur)
	cur.Version++
	h.orders.put(cur)
	extra := map[string]any{"changed": changed}
	if withTotals {
		extra["total_before_minor"], extra["total_after_minor"] = before, cur.Totals.Total.Minor
	}
	h.orderEvent(t, cur, "amended", extra)
	h.settle(t)
}

// TestAmendingAnOpenAdvanceOrderRecapsIt (BUG-1014): the per-order ready-to-ship cap (BUG-0502) and the due cap
// (BUG-0198) were applied only when an advance attempt was created. An order in advance_required whose lines were
// edited afterwards (sales allows it before dispatch) kept its open advance: with a pre-order item swapped in, the
// shopper could still pay the ৳120 delivery-charge advance on ৳880 of goods although Bangladesh allows at most 10 %
// (৳88) for goods not ready to ship (DCOG ৩.২.১০). sales.order.amended now re-checks the open advance: one asking too
// much is replaced by one at the capped amount (the old payments attempt closed, a new link sent), and a prepayment
// above the cap goes to manual review. The same re-check runs when the merchant tightens the cap in the settings.
func TestAmendingAnOpenAdvanceOrderRecapsIt(t *testing.T) {
	h := newPayHarness(t)

	// ৳1,000 order, ৳120 delivery: the ৳120 advance is open and the shopper has opened the bKash page
	o, token := h.advanceOrder(t, "+8801711001014", 100000, 12000)
	start := h.payWith(t, token, "bkash")
	requested, sent := len(h.outbox(t, h.env.Tenant, shield.EvAdvanceRequested)), h.msgr.count()
	// the merchant swaps in a pre-order item (same total)
	h.amend(t, o, func(c *contracts.OrderSnapshot) {
		c.HasPreOrder = true
		c.Lines[0].Name = "Jamdani saree (pre-order)"
	})
	first, latest, n := latestAdvances(t, h, o)
	if n != 2 || first.Status != shield.PayCancelled || latest.Status != shield.PayInitiated || latest.AmountMinor != 8800 || latest.LinkURL == nil {
		t.Fatalf("amended to a pre-order: first %+v, latest %+v (%d)", first, latest, n)
	}
	reRequested(t, h, o, *start.AttemptID, requested, sent)
	if pv := h.publicView(t, token); pv.AmountMinor != 8800 {
		t.Fatalf("the page still asks %d", pv.AmountMinor)
	}
	// a second delivery of the amendment changes nothing
	h.amend(t, o, func(*contracts.OrderSnapshot) {})
	if _, again, n := latestAdvances(t, h, o); n != 2 || again.ID != latest.ID {
		t.Fatalf("re-delivered amendment replaced the advance again: %+v (%d)", again, n)
	}
	s2 := h.payWith(t, token, "bkash")
	if a, err := h.pay.GetAttempt(h.ctx, h.env.Tenant, *s2.AttemptID); err != nil || a.Amount.Minor != 8800 {
		t.Fatalf("new attempt %+v %v", a.Amount, err)
	}
	h.complete(t, s2, payment.OutcomeApprove)
	if st := h.orders.status(o.ID); st != contracts.StatusReadyForDispatch {
		t.Fatalf("paid ৳88: order is %s", st)
	}

	// a line removed after a bank transfer of most of the order: the advance is capped at the new amount due
	h.courierSim(t, "steadfast").SetHistory("+8801711001024", courier.History{Delivered: 0, Returned: 20})
	o2 := h.newOrder(t, "+8801711001024", 150000, 12000)
	h.orders.setPaid(o2.ID, 142000) // ৳80 due: the advance asks ৳80
	h.orderEvent(t, o2, contracts.StatusPendingVerification, nil)
	h.settle(t)
	if _, adv, n := latestAdvances(t, h, o2); n != 1 || adv.AmountMinor != 8000 {
		t.Fatalf("setup: advance %+v (%d)", adv, n)
	}
	h.amend(t, o2, func(c *contracts.OrderSnapshot) {
		c.Totals.Subtotal, c.Totals.Total = money.BDT(134000), money.BDT(146000)
		c.Totals.Due = money.BDT(146000 - c.Totals.Paid.Minor)
	})
	if first, latest, n := latestAdvances(t, h, o2); n != 2 || first.Status != shield.PayCancelled || latest.AmountMinor != 4000 {
		t.Fatalf("total lowered: first %+v, latest %+v (%d)", first, latest, n)
	}

	// an amendment that keeps the order within the caps leaves the advance alone
	o3, _ := h.advanceOrder(t, "+8801711001034", 150000, 12000)
	h.amend(t, o3, func(c *contracts.OrderSnapshot) { c.Lines[0].Name = "Jamdani saree, gift wrapped" })
	if _, adv, n := latestAdvances(t, h, o3); n != 1 || adv.AmountMinor != 12000 || adv.Status != shield.PayInitiated {
		t.Fatalf("unchanged caps: advance %+v (%d)", adv, n)
	}

	// a prepayment cannot be capped: a pre-order line sends the order to manual review
	h.setSettings(t, h.env.Tenant, map[string]any{"collect_prepayment": true})
	o4 := h.newOrder(t, "+8801711001044", 150000, 12000)
	o4.PaymentMethod = shield.PaymentMethodPrepaid
	h.orders.put(o4)
	h.orderEvent(t, o4, contracts.StatusPendingVerification, nil)
	h.settle(t)
	if _, adv, n := latestAdvances(t, h, o4); n != 1 || adv.Mode != shield.FeeModePrepayment || adv.AmountMinor != 150000 {
		t.Fatalf("setup: prepayment %+v (%d)", adv, n)
	}
	h.amend(t, o4, func(c *contracts.OrderSnapshot) { c.HasPreOrder = true })
	v4 := h.view(t, o4.ID)
	if v4.Verification.State != shield.StManualReview || v4.Verification.ReviewReason == nil ||
		!strings.Contains(*v4.Verification.ReviewReason, "pre-order") || len(v4.Advances) != 1 || v4.Advances[0].Status != shield.PayCancelled {
		t.Fatalf("pre-order prepayment: verification %+v, advances %+v", v4.Verification, v4.Advances)
	}
}

// TestTighterNotReadyCapRecapsOpenAdvances (BUG-1014): a merchant who switches advance_fee_goods_ready_to_ship off
// while advances are open re-checks them all (job shield.advance_recheck), not only the advances created from then on.
func TestTighterNotReadyCapRecapsOpenAdvances(t *testing.T) {
	h := newPayHarness(t)
	o, token := h.advanceOrder(t, "+8801711001054", 100000, 12000) // ৳120 on ৳880 of goods
	start := h.payWith(t, token, "bkash")
	// a setting that does not tighten the cap re-checks nothing
	testkit.Status(t, h.do(t, "PUT", "/v1/shield/settings", map[string]any{"advance_fee_reminder_hours": 5}), 200)
	h.settle(t)
	if _, adv, n := latestAdvances(t, h, o); n != 1 || adv.AmountMinor != 12000 {
		t.Fatalf("unrelated setting: advance %+v (%d)", adv, n)
	}
	testkit.Status(t, h.do(t, "PUT", "/v1/shield/settings", map[string]any{"advance_fee_goods_ready_to_ship": false}), 200)
	h.settle(t)
	first, latest, n := latestAdvances(t, h, o)
	if n != 2 || first.Status != shield.PayCancelled || latest.Status != shield.PayInitiated || latest.AmountMinor != 8800 {
		t.Fatalf("goods no longer ready: first %+v, latest %+v (%d)", first, latest, n)
	}
	if a, err := h.pay.GetAttempt(h.ctx, h.env.Tenant, *start.AttemptID); err != nil || a.Status != contracts.PaymentCancelled {
		t.Fatalf("the ৳120 attempt is still open: %s %v", a.Status, err)
	}
	// a lower cap re-checks them again
	testkit.Status(t, h.do(t, "PUT", "/v1/shield/settings", map[string]any{"advance_fee_cap_percent_not_ready": 5}), 200)
	h.settle(t)
	if _, latest, n := latestAdvances(t, h, o); n != 3 || latest.AmountMinor != 4400 {
		t.Fatalf("5 %% cap: latest %+v (%d)", latest, n)
	}
}

// TestAmendmentsLoweringTheTotalRecapTheAdvance (BUG-1014 review): shield re-assessed an amendment only when its changed
// list named the address, the lines, the discount or the delivery charge. A channel's total-only reduction of an import
// (changed ["total"]) and a switch to pickup (changed ["delivery_method"]) lower the total too, but were ignored: the
// open advance, and the provider attempt the shopper had already opened, kept asking more than the not-ready share of
// the lower goods value or the amount still due.
func TestAmendmentsLoweringTheTotalRecapTheAdvance(t *testing.T) {
	h := newPayHarness(t)

	// a pre-order: the ৳120 delivery-charge advance is capped at 10 % of ৳880 of goods (৳88); the shopper opens bKash
	h.courierSim(t, "steadfast").SetHistory("+8801711002014", courier.History{Delivered: 0, Returned: 20})
	o := h.newOrder(t, "+8801711002014", 100000, 12000)
	o.HasPreOrder = true
	h.orders.put(o)
	h.orderEvent(t, o, contracts.StatusPendingVerification, nil)
	h.settle(t)
	_, adv, n := latestAdvances(t, h, o)
	if n != 1 || adv.AmountMinor != 8800 || adv.LinkURL == nil {
		t.Fatalf("setup: advance %+v (%d)", adv, n)
	}
	start := h.payWith(t, (*adv.LinkURL)[strings.LastIndex(*adv.LinkURL, "/")+1:], "bkash")
	// the channel takes ৳300 off (a partial refund on the channel): ৳580 of goods, at most ৳58
	h.amendAs(t, o, []string{"total"}, true, func(c *contracts.OrderSnapshot) {
		c.Totals.Discount, c.Totals.Total, c.Totals.Due = money.BDT(30000), money.BDT(70000), money.BDT(70000)
	})
	first, latest, n := latestAdvances(t, h, o)
	if n != 2 || first.Status != shield.PayCancelled || latest.Status != shield.PayInitiated || latest.AmountMinor != 5800 {
		t.Fatalf("total-only reduction: first %+v, latest %+v (%d)", first, latest, n)
	}
	if a, err := h.pay.GetAttempt(h.ctx, h.env.Tenant, *start.AttemptID); err != nil || a.Status != contracts.PaymentCancelled {
		t.Fatalf("the ৳88 attempt is still open: %s %v", a.Status, err)
	}

	// ৳1,300 paid by bank transfer of ৳1,500: the ৳120 advance; the shopper then collects the order herself (no
	// delivery charge), so only ৳80 is left to pay
	h.courierSim(t, "steadfast").SetHistory("+8801711002024", courier.History{Delivered: 0, Returned: 20})
	o2 := h.newOrder(t, "+8801711002024", 150000, 12000)
	h.orders.setPaid(o2.ID, 130000)
	h.orderEvent(t, o2, contracts.StatusPendingVerification, nil)
	h.settle(t)
	if _, adv, n := latestAdvances(t, h, o2); n != 1 || adv.AmountMinor != 12000 {
		t.Fatalf("setup: advance %+v (%d)", adv, n)
	}
	h.amendAs(t, o2, []string{"delivery_method"}, true, func(c *contracts.OrderSnapshot) {
		c.DeliveryMethod = contracts.DeliveryPickup
		c.Totals.Delivery, c.Totals.Total = money.BDT(0), money.BDT(138000)
		c.Totals.Due = money.BDT(138000 - c.Totals.Paid.Minor)
	})
	if first, latest, n := latestAdvances(t, h, o2); n != 2 || first.Status != shield.PayCancelled || latest.AmountMinor != 8000 {
		t.Fatalf("switched to pickup: first %+v, latest %+v (%d)", first, latest, n)
	}

	// a change shield does not read (the notes), with the total as it was, is not re-assessed (a payment recorded
	// meanwhile is caught when the advance is paid or sent, BUG-1011)
	h.amendAs(t, o2, []string{"notes"}, true, func(c *contracts.OrderSnapshot) {
		c.Totals.Paid, c.Totals.Due = money.BDT(135000), money.BDT(3000)
	})
	if _, latest, n := latestAdvances(t, h, o2); n != 2 || latest.AmountMinor != 8000 {
		t.Fatalf("notes-only amendment re-checked the advance: %+v (%d)", latest, n)
	}
}

// TestOperatorCapChangeRecapsOpenAdvances (BUG-1014 review): only PUT /v1/shield/settings re-checked the open advances
// when the not-ready cap got tighter. The operator changes the same settings in the ops console, which publishes
// ops.setting.updated (key names, never values): a change of a cap key on the workspace's layer re-checks its open
// advances, one on the global layer those of every workspace holding one.
func TestOperatorCapChangeRecapsOpenAdvances(t *testing.T) {
	h := newPayHarness(t)
	o, _ := h.advanceOrder(t, "+8801711002034", 100000, 12000) // ৳120 on ৳880 of goods
	opsChanged := func(tenant *uuid.UUID, keys ...string) {
		t.Helper()
		data := map[string]any{"module_id": "shield", "tenant_id": tenant, "version": 2, "changed_keys": keys}
		if tenant != nil {
			h.publish(t, *tenant, shield.EvOpsSettingUpdated, "shield", data)
		} else if err := h.env.DB.InPlatformTx(h.ctx, func(tx pgx.Tx) error { // ops' global layer: a platform event
			evt, err := events.New(uuid.Nil, shield.EvOpsSettingUpdated, "shield", data)
			if err != nil {
				return err
			}
			return h.env.Deps.Bus.PublishTx(h.ctx, tx, evt)
		}); err != nil {
			t.Fatal(err)
		}
		h.settle(t)
	}
	tenant := h.env.Tenant
	// the operator switches advance_fee_goods_ready_to_ship off on the workspace's layer
	h.setSettings(t, tenant, map[string]any{"advance_fee_goods_ready_to_ship": false})
	opsChanged(&tenant, "advance_fee_reminder_hours") // another key changed: nothing re-checked
	if _, adv, n := latestAdvances(t, h, o); n != 1 || adv.AmountMinor != 12000 {
		t.Fatalf("unrelated key: advance %+v (%d)", adv, n)
	}
	opsChanged(&tenant, "advance_fee_goods_ready_to_ship")
	first, latest, n := latestAdvances(t, h, o)
	if n != 2 || first.Status != shield.PayCancelled || latest.Status != shield.PayInitiated || latest.AmountMinor != 8800 {
		t.Fatalf("goods no longer ready: first %+v, latest %+v (%d)", first, latest, n)
	}
	// a lower cap on the global layer (the workspace's own layer holds it here, so no other test reads it)
	h.setSettings(t, tenant, map[string]any{"advance_fee_cap_percent_not_ready": 5})
	opsChanged(nil, "advance_fee_cap_percent_not_ready")
	if _, latest, n := latestAdvances(t, h, o); n != 3 || latest.AmountMinor != 4400 {
		t.Fatalf("5 %% cap on the global layer: latest %+v (%d)", latest, n)
	}
	// another module's settings re-check nothing
	h.setSettings(t, tenant, map[string]any{"advance_fee_cap_percent_not_ready": 2})
	h.publish(t, tenant, shield.EvOpsSettingUpdated, "sales", map[string]any{"module_id": "sales", "tenant_id": tenant,
		"changed_keys": []string{"advance_fee_cap_percent_not_ready"}})
	h.settle(t)
	if _, latest, n := latestAdvances(t, h, o); n != 3 || latest.AmountMinor != 4400 {
		t.Fatalf("another module's settings: latest %+v (%d)", latest, n)
	}
}
