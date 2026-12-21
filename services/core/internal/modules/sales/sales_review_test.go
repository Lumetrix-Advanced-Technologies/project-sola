package sales_test

// Regressions found by the independent review of 2026-11-21 (each test failed
// before its fix). Bug ids are listed in kb/architecture/modules/sales.md §13
// and in the review report (the orchestrator files them in kb/logbook/bugs.md).

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/sales"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func (h *harness) get(t *testing.T, id uuid.UUID) sales.Order {
	t.Helper()
	rec := h.do(t, "GET", "/orders/"+id.String(), "viewer", nil)
	testkit.Status(t, rec, 200)
	return testkit.JSON[sales.Order](t, rec)
}

func submitted(body map[string]any) map[string]any {
	b := map[string]any{}
	for k, v := range body {
		b[k] = v
	}
	b["submit"] = true
	return b
}

// Refunds: books publishes books.payment.recorded for OUTBOUND payments too
// (refund_of set). They used to be added to paid_minor as money received (or,
// when the refund reused the wallet reference, silently dropped as a duplicate).
func TestRefundPaymentsReducePaid(t *testing.T) {
	h := setup(t)
	h.setSettings(t, map[string]any{"verification_mode": "manual"})
	o := h.create(t, submitted(orderBody(ln(h.panjabi.ID, "1")))) // total 257000
	now := time.Now().UTC()
	pay := uuid.New()
	h.publishAt(t, "books.payment.recorded", now, map[string]any{"payment_id": pay, "direction": "inbound", "method": "bkash",
		"amount_minor": 50000, "currency": "BDT", "order_id": o.ID, "external_ref": "TRX9"})
	h.env.Drain(t)
	if got := h.get(t, o.ID); got.PaidMinor != 50000 {
		t.Fatalf("inbound payment: paid %d", got.PaidMinor)
	}
	refund := map[string]any{"payment_id": uuid.New(), "direction": "outbound", "method": "bkash", "amount_minor": 20000,
		"currency": "BDT", "order_id": o.ID, "external_ref": "TRX9", "refund_of": pay}
	h.publishAt(t, "books.payment.recorded", now, refund)
	h.publishAt(t, "books.payment.recorded", now, refund) // same refund announced twice (new event id): applied once
	h.env.Drain(t)
	got := h.get(t, o.ID)
	if got.PaidMinor != 30000 || got.DueMinor != 227000 {
		t.Fatalf("after a ৳200 refund: paid %d due %d (want 30000 / 227000)", got.PaidMinor, got.DueMinor)
	}
	// a refund larger than what is left never drives paid below zero (CHECK paid_minor >= 0 would dead-letter the event)
	h.publishAt(t, "books.payment.recorded", now, map[string]any{"payment_id": uuid.New(), "direction": "outbound", "method": "cash",
		"amount_minor": 40000, "currency": "BDT", "order_id": o.ID})
	h.env.Drain(t)
	if got := h.get(t, o.ID); got.PaidMinor != 0 || got.AdvancePaidMinor != 0 {
		t.Fatalf("over-refund: paid %d advance %d", got.PaidMinor, got.AdvancePaidMinor)
	}

	// the same bKash advance seen by books BEFORE shield: it must still count as an advance
	o2 := h.create(t, submitted(orderBody(ln(h.panjabi.ID, "1"))))
	h.publishAt(t, "books.payment.recorded", now, map[string]any{"payment_id": uuid.New(), "method": "bkash", "amount_minor": 13000,
		"currency": "BDT", "order_id": o2.ID, "external_ref": "TRX7"})
	h.env.Drain(t)
	h.publishAt(t, "shield.advance_fee.paid", now, map[string]any{"advance_fee_id": uuid.New(), "order_id": o2.ID, "amount_minor": 13000,
		"currency": "BDT", "wallet_provider": "bkash", "trx_id": "TRX7"})
	h.env.Drain(t)
	if got := h.get(t, o2.ID); got.PaidMinor != 13000 || got.AdvancePaidMinor != 13000 {
		t.Fatalf("advance after books: paid %d advance %d (want 13000 / 13000)", got.PaidMinor, got.AdvancePaidMinor)
	}
}

// Data-subject erasure (security.md §6.5): crm.contact.archived with reason
// "erasure" must anonymise the customer snapshot on the contact's orders. It
// used to be ignored, so names, phones, addresses and notes stayed forever.
func TestContactErasureAnonymisesOrders(t *testing.T) {
	h := setup(t)
	h.setSettings(t, map[string]any{"verification_mode": "manual"})
	body := orderBody(ln(h.panjabi.ID, "1"))
	body["notes"] = "Ring Nusrat's bell, flat 3B"
	body["customer"] = map[string]any{"name": "Nusrat Jahan", "phone": "01711000101", "email": "nusrat@example.com"}
	draft := h.create(t, body)
	contact := *draft.ContactID
	inflight := h.create(t, submitted(body))
	done := h.create(t, submitted(body))
	for _, to := range []contracts.OrderStatus{contracts.StatusReadyForDispatch, contracts.StatusDispatched, contracts.StatusDelivered} {
		testkit.Status(t, h.transition(t, done.ID, to, nil), 200)
	}
	otherBody := orderBody(ln(h.panjabi.ID, "1"))
	otherBody["customer"] = map[string]any{"name": "Rafiq Uddin", "phone": "01811000202"}
	other := h.create(t, otherBody)
	if *other.ContactID == contact {
		t.Fatal("fixture: other order shares the contact")
	}

	now := time.Now().UTC()
	h.publishAt(t, "crm.contact.archived", now, map[string]any{"contact_id": contact, "reason": "archived"}) // plain archive: keep data
	h.env.Drain(t)
	if got := h.get(t, draft.ID); got.Customer.Phone == "" || got.PIIErasedAt != nil {
		t.Fatalf("a plain archive erased the order: %+v", got.Customer)
	}
	erase := map[string]any{"contact_id": contact, "reason": "erasure"}
	h.publishAt(t, "crm.contact.archived", now, erase)
	h.publishAt(t, "crm.contact.archived", now, erase) // redelivered as a new event: idempotent
	h.env.Drain(t)

	for _, id := range []uuid.UUID{draft.ID, done.ID} {
		got := h.get(t, id)
		a := got.ShippingAddress
		if got.PIIErasedAt == nil || got.Customer != (contracts.Customer{}) || got.Notes != "" || a.Line1 != "" || a.Area != "" {
			t.Fatalf("order %s not anonymised: customer %+v notes %q address %+v", got.Number, got.Customer, got.Notes, a)
		}
		if a.District != "Dhaka" || got.ContactID == nil || *got.ContactID != contact || got.TotalMinor == 0 {
			t.Fatalf("order %s lost non-personal data: %+v", got.Number, got)
		}
	}
	// an order still with the courier keeps what delivery needs until it ends
	if got := h.get(t, inflight.ID); got.Customer.Phone != "+8801711000101" || got.ShippingAddress.Line1 == "" || got.PIIErasedAt != nil {
		t.Fatalf("in-flight order erased too early: %+v", got.Customer)
	}
	if got := h.get(t, other.ID); got.Customer.Phone != "+8801811000202" || got.Customer.Name != "Rafiq Uddin" {
		t.Fatalf("another customer's order was touched: %+v", got.Customer)
	}
	page := testkit.JSON[httpx.Page[sales.Order]](t, h.do(t, "GET", "/orders?q=01711000101", "viewer", nil))
	if len(page.Data) != 1 || page.Data[0].ID != inflight.ID {
		t.Fatalf("phone search still finds erased orders: %d", len(page.Data))
	}
	// …and is anonymised when it reaches a final status; that event carries no phone key any more
	rec := h.do(t, "POST", "/orders/"+inflight.ID.String()+"/cancel", "sales", map[string]any{"reason": "customer asked to erase"})
	testkit.Status(t, rec, 200)
	if got := testkit.JSON[sales.Order](t, rec); got.PIIErasedAt == nil || got.Customer.Phone != "" || got.ShippingAddress.Line1 != "" {
		t.Fatalf("pending erasure not applied at the terminal transition: %+v", got.Customer)
	}
	evs := h.events(t, inflight.ID.String())
	last := evs[len(evs)-1]
	if last.Type != "sales.order.cancelled" || last.Data["phone_hmac"] != nil {
		t.Fatalf("terminal event after erasure: %s phone_hmac=%v", last.Type, last.Data["phone_hmac"])
	}
}

// Automatic cancellations (stale sweep, advance-fee expiry) chose the order in
// one transaction and cancelled it in another without re-checking. An order
// paid or verified in between was cancelled — breaking "orders with money paid
// are never auto-cancelled" and cancelling ready_for_dispatch orders.
func TestAutoCancelRechecksUnderLock(t *testing.T) {
	h := setup(t)
	h.setSettings(t, map[string]any{"verification_mode": "manual", "auto_cancel_statuses": []any{"pending_verification", "advance_required"}})
	paidLater := h.create(t, submitted(orderBody(ln(h.panjabi.ID, "1"))))
	verifiedLater := h.create(t, submitted(orderBody(ln(h.panjabi.ID, "1"))))
	stillStale := h.create(t, submitted(orderBody(ln(h.panjabi.ID, "1"))))
	h.env.Clock.Advance(73 * time.Hour)
	sales.SetBeforeAutoCancel(h.mod, func(id uuid.UUID) {
		switch id {
		case paidLater.ID: // the customer pays the advance fee while the sweep runs
			h.publishAt(t, "shield.advance_fee.paid", time.Now().UTC(), map[string]any{"advance_fee_id": uuid.New(), "order_id": id,
				"amount_minor": 13000, "currency": "BDT", "wallet_provider": "bkash", "trx_id": "TRX-RACE"})
			h.env.Drain(t)
		case verifiedLater.ID: // staff verify it on the phone meanwhile
			testkit.Status(t, h.transition(t, id, contracts.StatusReadyForDispatch, nil), 200)
		}
	})
	tid := h.env.Tenant
	raw, _ := json.Marshal(map[string]any{})
	res, err := h.env.Deps.Platform.Registry.Invoke(context.Background(),
		module.ActionCall{Key: sales.ActionCancelStale, TenantID: &tid, Input: raw}, h.env.Deps.Audit)
	if err != nil {
		t.Fatal(err)
	}
	r := res.(sales.SweepResult)
	if len(r.Cancelled) != 1 || r.Cancelled[0] != stillStale.Number || len(r.Failed) != 0 {
		t.Fatalf("sweep cancelled %v (failed %v); want only %s", r.Cancelled, r.Failed, stillStale.Number)
	}
	if got := h.get(t, paidLater.ID); got.Status != contracts.StatusPendingVerification || got.PaidMinor != 13000 {
		t.Fatalf("order paid during the sweep: %s paid %d", got.Status, got.PaidMinor)
	}
	if got := h.get(t, verifiedLater.ID); got.Status != contracts.StatusReadyForDispatch {
		t.Fatalf("order verified during the sweep: %s", got.Status)
	}

	// shield.advance_fee.expired (action cancel) racing a verification
	o := h.create(t, submitted(orderBody(ln(h.panjabi.ID, "1"))))
	testkit.Status(t, h.transition(t, o.ID, contracts.StatusAdvanceRequired, nil), 200)
	sales.SetBeforeAutoCancel(h.mod, func(id uuid.UUID) {
		if id == o.ID {
			testkit.Status(t, h.transition(t, id, contracts.StatusReadyForDispatch, nil), 200)
		}
	})
	h.publishAt(t, "shield.advance_fee.expired", time.Now().UTC(), map[string]any{"advance_fee_id": uuid.New(), "order_id": o.ID, "action": "cancel"})
	h.env.Drain(t)
	if got := h.get(t, o.ID); got.Status != contracts.StatusReadyForDispatch {
		t.Fatalf("advance expiry cancelled an order that moved on: %s", got.Status)
	}
	sales.SetBeforeAutoCancel(h.mod, nil)
}

// refundRejected: 400 validation_failed with field refund_minor / exceeds_refundable.
func refundRejected(rec *httptest.ResponseRecorder) bool {
	return rec.Code == 400 && strings.Contains(rec.Body.String(), `"code":"exceeds_refundable"`)
}

// Customer returns: each return's refund was only capped at the order total,
// so several returns of one order could refund more than the customer paid.
func TestReturnRefundsCannotExceedOrderTotal(t *testing.T) {
	h := setup(t)
	h.setSettings(t, map[string]any{"verification_mode": "auto_approve"})
	o := h.create(t, submitted(orderBody(ln(h.panjabi.ID, "2")))) // 2 × ৳2500 + ৳70 = 507000
	testkit.Status(t, h.transition(t, o.ID, contracts.StatusDispatched, nil), 200)
	testkit.Status(t, h.transition(t, o.ID, contracts.StatusDelivered, nil), 200)
	line := o.Lines[0].ID
	rec := h.do(t, "POST", "/returns", "sales", map[string]any{"order_id": o.ID, "reason": "too big",
		"lines": []any{map[string]any{"order_line_id": line, "qty": "1"}}, "refund_minor": 450000})
	testkit.Status(t, rec, 201)
	first := testkit.JSON[sales.Return](t, rec)
	// only 57000 is left to refund on this order
	rec = h.do(t, "POST", "/returns", "sales", map[string]any{"order_id": o.ID, "reason": "too big",
		"lines": []any{map[string]any{"order_line_id": line, "qty": "1"}}, "refund_minor": 450000})
	if !refundRejected(rec) {
		t.Fatalf("second return refunding ৳4500 again: %d %s", rec.Code, rec.Body)
	}
	rec = h.do(t, "POST", "/returns", "sales", map[string]any{"order_id": o.ID, "reason": "too big",
		"lines": []any{map[string]any{"order_line_id": line, "qty": "1"}}})
	testkit.Status(t, rec, 201)
	second := testkit.JSON[sales.Return](t, rec)
	if second.RefundMinor != 57000 {
		t.Fatalf("default refund of the second return = %d, want what is left (57000)", second.RefundMinor)
	}
	if rec := h.do(t, "PATCH", "/returns/"+second.ID.String(), "sales", map[string]any{"refund_minor": 250000}); !refundRejected(rec) {
		t.Fatalf("patch above the remaining refundable amount: %d %s", rec.Code, rec.Body)
	}
	testkit.Status(t, h.do(t, "POST", "/returns/"+second.ID.String()+"/receive", "sales", nil), 200)
	if rec := h.do(t, "POST", "/returns/"+second.ID.String()+"/refund", "sales", map[string]any{"refund_minor": 300000}); !refundRejected(rec) {
		t.Fatalf("refund above the remaining refundable amount: %d %s", rec.Code, rec.Body)
	}
	// rejecting the first return frees its amount again
	testkit.Status(t, h.do(t, "POST", "/returns/"+first.ID.String()+"/reject", "sales", map[string]any{"reason": "worn"}), 200)
	testkit.Status(t, h.do(t, "POST", "/returns/"+second.ID.String()+"/refund", "sales", map[string]any{"refund_minor": 300000}), 200)
}

// sales.force_transition past dispatch (e.g. pending_verification → delivered
// to repair a stuck order) left the order's stock reservation active: stock
// stayed held until the TTL and on-hand was never reduced for goods that left.
func TestForcedTerminalStatusSettlesReservation(t *testing.T) {
	h := setup(t)
	h.setSettings(t, map[string]any{"verification_mode": "manual"})
	o := h.create(t, submitted(orderBody(ln(h.panjabi.ID, "1"))))
	ref := "order:" + o.ID.String()
	if h.inv.status(ref) != contracts.ReservationActive {
		t.Fatal("fixture: no active reservation")
	}
	tid := h.env.Tenant
	raw, _ := json.Marshal(map[string]any{"order_id": o.ID, "to": "delivered", "reason": "courier portal says delivered"})
	if _, err := h.env.Deps.Platform.Registry.Invoke(context.Background(),
		module.ActionCall{Key: sales.ActionForceTransition, TenantID: &tid, Input: raw, Confirm: true}, h.env.Deps.Audit); err != nil {
		t.Fatal(err)
	}
	got := h.get(t, o.ID)
	if got.Status != contracts.StatusDelivered || got.ReservationStatus != "committed" || h.inv.status(ref) != contracts.ReservationCommitted {
		t.Fatalf("forced delivered: status %s reservation %s / stock %s", got.Status, got.ReservationStatus, h.inv.status(ref))
	}
}

// Spec: unit_cost_minor is taken from the catalog AT CONFIRMATION. With
// reprice_on_confirm = false the cost captured when the draft was created was kept.
func TestUnitCostSnapshotAtConfirm(t *testing.T) {
	h := setup(t)
	h.setSettings(t, map[string]any{"verification_mode": "manual", "reprice_on_confirm": false})
	o := h.create(t, orderBody(ln(h.panjabi.ID, "1")))
	h.cat.mu.Lock()
	h.cat.cost[h.panjabi.ID] = 150000 // moving-average cost changed after a new receipt
	h.cat.mu.Unlock()
	rec := h.do(t, "POST", "/orders/"+o.ID.String()+"/confirm", "sales", nil)
	testkit.Status(t, rec, 200)
	got := testkit.JSON[sales.Order](t, rec)
	if c := got.Lines[0].UnitCostMinor; c == nil || *c != 150000 || got.Lines[0].UnitPriceMinor != 250000 {
		t.Fatalf("unit cost at confirm = %v (want 150000), price %d", c, got.Lines[0].UnitPriceMinor)
	}
}

// RLS: every table in the sales schema is enrolled (RLS enabled AND forced,
// tenant policy present) and a second tenant sees none of the first tenant's
// rows in any of them.
func TestEverySalesTableIsTenantIsolated(t *testing.T) {
	h := setup(t)
	h.setSettings(t, map[string]any{"verification_mode": "auto_approve"})
	ctx := context.Background()
	// put rows in every table: number series, order + lines + history, payment, return + lines, peer module
	pay := newFakePayments()
	ports.Replace[contracts.Payments](h.env.Deps.Ports, pay)
	b := submitted(orderBody(ln(h.panjabi.ID, "1")))
	b["prepaid_minor"], b["payment_method"] = 7000, "bkash"
	o := h.create(t, b)
	a := pay.add(o.ID, 5000, time.Now())
	orders, _ := ports.Get[contracts.Orders](h.env.Deps.Ports)
	if _, err := orders.RecordPayment(ctx, h.env.Tenant, o.ID, contracts.OrderPayment{DedupeKey: "payments:" + a.ID.String(),
		Kind: contracts.OrderPaymentPrepaid, Method: "bkash", Amount: a.Amount}); err != nil {
		t.Fatal(err)
	}
	testkit.Status(t, h.transition(t, o.ID, contracts.StatusDispatched, nil), 200)
	testkit.Status(t, h.transition(t, o.ID, contracts.StatusDelivered, nil), 200)
	rec := h.do(t, "POST", "/returns", "sales", map[string]any{"order_id": o.ID, "refund_minor": 1000})
	testkit.Status(t, rec, 201)
	ret := testkit.JSON[sales.Return](t, rec)
	testkit.Status(t, h.do(t, "POST", "/returns/"+ret.ID.String()+"/receive", "sales", map[string]any{}), 200)
	testkit.Status(t, h.do(t, "POST", "/returns/"+ret.ID.String()+"/refund", "sales", map[string]any{}), 200)
	h.env.RunJobs(t, sales.JobRefundOnline) // sales.online_refunds
	h.publishAt(t, "ops.module.disabled", time.Now().UTC(), map[string]any{"module_id": "pulse"})
	h.publishAt(t, "shield.advance_fee.paid", time.Now().UTC(), map[string]any{"advance_fee_id": uuid.New(), "order_id": o.ID, // sales.payment_holds
		"amount_minor": 1000, "currency": "BDT", "unallocated": true, "rail": "payments", "payment_attempt_id": uuid.New()})
	h.env.Drain(t)

	type tbl struct {
		name           string
		rls, forced    bool
		policies, rows int
	}
	var tables []tbl
	err := h.env.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT c.relname, c.relrowsecurity, c.relforcerowsecurity,
			(SELECT count(*) FROM pg_policies p WHERE p.schemaname = 'sales' AND p.tablename = c.relname)::int
			FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = 'sales' AND c.relkind IN ('r','p') ORDER BY c.relname`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var x tbl
			if err := rows.Scan(&x.name, &x.rls, &x.forced, &x.policies); err != nil {
				return err
			}
			tables = append(tables, x)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(tables) < 8 {
		t.Fatalf("expected at least 8 sales tables, found %d", len(tables))
	}
	other := testkit.NewTenant(t, h.env.DB)
	for _, x := range tables {
		if !x.rls || !x.forced || x.policies == 0 {
			t.Errorf("sales.%s: rls=%v forced=%v policies=%d", x.name, x.rls, x.forced, x.policies)
			continue
		}
		var mine, theirs int
		q := `SELECT count(*) FROM sales.` + pgx.Identifier{x.name}.Sanitize() // name from pg_class, not user input
		if err := h.env.DB.InTenantReadTx(ctx, h.env.Tenant, func(tx pgx.Tx) error { return tx.QueryRow(ctx, q).Scan(&mine) }); err != nil {
			t.Fatal(err)
		}
		if err := h.env.DB.InTenantReadTx(ctx, other, func(tx pgx.Tx) error { return tx.QueryRow(ctx, q).Scan(&theirs) }); err != nil {
			t.Fatal(err)
		}
		if mine == 0 {
			t.Errorf("sales.%s: fixture wrote no rows for the tenant", x.name)
		}
		if theirs != 0 {
			t.Errorf("sales.%s: another tenant sees %d rows", x.name, theirs)
		}
	}
}

// Regression (UI review 2026-12-01): cancelling a courier booking before pickup left the dead parcel's
// tracking id on the order; sales now clears it (a newer booking's tracking is kept).
func TestCancelledParcelClearsTracking(t *testing.T) {
	h := setup(t)
	o := h.create(t, orderBody(ln(h.panjabi.ID, "1")))
	for _, step := range []contracts.OrderStatus{contracts.StatusPendingVerification, contracts.StatusReadyForDispatch} {
		testkit.Status(t, h.transition(t, o.ID, step, nil), 200)
	}
	testkit.Status(t, h.transition(t, o.ID, contracts.StatusDispatched, map[string]any{"courier": "pathao", "tracking_id": "SIM-PATH-1"}), 200)
	now := h.env.Clock.Now()
	// a cancellation of some other parcel is ignored
	h.publishAt(t, "shield.parcel.status_changed", now, map[string]any{"order_id": o.ID, "courier": "pathao", "tracking_id": "SIM-PATH-0", "to_status": "cancelled"})
	h.env.Drain(t)
	if got := h.get(t, o.ID); got.TrackingID != "SIM-PATH-1" {
		t.Fatalf("unrelated cancellation cleared tracking: %+v", got)
	}
	h.publishAt(t, "shield.parcel.status_changed", now, map[string]any{"order_id": o.ID, "courier": "pathao", "tracking_id": "SIM-PATH-1", "to_status": "cancelled"})
	h.env.Drain(t)
	got := h.get(t, o.ID)
	if got.TrackingID != "" || got.Courier != "" || got.Status != contracts.StatusDispatched {
		t.Fatalf("after cancellation: status %s courier %q tracking %q", got.Status, got.Courier, got.TrackingID)
	}
}
