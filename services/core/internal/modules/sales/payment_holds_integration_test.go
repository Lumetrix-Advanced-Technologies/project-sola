package sales_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/sales"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// advancePaid is shield.advance_fee.paid of an advance collected through payments (attempt) or, attempt nil, on the
// deprecated wallet rail.
func advancePaid(o sales.Order, advance uuid.UUID, attempt *uuid.UUID, amount int64, unallocated bool, trx string) map[string]any {
	ev := map[string]any{"advance_fee_id": advance, "order_id": o.ID, "amount_minor": amount, "currency": "BDT", "wallet_provider": "bkash",
		"trx_id": trx, "paid_at": time.Now().UTC(), "unallocated": unallocated, "rail": "wallet", "provider": "bkash"}
	if attempt != nil {
		ev["rail"], ev["payment_attempt_id"], ev["trx_id"] = "payments", *attempt, ""
	}
	return ev
}

func (h *harness) auditCount(t *testing.T, action string) int {
	t.Helper()
	var n int
	err := h.env.DB.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM platform.audit_log WHERE tenant_id=$1 AND action=$2`, h.env.Tenant,
			action).Scan(&n)
	})
	must.NoErr(t, err)
	return n
}

// BUG-1009: an advance shield holds to refund (a late, duplicate or mismatching payment) is owed back to the shopper,
// not a payment of the order: its capture, its refunds and the hold arrive in any order and paid_minor / due_minor
// never count it, held_minor (and the snapshot's Totals.Held) shows it net of its refunds, and once shield reinstates
// it (shield.advance_fee.allocated) it counts like any advance. Before, sales counted every advance capture, so the
// merchant saw a lower due and the courier collected less.
func TestHeldAdvanceIsNotCountedAsPaid(t *testing.T) {
	h := setup(t)
	h.setSettings(t, map[string]any{"verification_mode": "manual"})
	ctx := context.Background()
	orders, _ := ports.Get[contracts.Orders](h.env.Deps.Ports)
	o := h.create(t, submitted(orderBody(ln(h.panjabi.ID, "1")))) // total 257000
	total := o.TotalMinor
	now := h.env.Clock.Now()
	publish := func(typ string, data any) {
		t.Helper()
		h.publishAt(t, typ, now, data)
		h.env.Drain(t)
	}
	expect := func(step string, paid, held int64) {
		t.Helper()
		got := h.get(t, o.ID)
		if got.PaidMinor != paid || got.HeldMinor != held || got.DueMinor != total-paid {
			t.Fatalf("%s: paid %d held %d due %d, want paid %d held %d due %d", step, got.PaidMinor, got.HeldMinor, got.DueMinor,
				paid, held, total-paid)
		}
		snap, err := orders.GetOrder(ctx, h.env.Tenant, o.ID)
		if err != nil || snap.Totals.Paid.Minor != paid || snap.Totals.Held.Minor != held || snap.Totals.Due.Minor != total-paid {
			t.Fatalf("%s: snapshot %+v %v", step, snap.Totals, err)
		}
	}

	// the allocated advance: captured through payments, announced by shield as allocated
	a1 := uuid.New()
	publish(contracts.EventPaymentCaptured, paymentEvent(o, a1, contracts.PaymentPurposeAdvanceFee, 13000))
	publish("shield.advance_fee.paid", advancePaid(o, uuid.New(), &a1, 13000, false, ""))
	expect("allocated advance", 13000, 0)

	// a duplicate: shield's hold arrives before payments' capture, then the capture: never counted
	a2, dup := uuid.New(), uuid.New()
	publish("shield.advance_fee.paid", advancePaid(o, dup, &a2, 13000, true, ""))
	expect("hold before its capture", 13000, 0)
	publish(contracts.EventPaymentCaptured, paymentEvent(o, a2, contracts.PaymentPurposeAdvanceFee, 13000))
	expect("held duplicate", 13000, 13000)
	publish("shield.advance_fee.paid", advancePaid(o, dup, &a2, 13000, true, "")) // redelivered: nothing changes
	expect("redelivered hold", 13000, 13000)

	// shield refunds part of it: the refund is the held money's, paid does not move
	ref := paymentEvent(o, a2, contracts.PaymentPurposeAdvanceFee, 13000)
	ref.Status, ref.AmountRefunded = contracts.PaymentPartiallyRefunded, money.BDT(6000)
	ref.Refund = &contracts.PaymentRefund{ID: uuid.New(), AttemptID: a2, Amount: money.BDT(6000), Status: contracts.PaymentRefundSucceeded}
	publish(contracts.EventPaymentRefunded, ref)
	expect("held duplicate partly refunded", 13000, 7000)

	// the merchant reinstates it (override): what it still holds counts as paid
	publish("shield.advance_fee.allocated", map[string]any{"advance_fee_id": dup, "order_id": o.ID, "amount_minor": 7000, "currency": "BDT",
		"rail": "payments", "provider": "bkash", "payment_attempt_id": a2, "reason": "order reinstated"})
	expect("reinstated", 20000, 0)

	// a late capture whose reinstatement is seen before its hold (two consumers): the release wins
	a3, late := uuid.New(), uuid.New()
	publish("shield.advance_fee.allocated", map[string]any{"advance_fee_id": late, "order_id": o.ID, "amount_minor": 5000, "currency": "BDT",
		"rail": "payments", "payment_attempt_id": a3})
	publish("shield.advance_fee.paid", advancePaid(o, late, &a3, 5000, true, ""))
	publish(contracts.EventPaymentCaptured, paymentEvent(o, a3, contracts.PaymentPurposeAdvanceFee, 5000))
	expect("released before its hold", 25000, 0)

	// the deprecated wallet rail: shield's row and books' echo of its refund belong to the advance's hold
	wal := uuid.New()
	publish("shield.advance_fee.paid", advancePaid(o, wal, nil, 9000, true, "TRXW1"))
	expect("held wallet advance", 25000, 9000)
	publish("books.payment.recorded", map[string]any{"payment_id": uuid.New(), "direction": "inbound", "method": "bkash", "amount_minor": 9000,
		"currency": "BDT", "order_id": o.ID, "external_ref": "TRXW1", "source_module": "shield", "source_ref": "advance:" + wal.String()})
	expect("books' echo of the held wallet advance", 25000, 9000)
	publish("books.payment.recorded", map[string]any{"payment_id": uuid.New(), "direction": "outbound", "method": "bkash", "amount_minor": 4000,
		"currency": "BDT", "order_id": o.ID, "external_ref": "refund-TRXW1", "refund_of": uuid.New(), "source_module": "books",
		"source_ref": "advance:" + wal.String() + ":refund"})
	expect("held wallet advance partly refunded", 25000, 5000)
	publish("shield.advance_fee.allocated", map[string]any{"advance_fee_id": wal, "order_id": o.ID, "amount_minor": 5000, "currency": "BDT",
		"rail": "wallet", "trx_id": "TRXW1"})
	expect("wallet advance reinstated", 30000, 0)
	for _, a := range []string{"sales.order.payment_held", "sales.order.payment_released"} {
		if n := h.auditCount(t, a); n == 0 {
			t.Errorf("no %s audit row", a)
		}
	}
}

// BUG-1009: a return of an order paid online is refunded from the order's own money; an advance shield holds to
// refund is the shopper's and shield pays it back itself, so the return never refunds from that attempt (and the
// money held online for the return leaves it out).
func TestReturnRefundSkipsAHeldAdvance(t *testing.T) {
	h := setup(t)
	h.setSettings(t, map[string]any{"verification_mode": "auto_approve"})
	pay := newFakePayments()
	ports.Replace[contracts.Payments](h.env.Deps.Ports, pay)
	ctx := context.Background()
	orders, _ := ports.Get[contracts.Orders](h.env.Deps.Ports)

	o := h.create(t, submitted(orderBody(ln(h.panjabi.ID, "1")))) // ৳2,500 + ৳70
	now := h.env.Clock.Now()
	prepaid := pay.add(o.ID, 100000, now.Add(-time.Hour))
	held := pay.add(o.ID, 13000, now) // newest: the return would take it first
	_, err := orders.RecordPayment(ctx, h.env.Tenant, o.ID, contracts.OrderPayment{DedupeKey: "payments:" + prepaid.ID.String(),
		Kind: contracts.OrderPaymentPrepaid, Method: "bkash", Reference: prepaid.ID.String(), Amount: prepaid.AmountCaptured})
	must.NoErr(t, err)
	h.publishAt(t, contracts.EventPaymentCaptured, now, paymentEvent(o, held.ID, contracts.PaymentPurposeAdvanceFee, 13000))
	h.publishAt(t, "shield.advance_fee.paid", now, advancePaid(o, uuid.New(), &held.ID, 13000, true, ""))
	h.env.Drain(t)
	if got := h.get(t, o.ID); got.PaidMinor != 100000 || got.HeldMinor != 13000 {
		t.Fatalf("before the return: paid %d held %d", got.PaidMinor, got.HeldMinor)
	}
	testkit.Status(t, h.transition(t, o.ID, contracts.StatusDispatched, nil), 200)
	testkit.Status(t, h.transition(t, o.ID, contracts.StatusDelivered, nil), 200)
	rec := h.do(t, "POST", "/returns", "sales", map[string]any{"order_id": o.ID, "refund_minor": 50000})
	ret := testkit.StatusJSON[sales.Return](t, rec, 201)
	testkit.Status(t, h.do(t, "POST", "/returns/"+ret.ID.String()+"/receive", "sales", map[string]any{}), 200)
	testkit.Status(t, h.do(t, "POST", "/returns/"+ret.ID.String()+"/refund", "sales", map[string]any{}), 200)
	h.env.RunJobs(t, sales.JobRefundOnline)
	gotHeld, _ := pay.GetAttempt(ctx, h.env.Tenant, held.ID)
	gotPrepaid, _ := pay.GetAttempt(ctx, h.env.Tenant, prepaid.ID)
	if gotHeld.AmountRefunded.Minor != 0 || gotPrepaid.AmountRefunded.Minor != 50000 {
		t.Fatalf("refunded held %d, prepaid %d", gotHeld.AmountRefunded.Minor, gotPrepaid.AmountRefunded.Minor)
	}
}

// BUG-1009 (found on the way): a deprecated wallet-rail advance without a trx id reached sales twice, as shield's row
// "advance:<id>" and as books' echo "books:<payment id>", so paid_minor counted it twice. books' echo now names the
// advance it posts (source_ref), and both are the same row whichever arrives first.
func TestWalletAdvanceWithoutTrxIsCountedOnce(t *testing.T) {
	h := setup(t)
	h.setSettings(t, map[string]any{"verification_mode": "manual"})
	now := h.env.Clock.Now()
	for _, booksFirst := range []bool{false, true} {
		o := h.create(t, submitted(orderBody(ln(h.panjabi.ID, "1"))))
		adv := uuid.New()
		shieldEv := func() { h.publishAt(t, "shield.advance_fee.paid", now, advancePaid(o, adv, nil, 13000, false, "")) }
		booksEv := func() {
			h.publishAt(t, "books.payment.recorded", now, map[string]any{"payment_id": uuid.New(), "direction": "inbound", "method": "bkash",
				"amount_minor": 13000, "currency": "BDT", "order_id": o.ID, "source_module": "shield", "source_ref": "advance:" + adv.String()})
		}
		if booksFirst {
			booksEv()
			h.env.Drain(t)
			shieldEv()
		} else {
			shieldEv()
			h.env.Drain(t)
			booksEv()
		}
		h.env.Drain(t)
		if got := h.get(t, o.ID); got.PaidMinor != 13000 || got.AdvancePaidMinor != 13000 {
			t.Fatalf("books first %v: paid %d advance %d, want 13000 once", booksFirst, got.PaidMinor, got.AdvancePaidMinor)
		}
	}
}
